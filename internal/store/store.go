package store

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/dgraph-io/badger/v4"
	"github.com/zeebo/blake3"
)

type Store struct {
	db      *badger.DB
	cacheMu sync.Mutex // serializes BadgerDB writes/deletes with LRU index updates
	cache   *lruCache  // nil = unbounded (origin); set via SetCacheLimit (cache node)
}

func Open(dir string) (*Store, error) {
	opts := badger.DefaultOptions(dir).WithLogger(nil)
	db, err := badger.Open(opts)
	if err != nil {
		return nil, err
	}
	return &Store{db: db}, nil
}

// IsLocked reports whether err means another process holds the store open
// (Badger allows one process per directory).
func IsLocked(err error) bool {
	return err != nil && strings.Contains(err.Error(), "Cannot acquire directory lock")
}

// OpenWait opens dir like Open, but while another process holds the store it
// retries until maxWait has passed, calling onWait once when it starts waiting.
func OpenWait(dir string, maxWait time.Duration, onWait func()) (*Store, error) {
	deadline := time.Now().Add(maxWait)
	waited := false
	for {
		s, err := Open(dir)
		if !IsLocked(err) || !time.Now().Before(deadline) {
			return s, err
		}
		if !waited && onWait != nil {
			onWait()
		}
		waited = true
		time.Sleep(250 * time.Millisecond)
	}
}

func (s *Store) Close() error {
	return s.db.Close()
}

func HashBytes(data []byte) string {
	h := blake3.Sum256(data)
	return fmt.Sprintf("%x", h)
}

func (s *Store) Put(data []byte) (string, error) {
	hash := HashBytes(data)
	key := []byte(hash)

	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()

	var err error
	for attempt := 0; attempt < 8; attempt++ {
		err = s.db.Update(func(txn *badger.Txn) error {
			_, gerr := txn.Get(key)
			if gerr == nil {
				return nil
			}
			if gerr != badger.ErrKeyNotFound {
				return gerr
			}
			return txn.Set(key, data)
		})
		if !errors.Is(err, badger.ErrConflict) {
			break
		}
	}
	if err == nil && s.cache != nil {
		// Record the new (or refreshed) key, then evict LRU keys until under cap.
		for _, ent := range s.cache.add(hash, int64(len(data))) {
			if derr := s.db.Update(func(txn *badger.Txn) error { return txn.Delete([]byte(ent.key)) }); derr != nil {
				s.cache.restore(ent)
			}
		}
	}
	return hash, err
}

func (s *Store) Get(hash string) ([]byte, error) {
	var val []byte
	err := s.db.View(func(txn *badger.Txn) error {
		item, err := txn.Get([]byte(hash))
		if err != nil {
			return err
		}
		val, err = item.ValueCopy(nil)
		return err
	})
	if err == nil && s.cache != nil {
		s.cache.touch(hash) // reading a segment marks it recently used
	}
	return val, err
}

// isSegmentKey filters out prefixed metadata keys (e.g. seg:/ref: from internal/index)
// when Store and Index share a BadgerDB instance.
func isSegmentKey(k string) bool {
	return !strings.Contains(k, ":")
}

// ListHashes returns the hex hash of every segment held in the store. It iterates
// keys only (values not fetched), so it is cheap relative to the data size.
func (s *Store) ListHashes() ([]string, error) {
	var hashes []string
	err := s.db.View(func(txn *badger.Txn) error {
		opts := badger.DefaultIteratorOptions
		opts.PrefetchValues = false
		it := txn.NewIterator(opts)
		defer it.Close()
		for it.Rewind(); it.Valid(); it.Next() {
			k := string(it.Item().KeyCopy(nil))
			if isSegmentKey(k) {
				hashes = append(hashes, k)
			}
		}
		return nil
	})
	return hashes, err
}

func (s *Store) Has(hash string) (bool, error) {
	err := s.db.View(func(txn *badger.Txn) error {
		_, err := txn.Get([]byte(hash))
		return err
	})
	if err == nil {
		return true, nil
	}
	if err == badger.ErrKeyNotFound {
		return false, nil
	}
	return false, err
}

// Delete removes a segment by hash. Deleting an absent key is a no-op. Callers
// must ensure no still-held genome references the hash (segments are shared, so
// reference-counting is the caller's responsibility).
func (s *Store) Delete(hash string) error {
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	err := s.db.Update(func(txn *badger.Txn) error {
		return txn.Delete([]byte(hash))
	})
	if err == nil && s.cache != nil {
		s.cache.remove(hash)
	}
	return err
}

// SetCacheLimit turns this store into a bounded LRU cache of at most maxBytes:
// least-recently-used segments are evicted when a Put would exceed the cap. It
// builds the recency index from the keys already present and evicts down to the
// cap immediately. maxBytes <= 0 leaves the store unbounded (the default, and
// what an origin should use — it is the source of truth, not a cache).
func (s *Store) SetCacheLimit(maxBytes int64) error {
	if maxBytes <= 0 {
		return nil
	}
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	c := newLRU(maxBytes)
	var toEvict []lruEntry
	err := s.db.View(func(txn *badger.Txn) error {
		opts := badger.DefaultIteratorOptions
		opts.PrefetchValues = false
		it := txn.NewIterator(opts)
		defer it.Close()
		for it.Rewind(); it.Valid(); it.Next() {
			item := it.Item()
			k := string(item.KeyCopy(nil))
			if isSegmentKey(k) {
				toEvict = append(toEvict, c.add(k, item.ValueSize())...)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.cache = c
	for _, ent := range toEvict {
		if err := s.db.Update(func(txn *badger.Txn) error { return txn.Delete([]byte(ent.key)) }); err != nil {
			c.restore(ent)
			return err
		}
	}
	return nil
}

// CacheStats reports current and maximum cache bytes; both zero when unbounded.
func (s *Store) CacheStats() (cur, max int64) {
	if s.cache == nil {
		return 0, 0
	}
	return s.cache.stats()
}

// SegmentSizes returns a map of segment hash -> value size in bytes for every
// segment in the store without loading the segment payloads into memory.
func (s *Store) SegmentSizes() (map[string]int64, error) {
	sizes := map[string]int64{}
	err := s.db.View(func(txn *badger.Txn) error {
		opts := badger.DefaultIteratorOptions
		opts.PrefetchValues = false
		it := txn.NewIterator(opts)
		defer it.Close()
		for it.Rewind(); it.Valid(); it.Next() {
			item := it.Item()
			k := string(item.KeyCopy(nil))
			if isSegmentKey(k) {
				sizes[k] = item.ValueSize()
			}
		}
		return nil
	})
	return sizes, err
}

// DiskSize reports BadgerDB's current on-disk LSM and value-log sizes in bytes.
func (s *Store) DiskSize() (lsm, vlog int64) {
	return s.db.Size()
}

// GC triggers BadgerDB value-log garbage collection to reclaim disk space from
// deleted segments. It repeats until no value log meets discardRatio (default
// 0.5) and returns the number of value-log files rewritten.
func (s *Store) GC(discardRatio float64) (int, error) {
	if discardRatio <= 0 || discardRatio >= 1 {
		discardRatio = 0.5
	}
	rewrites := 0
	for i := 0; i < 64; i++ {
		err := s.db.RunValueLogGC(discardRatio)
		if errors.Is(err, badger.ErrNoRewrite) {
			return rewrites, nil
		}
		if err != nil {
			return rewrites, err
		}
		rewrites++
	}
	return rewrites, nil
}
