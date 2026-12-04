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
	cacheMu sync.Mutex
	cache   *lruCache
}

func Open(dir string) (*Store, error) {
	opts := badger.DefaultOptions(dir).WithLogger(nil)
	db, err := badger.Open(opts)
	if err != nil {
		return nil, err
	}
	return &Store{db: db}, nil
}

func IsLocked(err error) bool {
	return err != nil && strings.Contains(err.Error(), "Cannot acquire directory lock")
}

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
		s.cache.touch(hash)
	}
	return val, err
}

func isSegmentKey(k string) bool {
	return !strings.Contains(k, ":")
}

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

func (s *Store) CacheStats() (cur, max int64) {
	if s.cache == nil {
		return 0, 0
	}
	return s.cache.stats()
}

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

func (s *Store) DiskSize() (lsm, vlog int64) {
	return s.db.Size()
}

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
