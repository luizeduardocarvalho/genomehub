package store

import (
	"container/list"
	"sync"
)

type lruCache struct {
	mu       sync.Mutex
	maxBytes int64
	curBytes int64
	ll       *list.List
	items    map[string]*list.Element
}

type lruEntry struct {
	key  string
	size int64
}

func newLRU(maxBytes int64) *lruCache {
	return &lruCache{maxBytes: maxBytes, ll: list.New(), items: make(map[string]*list.Element)}
}

func (c *lruCache) add(key string, size int64) []lruEntry {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.items[key]; ok {
		c.ll.MoveToFront(e)
		return nil
	}
	c.items[key] = c.ll.PushFront(&lruEntry{key: key, size: size})
	c.curBytes += size

	var evict []lruEntry
	for c.curBytes > c.maxBytes {
		back := c.ll.Back()
		if back == nil {
			break
		}
		ent := back.Value.(*lruEntry)
		if ent.key == key {
			break
		}
		c.ll.Remove(back)
		delete(c.items, ent.key)
		c.curBytes -= ent.size
		evict = append(evict, *ent)
	}
	return evict
}

func (c *lruCache) restore(ent lruEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.items[ent.key]; ok {
		return
	}
	c.items[ent.key] = c.ll.PushBack(&lruEntry{key: ent.key, size: ent.size})
	c.curBytes += ent.size
}

func (c *lruCache) touch(key string) {
	c.mu.Lock()
	if e, ok := c.items[key]; ok {
		c.ll.MoveToFront(e)
	}
	c.mu.Unlock()
}

func (c *lruCache) remove(key string) {
	c.mu.Lock()
	if e, ok := c.items[key]; ok {
		c.ll.Remove(e)
		delete(c.items, key)
		c.curBytes -= e.Value.(*lruEntry).size
	}
	c.mu.Unlock()
}

func (c *lruCache) stats() (cur, max int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.curBytes, c.maxBytes
}
