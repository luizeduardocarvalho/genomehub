package store

import "github.com/dgraph-io/badger/v4"

// CorruptSegment describes a stored segment whose on-disk bytes no longer hash
// to its content-addressed BLAKE3 key.
type CorruptSegment struct {
	ExpectedHash string `json:"expected_hash"`
	ActualHash   string `json:"actual_hash"`
	Size         int64  `json:"size"`
}

// FsckReport summarizes a full BLAKE3 integrity scrub of a BadgerDB segment store.
type FsckReport struct {
	Scanned  int              `json:"scanned"`
	Bytes    int64            `json:"bytes"`
	Corrupt  []CorruptSegment `json:"corrupt,omitempty"`
	Repaired int              `json:"repaired"`
}

// Fsck iterates every segment in the store, recomputes its BLAKE3 hash, and
// records any mismatches. When repair is true, corrupted keys are deleted from
// the store so subsequent downloads re-fetch verified copies from peers/origin.
func (s *Store) Fsck(repair bool) (*FsckReport, error) {
	rep := &FsckReport{}
	err := s.db.View(func(txn *badger.Txn) error {
		opts := badger.DefaultIteratorOptions
		opts.PrefetchValues = true
		it := txn.NewIterator(opts)
		defer it.Close()

		for it.Rewind(); it.Valid(); it.Next() {
			item := it.Item()
			key := string(item.KeyCopy(nil))
			if !isSegmentKey(key) {
				continue
			}
			val, err := item.ValueCopy(nil)
			if err != nil {
				return err
			}
			rep.Scanned++
			rep.Bytes += int64(len(val))
			actual := HashBytes(val)
			if actual != key {
				rep.Corrupt = append(rep.Corrupt, CorruptSegment{
					ExpectedHash: key,
					ActualHash:   actual,
					Size:         int64(len(val)),
				})
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	if repair && len(rep.Corrupt) > 0 {
		for _, c := range rep.Corrupt {
			if err := s.Delete(c.ExpectedHash); err != nil {
				return rep, err
			}
			rep.Repaired++
		}
	}
	return rep, nil
}
