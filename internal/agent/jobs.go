//go:build agent

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"sync"
	"time"
)

const (
	maxRetainedFinishedJobs = 64
	finishedJobRetentionTTL = 15 * time.Minute
)

const (
	ActionStatus = "status"
	ActionVerify = "verify"
	ActionRegion = "region"
	ActionBlast  = "blast"

	JobStateQueued    = "queued"
	JobStateRunning   = "running"
	JobStateDone      = "done"
	JobStateFailed    = "failed"
	JobStateCancelled = "cancelled"
)

var (
	ErrJobNotFound = errors.New("job not found")
	ErrJobBusy     = errors.New("agent job queue is busy")
)

type JobEvent struct {
	Seq       int64           `json:"seq"`
	Type      string          `json:"type"` // log, result, run_record, done, error
	Timestamp time.Time       `json:"timestamp"`
	Data      json.RawMessage `json:"data"`
}

type JobSpec struct {
	Origin string
	Scope  string
	Action string
	Params json.RawMessage
}

type JobSnapshot struct {
	ID         string     `json:"id"`
	Action     string     `json:"action"`
	State      string     `json:"state"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	ExitCode   int        `json:"exit_code"`
	Error      string     `json:"error,omitempty"`
}

type jobEntry struct {
	id         string
	origin     string
	scope      string
	action     string
	state      string
	startedAt  time.Time
	finishedAt *time.Time
	exitCode   int
	errMsg     string
	cancel     context.CancelFunc

	mu     sync.Mutex
	events []JobEvent
	subs   map[chan JobEvent]struct{}
	closed bool
}

func (j *jobEntry) emit(evType string, payload any) {
	raw, err := json.Marshal(payload)
	if err != nil {
		raw = []byte(`{}`)
	}
	j.mu.Lock()
	ev := JobEvent{
		Seq:       int64(len(j.events) + 1),
		Type:      evType,
		Timestamp: time.Now().UTC(),
		Data:      raw,
	}
	j.events = append(j.events, ev)
	for ch := range j.subs {
		select {
		case ch <- ev:
		default:
		}
	}
	j.mu.Unlock()
}

func (j *jobEntry) finish(state string, exitCode int, errCode, errMsg string) {
	now := time.Now().UTC()
	j.mu.Lock()
	j.state = state
	j.exitCode = exitCode
	j.errMsg = errMsg
	j.finishedAt = &now
	ev := JobEvent{
		Seq:       int64(len(j.events) + 1),
		Type:      "done",
		Timestamp: now,
	}
	donePayload, _ := json.Marshal(map[string]any{
		"state":      state,
		"exit_code":  exitCode,
		"error_code": errCode,
		"error":      errMsg,
	})
	ev.Data = donePayload
	j.events = append(j.events, ev)
	j.closed = true
	for ch := range j.subs {
		select {
		case ch <- ev:
		default:
		}
		close(ch)
	}
	clear(j.subs)
	j.mu.Unlock()
}

func (j *jobEntry) subscribe() (backlog []JobEvent, ch chan JobEvent, closed bool, unsub func()) {
	j.mu.Lock()
	defer j.mu.Unlock()
	backlog = append([]JobEvent(nil), j.events...)
	if j.closed {
		return backlog, nil, true, func() {}
	}
	ch = make(chan JobEvent, 128)
	j.subs[ch] = struct{}{}
	return backlog, ch, false, func() {
		j.mu.Lock()
		if _, ok := j.subs[ch]; ok {
			delete(j.subs, ch)
		}
		j.mu.Unlock()
	}
}

func (j *jobEntry) snapshot() JobSnapshot {
	j.mu.Lock()
	defer j.mu.Unlock()
	return JobSnapshot{
		ID:         j.id,
		Action:     j.action,
		State:      j.state,
		StartedAt:  j.startedAt,
		FinishedAt: j.finishedAt,
		ExitCode:   j.exitCode,
		Error:      j.errMsg,
	}
}

// JobEmitter lets an action stream logs and structured results to the SSE feed.
type JobEmitter struct {
	job *jobEntry
}

func (e *JobEmitter) Log(format string, args ...any) {
	e.job.emit("log", map[string]string{"line": fmt.Sprintf(format, args...)})
}

func (e *JobEmitter) Result(payload any) {
	e.job.emit("result", payload)
}

// ActionOutcome is returned by a typed action handler so JobManager can emit
// and journal a canonical RunRecord.
type ActionOutcome struct {
	Inputs  []RunInput
	Outputs []RunOutput
	Params  map[string]string
	Command string
}

type ActionRunner func(ctx context.Context, spec JobSpec, emit *JobEmitter) (ActionOutcome, error)

// JobManager runs typed actions with bounded concurrency, live SSE streaming,
// cancellation, and scoped RunJournal persistence.
type JobManager struct {
	version string
	journal *RunJournal
	runner  ActionRunner
	sem     chan struct{}

	mu   sync.Mutex
	jobs map[string]*jobEntry
}

func NewJobManager(version string, maxConcurrent int, journal *RunJournal, runner ActionRunner) *JobManager {
	if maxConcurrent <= 0 {
		maxConcurrent = 2
	}
	return &JobManager{
		version: version,
		journal: journal,
		runner:  runner,
		sem:     make(chan struct{}, maxConcurrent),
		jobs:    map[string]*jobEntry{},
	}
}

func (m *JobManager) ActiveCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, j := range m.jobs {
		j.mu.Lock()
		if j.state == JobStateQueued || j.state == JobStateRunning {
			n++
		}
		j.mu.Unlock()
	}
	return n
}

func (m *JobManager) Start(parentCtx context.Context, spec JobSpec) (JobSnapshot, error) {
	switch spec.Action {
	case ActionStatus, ActionVerify, ActionRegion, ActionBlast:
	default:
		return JobSnapshot{}, fmt.Errorf("unsupported action %q (allowed: status, verify, region, blast)", spec.Action)
	}

	id := fmt.Sprintf("run_%d_%s", time.Now().UTC().UnixMilli(), randomHex(6))
	ctx, cancel := context.WithCancel(parentCtx)
	now := time.Now().UTC()

	j := &jobEntry{
		id:        id,
		origin:    spec.Origin,
		scope:     spec.Scope,
		action:    spec.Action,
		state:     JobStateQueued,
		startedAt: now,
		cancel:    cancel,
		subs:      map[chan JobEvent]struct{}{},
	}

	m.mu.Lock()
	m.pruneFinishedLocked(now)
	m.jobs[id] = j
	m.mu.Unlock()

	slog.Info("agent job queued", "id", id, "action", spec.Action, "origin", spec.Origin)
	go m.runJob(ctx, j, spec)
	return j.snapshot(), nil
}

// pruneFinishedLocked evicts old completed jobs so in-memory SSE event buffers
// (which can carry up to 8 MiB of BLAST/region output) stay bounded in a
// long-running agent process. RunRecord metadata remains persisted in runs.jsonl.
func (m *JobManager) pruneFinishedLocked(now time.Time) {
	type finishedRef struct {
		id string
		at time.Time
	}
	var finished []finishedRef
	for id, j := range m.jobs {
		j.mu.Lock()
		isClosed := j.closed
		fin := j.finishedAt
		hasSubs := len(j.subs) > 0
		j.mu.Unlock()
		if !isClosed || hasSubs || fin == nil {
			continue
		}
		if now.Sub(*fin) > finishedJobRetentionTTL {
			delete(m.jobs, id)
			continue
		}
		finished = append(finished, finishedRef{id: id, at: *fin})
	}
	if len(finished) <= maxRetainedFinishedJobs {
		return
	}
	sort.Slice(finished, func(i, j int) bool { return finished[i].at.Before(finished[j].at) })
	for i := 0; i < len(finished)-maxRetainedFinishedJobs; i++ {
		delete(m.jobs, finished[i].id)
	}
}

func (m *JobManager) runJob(ctx context.Context, j *jobEntry, spec JobSpec) {
	defer j.cancel()

	// Wait for concurrency slot or cancellation.
	select {
	case m.sem <- struct{}{}:
		defer func() { <-m.sem }()
	case <-ctx.Done():
		m.finalize(j, spec, ActionOutcome{}, ctx.Err(), true)
		return
	}

	j.mu.Lock()
	j.state = JobStateRunning
	j.mu.Unlock()

	emit := &JobEmitter{job: j}
	outcome, err := m.runner(ctx, spec, emit)
	cancelled := errors.Is(ctx.Err(), context.Canceled)
	m.finalize(j, spec, outcome, err, cancelled)
}

func (m *JobManager) finalize(j *jobEntry, spec JobSpec, outcome ActionOutcome, runErr error, cancelled bool) {
	finished := time.Now().UTC()
	state := JobStateDone
	exitCode := 0
	errCode := ""
	errMsg := ""
	if runErr != nil {
		errMsg = runErr.Error()
		if cancelled {
			state = JobStateCancelled
			errCode = "cancelled"
			exitCode = 130
		} else {
			state = JobStateFailed
			errCode = StructuredErrorCode(runErr)
			exitCode = 1
		}
	}

	inputs := outcome.Inputs
	if inputs == nil {
		inputs = []RunInput{}
	}
	outputs := outcome.Outputs
	if outputs == nil {
		outputs = []RunOutput{}
	}

	rec := RunRecord{
		Version:          RunRecordVersion,
		ID:               j.id,
		Action:           spec.Action,
		Inputs:           inputs,
		Outputs:          outputs,
		Params:           outcome.Params,
		Command:          outcome.Command,
		GenomeHubVersion: m.version,
		StartedAt:        j.startedAt,
		FinishedAt:       finished,
		ExitCode:         exitCode,
		Error:            errMsg,
	}

	if m.journal != nil && spec.Action != ActionStatus {
		_ = m.journal.Append(spec.Origin, spec.Scope, rec)
	}
	if errMsg != "" {
		j.emit("error", map[string]string{"code": errCode, "message": errMsg})
	}
	j.emit("run_record", rec)
	j.finish(state, exitCode, errCode, errMsg)

	dur := finished.Sub(j.startedAt).Round(time.Millisecond)
	if runErr != nil {
		slog.Warn("agent job ended", "id", j.id, "action", spec.Action, "state", state, "code", errCode, "duration_ms", dur.Milliseconds())
	} else {
		slog.Info("agent job done", "id", j.id, "action", spec.Action, "duration_ms", dur.Milliseconds())
	}
}

func (m *JobManager) Get(id, origin string) (*jobEntry, error) {
	m.mu.Lock()
	j, ok := m.jobs[id]
	m.mu.Unlock()
	if !ok || j.origin != origin {
		return nil, ErrJobNotFound
	}
	return j, nil
}

func (m *JobManager) Cancel(id, origin string) (JobSnapshot, error) {
	j, err := m.Get(id, origin)
	if err != nil {
		return JobSnapshot{}, err
	}
	slog.Info("agent job cancel requested", "id", id, "origin", origin)
	j.cancel()
	return j.snapshot(), nil
}
