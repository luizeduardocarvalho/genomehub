package cmd

import (
	"path/filepath"
	"testing"

	"github.com/dgraph-io/badger/v4"
	"github.com/luizeduardocarvalho/genomehub/internal/store"
)

func TestRunFsckCLI(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "segments")
	origStore := storeDir
	storeDir = dir
	defer func() { storeDir = origStore }()

	origRepair, origJSON := fsckRepair, fsckJSON
	defer func() { fsckRepair, fsckJSON = origRepair, origJSON }()

	s, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	hGood, err := s.Put([]byte("AAAACCCCGGGGTTTT"))
	if err != nil {
		t.Fatal(err)
	}
	hBad, err := s.Put([]byte("GGGGTTTTAAAACCCC"))
	if err != nil {
		t.Fatal(err)
	}
	s.Close()

	// Clean store returns nil.
	fsckRepair = false
	fsckJSON = false
	if err := runFsck(nil, nil); err != nil {
		t.Fatalf("expected clean fsck to succeed, got %v", err)
	}

	// Corrupt hBad directly via BadgerDB.
	db, err := badger.Open(badger.DefaultOptions(dir).WithLogger(nil))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Update(func(txn *badger.Txn) error {
		return txn.Set([]byte(hBad), []byte("BITROT!!"))
	}); err != nil {
		db.Close()
		t.Fatal(err)
	}
	db.Close()

	// Without --repair, runFsck must return a non-zero error.
	fsckRepair = false
	if err := runFsck(nil, nil); err == nil {
		t.Fatalf("expected fsck without --repair to return error on corruption")
	}

	// With --repair, runFsck deletes the corrupt segment and returns nil.
	fsckRepair = true
	if err := runFsck(nil, nil); err != nil {
		t.Fatalf("expected fsck --repair to succeed, got %v", err)
	}

	// Verify hGood survived and hBad was removed.
	s2, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if has, _ := s2.Has(hGood); !has {
		t.Fatalf("expected healthy segment %s to survive repair", hGood)
	}
	if has, _ := s2.Has(hBad); has {
		t.Fatalf("expected corrupt segment %s to be deleted by repair", hBad)
	}
}
