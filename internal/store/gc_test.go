package store

import (
	"bytes"
	"testing"
)

func TestSegmentSizesDiskSizeAndGC(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()

	seg1 := bytes.Repeat([]byte("A"), 2048)
	seg2 := bytes.Repeat([]byte("C"), 4096)
	h1, err := s.Put(seg1)
	if err != nil {
		t.Fatalf("Put seg1: %v", err)
	}
	h2, err := s.Put(seg2)
	if err != nil {
		t.Fatalf("Put seg2: %v", err)
	}

	sizes, err := s.SegmentSizes()
	if err != nil {
		t.Fatalf("SegmentSizes: %v", err)
	}
	if len(sizes) != 2 || sizes[h1] != 2048 || sizes[h2] != 4096 {
		t.Fatalf("SegmentSizes = %v, want {%s:2048, %s:4096}", sizes, h1, h2)
	}

	lsm, vlog := s.DiskSize()
	if lsm < 0 || vlog < 0 {
		t.Fatalf("negative DiskSize: lsm=%d vlog=%d", lsm, vlog)
	}

	if err := s.Delete(h1); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	rewrites, err := s.GC(0.5)
	if err != nil {
		t.Fatalf("GC: %v", err)
	}
	if rewrites < 0 {
		t.Fatalf("unexpected negative rewrites: %d", rewrites)
	}

	// Surviving segment must still be readable intact after GC.
	got, err := s.Get(h2)
	if err != nil || !bytes.Equal(got, seg2) {
		t.Fatalf("Get(h2) after GC failed: err=%v len=%d", err, len(got))
	}
}
