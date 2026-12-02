// Package index maintains a reference-count index over content-addressed segments.
//
// Key layout (designed to share a BadgerDB instance with the segment store —
// plain hex keys used by the store never collide with these prefixed keys):
//
//	seg:{hash}          → 8-byte LE int64  (byte length of the segment)
//	ref:{hash}:{genome} → nil              (presence = genome references this hash)
//
// The two-key split avoids read-modify-write contention: each genome writes
// its own ref: key independently, so concurrent imports never conflict.
// Idempotency is free — writing the same ref: key twice is a no-op.
package index

import (
	"encoding/binary"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/dgraph-io/badger/v4"
	"github.com/luizeduardocarvalho/genomehub/internal/manifest"
)

const (
	segPrefix = "seg:"
	refPrefix = "ref:"
	hashLen   = 64 // blake3 hex digest is always 64 chars
)

// Index wraps a BadgerDB instance and provides reference-counted segment tracking.
type Index struct {
	mu    sync.Mutex // serializes Put/Delete/Rebuild to avoid BadgerDB SSI phantom-write races
	db    *badger.DB
	owned bool // true = we opened db, we must close it
}

// New wraps an existing BadgerDB. The caller retains ownership and must close db.
func New(db *badger.DB) *Index {
	return &Index{db: db}
}

// Open opens a new BadgerDB at dir for exclusive use by this Index.
func Open(dir string) (*Index, error) {
	opts := badger.DefaultOptions(dir).WithLogger(nil)
	db, err := badger.Open(opts)
	if err != nil {
		return nil, err
	}
	return &Index{db: db, owned: true}, nil
}

// Close closes the underlying DB only if this Index owns it.
func (idx *Index) Close() error {
	if idx.owned {
		return idx.db.Close()
	}
	return nil
}

func normHash(h string) string { return strings.TrimPrefix(h, "blake3:") }

// Put records that genomeID references the segment identified by hash.
// Idempotent: calling with the same (hash, genomeID) pair has no effect.
func (idx *Index) Put(hash string, length int, genomeID string) error {
	hash = normHash(hash)
	idx.mu.Lock()
	defer idx.mu.Unlock()
	return idx.putLocked(hash, length, genomeID)
}

func (idx *Index) putLocked(hash string, length int, genomeID string) error {
	segKey := []byte(segPrefix + hash)
	refKey := []byte(refPrefix + hash + ":" + genomeID)
	var err error
	for attempt := 0; attempt < 8; attempt++ {
		err = idx.db.Update(func(txn *badger.Txn) error {
			if _, gerr := txn.Get(segKey); gerr == badger.ErrKeyNotFound {
				val := make([]byte, 8)
				binary.LittleEndian.PutUint64(val, uint64(length))
				if serr := txn.Set(segKey, val); serr != nil {
					return serr
				}
			} else if gerr != nil {
				return gerr
			}
			return txn.Set(refKey, []byte{})
		})
		if !errors.Is(err, badger.ErrConflict) {
			break
		}
	}
	return err
}

// Delete removes the reference from genomeID to hash.
// If no references remain after deletion, the seg: entry is also removed.
func (idx *Index) Delete(hash, genomeID string) error {
	hash = normHash(hash)
	idx.mu.Lock()
	defer idx.mu.Unlock()
	return idx.deleteLocked(hash, genomeID)
}

func (idx *Index) deleteLocked(hash, genomeID string) error {
	refKey := []byte(refPrefix + hash + ":" + genomeID)
	return idx.db.Update(func(txn *badger.Txn) error {
		if err := txn.Delete(refKey); err != nil && err != badger.ErrKeyNotFound {
			return err
		}
		prefix := []byte(refPrefix + hash + ":")
		opts := badger.DefaultIteratorOptions
		opts.PrefetchValues = false
		it := txn.NewIterator(opts)
		it.Seek(prefix)
		hasRefs := it.ValidForPrefix(prefix)
		it.Close()
		if !hasRefs {
			return txn.Delete([]byte(segPrefix + hash))
		}
		return nil
	})
}

// RefCount returns how many genomes reference hash.
func (idx *Index) RefCount(hash string) (int, error) {
	hash = normHash(hash)
	prefix := []byte(refPrefix + hash + ":")
	count := 0
	err := idx.db.View(func(txn *badger.Txn) error {
		opts := badger.DefaultIteratorOptions
		opts.PrefetchValues = false
		it := txn.NewIterator(opts)
		defer it.Close()
		for it.Seek(prefix); it.ValidForPrefix(prefix); it.Next() {
			count++
		}
		return nil
	})
	return count, err
}

// ReferencedBy returns the genome IDs that reference hash, sorted.
func (idx *Index) ReferencedBy(hash string) ([]string, error) {
	hash = normHash(hash)
	prefixStr := refPrefix + hash + ":"
	prefix := []byte(prefixStr)
	var genomes []string
	err := idx.db.View(func(txn *badger.Txn) error {
		opts := badger.DefaultIteratorOptions
		opts.PrefetchValues = false
		it := txn.NewIterator(opts)
		defer it.Close()
		for it.Seek(prefix); it.ValidForPrefix(prefix); it.Next() {
			genomes = append(genomes, strings.TrimPrefix(string(it.Item().Key()), prefixStr))
		}
		return nil
	})
	return genomes, err
}

// Genomes returns all genome IDs present in the index, sorted.
// Hash hex is always hashLen chars, so the genome ID starts at position hashLen+1
// after stripping the "ref:" prefix.
func (idx *Index) Genomes() ([]string, error) {
	prefix := []byte(refPrefix)
	seen := map[string]struct{}{}
	err := idx.db.View(func(txn *badger.Txn) error {
		opts := badger.DefaultIteratorOptions
		opts.PrefetchValues = false
		it := txn.NewIterator(opts)
		defer it.Close()
		for it.Seek(prefix); it.ValidForPrefix(prefix); it.Next() {
			key := string(it.Item().Key())
			rest := key[len(refPrefix):]          // "{hash}:{genome}"
			if len(rest) > hashLen+1 {            // sanity check
				seen[rest[hashLen+1:]] = struct{}{} // skip "{hash}:"
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	genomes := make([]string, 0, len(seen))
	for g := range seen {
		genomes = append(genomes, g)
	}
	sort.Strings(genomes)
	return genomes, nil
}

// Stats holds aggregate deduplication metrics.
type Stats struct {
	Genomes         []string
	TotalSegments   int
	CoreBytes       int64            // shared by all N genomes (core genome)
	PartialBytes    int64            // shared by 2..N-1 genomes
	UniqueBytes     int64            // unique to exactly one genome
	UniquePerGenome map[string]int64 // per-genome breakdown of unique bytes
	StoredBytes     int64            // actual bytes in store (one copy per unique hash)
	NaiveBytes      int64            // sum of all segment appearances across genomes
}

// Summary computes aggregate deduplication stats across all indexed genomes.
// It performs two passes over the index: one over ref: keys (in memory),
// Summary scans both ref: and seg: inside a single read snapshot so concurrent
// updates cannot produce inconsistent reference counts.
func (idx *Index) Summary() (Stats, error) {
	var stats Stats
	err := idx.db.View(func(txn *badger.Txn) error {
		// Pass 1: build hash → []genomeID map from all ref: entries.
		hashRefs := map[string][]string{}
		refPref := []byte(refPrefix)
		refOpts := badger.DefaultIteratorOptions
		refOpts.PrefetchValues = false
		it := txn.NewIterator(refOpts)
		for it.Seek(refPref); it.ValidForPrefix(refPref); it.Next() {
			rest := string(it.Item().Key())[len(refPrefix):]
			if len(rest) <= hashLen+1 || rest[hashLen] != ':' {
				continue
			}
			hash := rest[:hashLen]
			genome := rest[hashLen+1:]
			hashRefs[hash] = append(hashRefs[hash], genome)
		}
		it.Close()

		// Derive genome list from ref data.
		genomeSet := map[string]struct{}{}
		for _, gs := range hashRefs {
			for _, g := range gs {
				genomeSet[g] = struct{}{}
			}
		}
		genomes := make([]string, 0, len(genomeSet))
		for g := range genomeSet {
			genomes = append(genomes, g)
		}
		sort.Strings(genomes)
		n := len(genomes)

		stats = Stats{
			Genomes:         genomes,
			UniquePerGenome: make(map[string]int64, n),
		}
		for _, g := range genomes {
			stats.UniquePerGenome[g] = 0
		}

		// Pass 2: scan seg: entries in the same snapshot, categorise by ref count.
		segPref := []byte(segPrefix)
		segIt := txn.NewIterator(badger.DefaultIteratorOptions)
		defer segIt.Close()
		for segIt.Seek(segPref); segIt.ValidForPrefix(segPref); segIt.Next() {
			item := segIt.Item()
			hash := string(item.Key())[len(segPrefix):]
			var length int64
			if err := item.Value(func(val []byte) error {
				if len(val) >= 8 {
					length = int64(binary.LittleEndian.Uint64(val))
				}
				return nil
			}); err != nil {
				return err
			}
			refs := hashRefs[hash]
			rc := len(refs)
			if rc == 0 {
				continue
			}
			stats.TotalSegments++
			stats.StoredBytes += length
			stats.NaiveBytes += length * int64(rc)
			switch {
			case n > 0 && rc == n:
				stats.CoreBytes += length
			case rc == 1:
				stats.UniqueBytes += length
				stats.UniquePerGenome[refs[0]] += length
			default:
				stats.PartialBytes += length
			}
		}
		return nil
	})
	return stats, err
}

// RemoveGenome deletes all index references for genomeID.
// Segments with no remaining references also have their seg: entry removed.
// O(total ref: entries) — fine for hundreds of genomes.
func (idx *Index) RemoveGenome(genomeID string) error {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	var hashes []string
	err := idx.db.View(func(txn *badger.Txn) error {
		prefix := []byte(refPrefix)
		opts := badger.DefaultIteratorOptions
		opts.PrefetchValues = false
		it := txn.NewIterator(opts)
		defer it.Close()
		for it.Seek(prefix); it.ValidForPrefix(prefix); it.Next() {
			rest := string(it.Item().Key())[len(refPrefix):]
			if len(rest) <= hashLen+1 || rest[hashLen] != ':' {
				continue
			}
			if rest[hashLen+1:] == genomeID {
				hashes = append(hashes, rest[:hashLen])
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, hash := range hashes {
		if err := idx.deleteLocked(hash, genomeID); err != nil {
			return err
		}
	}
	return nil
}

// Rebuild drops all index entries and reconstructs them from the given manifest files.
// All manifests are read and validated before dropping existing index keys so a
// missing or malformed file never leaves the index wiped.
func (idx *Index) Rebuild(manifestPaths []string) error {
	type parsed struct {
		genomeID string
		m        *manifest.Manifest
	}
	loaded := make([]parsed, 0, len(manifestPaths))
	for _, path := range manifestPaths {
		m, err := manifest.Read(path)
		if err != nil {
			return fmt.Errorf("read %s: %w", path, err)
		}
		genomeID := m.Assembly
		if genomeID == "" {
			genomeID = path
		}
		loaded = append(loaded, parsed{genomeID: genomeID, m: m})
	}

	idx.mu.Lock()
	defer idx.mu.Unlock()
	if err := idx.dropIndexKeys(); err != nil {
		return fmt.Errorf("drop index: %w", err)
	}
	for _, p := range loaded {
		for _, chrom := range p.m.Chromosomes {
			for _, seg := range chrom.Segments {
				hash := normHash(seg.Hash)
				if err := idx.putLocked(hash, seg.Length, p.genomeID); err != nil {
					return fmt.Errorf("index %s/%s: %w", p.genomeID, hash, err)
				}
			}
		}
	}
	return nil
}

// dropIndexKeys deletes all seg: and ref: keys in batches.
func (idx *Index) dropIndexKeys() error {
	for _, prefix := range []string{segPrefix, refPrefix} {
		pfx := []byte(prefix)
		for {
			done := true
			err := idx.db.Update(func(txn *badger.Txn) error {
				opts := badger.DefaultIteratorOptions
				opts.PrefetchValues = false
				it := txn.NewIterator(opts)
				var keys [][]byte
				for it.Seek(pfx); it.ValidForPrefix(pfx) && len(keys) < 10_000; it.Next() {
					keys = append(keys, append([]byte{}, it.Item().Key()...))
				}
				if it.ValidForPrefix(pfx) {
					done = false
				}
				it.Close()
				for _, k := range keys {
					if err := txn.Delete(k); err != nil {
						return err
					}
				}
				return nil
			})
			if err != nil {
				return err
			}
			if done {
				break
			}
		}
	}
	return nil
}
