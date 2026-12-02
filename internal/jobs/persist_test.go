package jobs

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPersistentQueueSurvivesRestart(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "state", "queue.json")

	q1, err := OpenQueue(statePath, 5*time.Minute)
	if err != nil {
		t.Fatalf("OpenQueue initial: %v", err)
	}

	j1 := q1.Enqueue("T", "Q", "chr1", "asm5", 500)
	j2 := q1.Enqueue("T", "Q", "chr2", "asm5", 500)
	j3 := q1.Enqueue("T", "Q", "chr3", "asm5", 500)

	c1, ok := q1.Claim("w1")
	if !ok || c1.ID != j1.ID {
		t.Fatalf("Claim 1 = (%+v, %v), want %s", c1, ok, j1.ID)
	}
	if !q1.Complete(j1.ID, "w1", 10, 8) {
		t.Fatal("Complete j1 failed")
	}

	c2, ok := q1.Claim("w2")
	if !ok || c2.ID != j2.ID {
		t.Fatalf("Claim 2 = (%+v, %v), want %s", c2, ok, j2.ID)
	}

	// Simulate coordinator restart by opening a fresh Queue from the same file.
	q2, err := OpenQueue(statePath, 5*time.Minute)
	if err != nil {
		t.Fatalf("OpenQueue reload: %v", err)
	}

	list := q2.List()
	if len(list) != 3 {
		t.Fatalf("reloaded len = %d, want 3", len(list))
	}
	if list[0].ID != j1.ID || list[0].State != Done || list[0].Found != 10 || list[0].Valid != 8 {
		t.Fatalf("reloaded job 0 mismatch: %+v", list[0])
	}
	if list[1].ID != j2.ID || list[1].State != Claimed || list[1].Worker != "w2" {
		t.Fatalf("reloaded job 1 mismatch: %+v", list[1])
	}
	if list[2].ID != j3.ID || list[2].State != Pending {
		t.Fatalf("reloaded job 2 mismatch: %+v", list[2])
	}

	// Sequence number continues cleanly without ID collision.
	j4 := q2.Enqueue("T", "Q", "chr4", "asm5", 500)
	if j4.ID != "job-4" {
		t.Fatalf("next job ID after reload = %q, want job-4", j4.ID)
	}

	// Re-opening with a tiny timeout automatically reclaims expired claimed jobs.
	time.Sleep(15 * time.Millisecond)
	q3, err := OpenQueue(statePath, 5*time.Millisecond)
	if err != nil {
		t.Fatalf("OpenQueue expire: %v", err)
	}
	got2, ok := q3.Get(j2.ID)
	if !ok || got2.State != Pending || got2.Worker != "" {
		t.Fatalf("expected expired claimed job %s reclaimed to pending, got %+v", j2.ID, got2)
	}
}

func TestOpenQueueRejectsCorruptJSON(t *testing.T) {
	badPath := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(badPath, []byte("{corrupt"), 0o644); err != nil {
		t.Fatalf("write bad json: %v", err)
	}
	if _, err := OpenQueue(badPath, time.Minute); err == nil {
		t.Fatal("expected error opening corrupt queue state file")
	}
}
