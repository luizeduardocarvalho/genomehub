// Package jobs is the distributed MEM-finding queue (ADR 0002 §5). A coordinator
// holds pending alignment jobs; worker nodes claim them, run minimap2, and submit
// the MEMs they found. The coordinator re-verifies every submitted MEM against
// its own copy of the genomes — so workers are untrusted: a false MEM fails the
// exact-match re-check and is dropped, and reputation only ever rewards useful
// work, never gates correctness (ADR 0002 §2).
//
// Slice 1 is pair-level: one job = align one genome pair. Spatial tiling (one job
// per overlapping window) is a later optimisation behind the same queue.
package jobs

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type State string

const (
	Pending State = "pending"
	Claimed State = "claimed"
	Done    State = "done"
)

// Job is one alignment unit: find MEMs between Target and Query. When QueryChrom
// is set the job is a tile — align only that query chromosome against the target,
// so a genome pair splits into independent, parallelisable, faster jobs.
type Job struct {
	ID         string    `json:"id"`
	Target     string    `json:"target"` // assembly name
	Query      string    `json:"query"`
	QueryChrom string    `json:"query_chrom,omitempty"` // tile: empty = whole genome
	Preset     string    `json:"preset"`
	MinExact   int       `json:"min_exact"`
	State      State     `json:"state"`
	Worker     string    `json:"worker,omitempty"`
	ClaimedAt  time.Time `json:"claimed_at,omitempty"`
	Found      int       `json:"found"` // MEMs submitted
	Valid      int       `json:"valid"` // MEMs that passed re-verification
}

// MEM is an exact-match claim between a target and query genome.
type MEM struct {
	TargetChrom string `json:"target_chrom"`
	TargetStart int    `json:"target_start"`
	QueryChrom  string `json:"query_chrom"`
	QueryStart  int    `json:"query_start"`
	Length      int    `json:"length"`
	Strand      string `json:"strand"` // "+" or "-"
}

// Queue is the job store on the coordinator, optionally persisted to a JSON
// state file via atomic temp-file renames so restarts preserve job history.
type Queue struct {
	mu        sync.Mutex
	jobs      map[string]*Job
	order     []string // FIFO of job ids
	timeout   time.Duration
	seq       int
	statePath string // empty = in-memory only
}

type queueSnapshot struct {
	Seq  int   `json:"seq"`
	Jobs []Job `json:"jobs"`
}

func NewQueue(timeout time.Duration) *Queue {
	if timeout <= 0 {
		timeout = 2 * time.Minute
	}
	return &Queue{jobs: map[string]*Job{}, timeout: timeout}
}

// OpenQueue loads a persisted queue from statePath if it exists (or creates an
// empty persistent queue if not). Passing statePath == "" behaves like NewQueue.
func OpenQueue(statePath string, timeout time.Duration) (*Queue, error) {
	q := NewQueue(timeout)
	q.statePath = statePath
	if statePath == "" {
		return q, nil
	}
	raw, err := os.ReadFile(statePath)
	if os.IsNotExist(err) {
		return q, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read queue state %s: %w", statePath, err)
	}
	var snap queueSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return nil, fmt.Errorf("parse queue state %s: %w", statePath, err)
	}
	q.seq = snap.Seq
	for _, j := range snap.Jobs {
		cp := j
		q.jobs[cp.ID] = &cp
		q.order = append(q.order, cp.ID)
	}
	if q.reclaimLocked() > 0 {
		q.saveLocked()
	}
	return q, nil
}

// saveLocked atomically persists the queue snapshot to q.statePath. Caller holds mu.
func (q *Queue) saveLocked() {
	if q.statePath == "" {
		return
	}
	snap := queueSnapshot{
		Seq:  q.seq,
		Jobs: make([]Job, 0, len(q.order)),
	}
	for _, id := range q.order {
		snap.Jobs = append(snap.Jobs, *q.jobs[id])
	}
	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return
	}
	dir := filepath.Dir(q.statePath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	f, err := os.CreateTemp(dir, ".queue-*.tmp")
	if err != nil {
		return
	}
	tmp := f.Name()
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(tmp)
		return
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return
	}
	if err := os.Rename(tmp, q.statePath); err != nil {
		os.Remove(tmp)
	}
}

// Enqueue adds a pending job and returns a snapshot copy (safe to use outside
// q.mu without racing concurrent Claim mutations).
func (q *Queue) Enqueue(target, query, queryChrom, preset string, minExact int) Job {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.seq++
	id := fmt.Sprintf("job-%d", q.seq)
	j := &Job{ID: id, Target: target, Query: query, QueryChrom: queryChrom, Preset: preset, MinExact: minExact, State: Pending}
	q.jobs[id] = j
	q.order = append(q.order, id)
	q.saveLocked()
	return *j
}

// IsClaimedBy reports whether job id is currently claimed by worker (returning
// a copy of the job), so submit handlers can reject unauthorized callers before
// running expensive verification work.
func (q *Queue) IsClaimedBy(id, worker string) (Job, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	j, ok := q.jobs[id]
	if !ok || j.State != Claimed || j.Worker != worker {
		return Job{}, false
	}
	return *j, true
}

// Claim hands the oldest pending job to worker, marking it claimed.
func (q *Queue) Claim(worker string) (Job, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	reclaimed := q.reclaimLocked()
	for _, id := range q.order {
		j := q.jobs[id]
		if j.State == Pending {
			j.State = Claimed
			j.Worker = worker
			j.ClaimedAt = time.Now()
			q.saveLocked()
			return *j, true
		}
	}
	if reclaimed > 0 {
		q.saveLocked()
	}
	return Job{}, false
}

// Heartbeat refreshes a claimed job's lease; false if it's not claimed by worker.
func (q *Queue) Heartbeat(id, worker string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	j, ok := q.jobs[id]
	if !ok || j.State != Claimed || j.Worker != worker {
		return false
	}
	j.ClaimedAt = time.Now()
	q.saveLocked()
	return true
}

// Complete marks a claimed job done with its found/valid counts.
func (q *Queue) Complete(id, worker string, found, valid int) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	j, ok := q.jobs[id]
	if !ok || j.State != Claimed || j.Worker != worker {
		return false
	}
	j.State = Done
	j.Found = found
	j.Valid = valid
	q.saveLocked()
	return true
}

// reclaimLocked returns timed-out claimed jobs to pending and returns the count
// reclaimed. Caller holds mu.
func (q *Queue) reclaimLocked() int {
	n := 0
	for _, j := range q.jobs {
		if j.State == Claimed && time.Since(j.ClaimedAt) > q.timeout {
			j.State = Pending
			j.Worker = ""
			n++
		}
	}
	return n
}

// GC reclaims abandoned jobs; run periodically.
func (q *Queue) GC() {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.reclaimLocked() > 0 {
		q.saveLocked()
	}
}

// Get returns a copy of a job by id.
func (q *Queue) Get(id string) (Job, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	j, ok := q.jobs[id]
	if !ok {
		return Job{}, false
	}
	return *j, true
}

// List returns a snapshot of all jobs in FIFO order.
func (q *Queue) List() []Job {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := make([]Job, 0, len(q.order))
	for _, id := range q.order {
		out = append(out, *q.jobs[id])
	}
	return out
}
