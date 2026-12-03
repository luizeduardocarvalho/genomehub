package store

import (
	"testing"

	"github.com/dgraph-io/badger/v4"
)

func TestStoreFsckDetectsAndRepairsCorruption(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	h1, err := s.Put([]byte("ACGTACGTACGT"))
	if err != nil {
		t.Fatal(err)
	}
	h2, err := s.Put([]byte("TTTTGGGGCCCC"))
	if err != nil {
		t.Fatal(err)
	}

	// Clean store passes fsck with zero corruptions.
	rep, err := s.Fsck(false)
	if err != nil {
		t.Fatalf("clean Fsck: %v", err)
	}
	if rep.Scanned != 2 || rep.Bytes != 24 || len(rep.Corrupt) != 0 || rep.Repaired != 0 {
		t.Fatalf("unexpected clean report: %+v", rep)
	}

	// Simulate bit-rot on h2 directly in BadgerDB.
	if err := s.db.Update(func(txn *badger.Txn) error {
		return txn.Set([]byte(h2), []byte("CORRUPT_BYTE"))
	}); err != nil {
		t.Fatal(err)
	}
	// Also insert a non-segment index key (containing ':') to verify fsck ignores metadata keys.
	if err := s.db.Update(func(txn *badger.Txn) error {
		return txn.Set([]byte("seg:metadata"), []byte("ignore-me"))
	}); err != nil {
		t.Fatal(err)
	}

	// Dry-run fsck detects h2 without deleting it.
	rep, err = s.Fsck(false)
	if err != nil {
		t.Fatalf("Fsck(false): %v", err)
	}
	if rep.Scanned != 2 || len(rep.Corrupt) != 1 || rep.Corrupt[0].ExpectedHash != h2 || rep.Repaired != 0 {
		t.Fatalf("unexpected dry-run corrupt report: %+v", rep)
	}
	if has, _ := s.Has(h2); !has {
		t.Fatalf("dry-run fsck must not delete corrupted segment")
	}

	// Repair mode deletes h2 while leaving h1 intact.
	rep, err = s.Fsck(true)
	if err != nil {
		t.Fatalf("Fsck(true): %v", err)
	}
	if rep.Repaired != 1 || len(rep.Corrupt) != 1 {
		t.Fatalf("unexpected repair report: %+v", rep)
	}
	if has, _ := s.Has(h2); has {
		t.Fatalf("expected corrupted segment %s to be deleted", h2)
	}
	if has, _ := s.Has(h1); !has {
		t.Fatalf("expected healthy segment %s to remain", h1)
	}

	// Subsequent fsck is clean.
	rep, err = s.Fsck(false)
	if err != nil {
		t.Fatalf("post-repair Fsck: %v", err)
	}
	if rep.Scanned != 1 || len(rep.Corrupt) != 0 {
		t.Fatalf("expected clean store after repair, got %+v", rep)
	}
}
