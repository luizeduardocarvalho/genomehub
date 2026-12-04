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

type Job struct {
	ID         string    `json:"id"`
	Target     string    `json:"target"`
	Query      string    `json:"query"`
	QueryChrom string    `json:"query_chrom,omitempty"`
	Preset     string    `json:"preset"`
	MinExact   int       `json:"min_exact"`
	State      State     `json:"state"`
	Worker     string    `json:"worker,omitempty"`
	ClaimedAt  time.Time `json:"claimed_at,omitempty"`
	Found      int       `json:"found"`
	Valid      int       `json:"valid"`
}

type MEM struct {
	TargetChrom string `json:"target_chrom"`
	TargetStart int    `json:"target_start"`
	QueryChrom  string `json:"query_chrom"`
	QueryStart  int    `json:"query_start"`
	Length      int    `json:"length"`
	Strand      string `json:"strand"`
}

type Queue struct {
	mu        sync.Mutex
	jobs      map[string]*Job
	order     []string
	timeout   time.Duration
	seq       int
	statePath string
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

func (q *Queue) IsClaimedBy(id, worker string) (Job, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	j, ok := q.jobs[id]
	if !ok || j.State != Claimed || j.Worker != worker {
		return Job{}, false
	}
	return *j, true
}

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

func (q *Queue) GC() {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.reclaimLocked() > 0 {
		q.saveLocked()
	}
}

func (q *Queue) Get(id string) (Job, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	j, ok := q.jobs[id]
	if !ok {
		return Job{}, false
	}
	return *j, true
}

func (q *Queue) List() []Job {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := make([]Job, 0, len(q.order))
	for _, id := range q.order {
		out = append(out, *q.jobs[id])
	}
	return out
}
