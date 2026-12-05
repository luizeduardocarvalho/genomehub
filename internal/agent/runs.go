//go:build agent

package agent

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/luizeduardocarvalho/genomehub/internal/seqref"
)

const RunRecordVersion = seqref.RunRecordVersion

type (
	RunInput  = seqref.RunInput
	RunOutput = seqref.RunOutput
	RunRecord = seqref.RunRecord
)

// journalEntry wraps a RunRecord with local-only tenant scoping metadata.
type journalEntry struct {
	Origin string    `json:"origin"`
	Scope  string    `json:"scope"`
	Record RunRecord `json:"record"`
}

type ackFile struct {
	Version int                       `json:"version"`
	Acked   map[string]map[string]int `json:"acked"` // key = origin + "\x00" + scope -> runID -> 1
}

// RunJournal appends finished run records to ~/.genomehub/agent/runs.jsonl and
// tracks per-(origin, scope) acknowledgements in acks.json so tabs never lose
// records mid-run and multi-lab users never leak records across labs/origins.
type RunJournal struct {
	runsPath string
	acksPath string

	mu    sync.Mutex
	acks  map[string]map[string]int
	byID  map[string]journalEntry
	order []string
}

func NewRunJournal(dir string) (*RunJournal, error) {
	j := &RunJournal{
		runsPath: filepath.Join(dir, "runs.jsonl"),
		acksPath: filepath.Join(dir, "acks.json"),
		acks:     map[string]map[string]int{},
		byID:     map[string]journalEntry{},
	}
	if err := j.load(); err != nil {
		return nil, err
	}
	return j, nil
}

func DefaultAgentDir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".genomehub", "agent")
}

func scopeKey(origin, scope string) string {
	return strings.TrimSpace(origin) + "\x00" + strings.TrimSpace(scope)
}

func (j *RunJournal) load() error {
	if raw, err := os.ReadFile(j.acksPath); err == nil {
		var f ackFile
		if err := json.Unmarshal(raw, &f); err == nil && f.Acked != nil {
			j.acks = f.Acked
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("read run acks: %w", err)
	}

	f, err := os.Open(j.runsPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("open runs journal: %w", err)
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var e journalEntry
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			continue
		}
		if e.Record.ID == "" {
			continue
		}
		if _, exists := j.byID[e.Record.ID]; !exists {
			j.order = append(j.order, e.Record.ID)
		}
		j.byID[e.Record.ID] = e
	}
	return sc.Err()
}

func (j *RunJournal) Append(origin, scope string, rec RunRecord) error {
	if rec.Version == 0 {
		rec.Version = RunRecordVersion
	}
	entry := journalEntry{
		Origin: strings.TrimSpace(origin),
		Scope:  strings.TrimSpace(scope),
		Record: rec,
	}
	line, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	line = append(line, '\n')

	j.mu.Lock()
	defer j.mu.Unlock()

	if err := os.MkdirAll(filepath.Dir(j.runsPath), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(j.runsPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(line); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}

	if _, exists := j.byID[rec.ID]; !exists {
		j.order = append(j.order, rec.ID)
	}
	j.byID[rec.ID] = entry
	return nil
}

// List returns run records belonging strictly to (origin, scope).
// When unackedOnly is true, acknowledged records are omitted.
func (j *RunJournal) List(origin, scope string, unackedOnly bool) []RunRecord {
	key := scopeKey(origin, scope)
	j.mu.Lock()
	defer j.mu.Unlock()

	acked := j.acks[key]
	out := make([]RunRecord, 0)
	for _, id := range j.order {
		e := j.byID[id]
		if scopeKey(e.Origin, e.Scope) != key {
			continue
		}
		if unackedOnly && acked != nil && acked[id] == 1 {
			continue
		}
		out = append(out, e.Record)
	}
	return out
}

// Ack marks the given run IDs acknowledged for (origin, scope).
// IDs not belonging to (origin, scope) are ignored.
func (j *RunJournal) Ack(origin, scope string, ids []string) (int, error) {
	key := scopeKey(origin, scope)
	j.mu.Lock()
	defer j.mu.Unlock()

	if j.acks[key] == nil {
		j.acks[key] = map[string]int{}
	}
	n := 0
	for _, id := range ids {
		id = strings.TrimSpace(id)
		e, ok := j.byID[id]
		if !ok || scopeKey(e.Origin, e.Scope) != key {
			continue
		}
		if j.acks[key][id] != 1 {
			j.acks[key][id] = 1
			n++
		}
	}
	if n == 0 {
		return 0, nil
	}
	if err := writeJSONAtomic(j.acksPath, ackFile{Version: 1, Acked: j.acks}, 0o600); err != nil {
		return 0, err
	}
	return n, nil
}

// Get retrieves a RunRecord by ID (used by `genomehub://open?run=<id>`).
func (j *RunJournal) Get(id string) (RunRecord, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	e, ok := j.byID[strings.TrimSpace(id)]
	if !ok {
		return RunRecord{}, false
	}
	return e.Record, true
}
