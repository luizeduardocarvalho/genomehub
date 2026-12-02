package store

import (
	"fmt"
	"sync"
	"testing"
)

func TestStoreConcurrentIdenticalPutAndLRUEviction(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.SetCacheLimit(256); err != nil {
		t.Fatal(err)
	}

	// Concurrent identical puts must never fail with ErrConflict.
	same := []byte("identical-segment-payload-0123456789")
	var wg sync.WaitGroup
	errs := make(chan error, 32)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := s.Put(same); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent identical Put failed: %v", err)
	}

	// Concurrent puts & deletes across many segments under eviction cap must
	// keep BadgerDB and LRU cache accounting consistent.
	var wg2 sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg2.Add(1)
		go func(id int) {
			defer wg2.Done()
			for i := 0; i < 20; i++ {
				payload := []byte(fmt.Sprintf("worker-%02d-item-%02d-padding-bytes-0123456789", id, i))
				h, err := s.Put(payload)
				if err != nil {
					t.Errorf("Put: %v", err)
					return
				}
				if i%3 == 0 {
					_ = s.Delete(h)
				}
			}
		}(g)
	}
	wg2.Wait()

	cur, maxCap := s.CacheStats()
	if cur > maxCap {
		t.Fatalf("LRU curBytes %d exceeds maxBytes %d", cur, maxCap)
	}
	hashes, err := s.ListHashes()
	if err != nil {
		t.Fatal(err)
	}
	var diskBytes int64
	for _, h := range hashes {
		b, err := s.Get(h)
		if err != nil {
			t.Fatalf("hash %s in DB failed Get: %v", h, err)
		}
		diskBytes += int64(len(b))
	}
	if diskBytes != cur {
		t.Fatalf("disk bytes %d != LRU curBytes %d (ghost cache divergence)", diskBytes, cur)
	}
}
