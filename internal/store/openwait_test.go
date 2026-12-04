package store

import (
	"path/filepath"
	"testing"
	"time"
)

func TestOpenWaitTakesItsTurn(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "segments")
	held, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir); !IsLocked(err) {
		t.Fatalf("second Open = %v, want a lock error", err)
	}
	go func() {
		time.Sleep(400 * time.Millisecond)
		held.Close()
	}()
	waits := 0
	s, err := OpenWait(dir, 10*time.Second, func() { waits++ })
	if err != nil {
		t.Fatalf("OpenWait after release: %v", err)
	}
	defer s.Close()
	if waits != 1 {
		t.Fatalf("onWait called %d times, want once", waits)
	}
}

func TestOpenWaitGivesUp(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "segments")
	held, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	start := time.Now()
	if _, err := OpenWait(dir, 300*time.Millisecond, nil); !IsLocked(err) {
		t.Fatalf("OpenWait on a held store = %v, want the lock error", err)
	}
	if el := time.Since(start); el < 300*time.Millisecond || el > 3*time.Second {
		t.Fatalf("gave up after %s, want about 300ms", el)
	}
	if IsLocked(nil) {
		t.Fatal("IsLocked(nil)")
	}
}
