// Package treecache keeps decoded tree listings and content chunk lists in
// process memory, bounded by one byte budget.
//
// Trees are immutable per-project rows (treestore): a tree id always names the
// same listing and is never reused for another one, so a cached listing never
// goes stale and needs no invalidation, on any number of server instances.
// The same holds for a content's chunk list (content_chunks rows are never
// updated, and a listed chunk row can be neither deleted nor changed in what
// a chunk list carries: id, hash, size, creation time; its pack location is
// not part of it). What the cache must guarantee instead is that it only
// ever holds committed rows: the repositories fill it from reads outside any
// transaction and, for the trees a push writes, only after the push
// transaction committed (see docs/internals/server.md "Tree cache").
//
// The cache is sharded: each shard is an LRU list under its own mutex, and a
// hit takes one shard lock. The budget is global. Each shard keeps its bytes
// under budget/shards by evicting its least recently used entries when it
// admits one; a listing bigger than that share may still be admitted (it
// then evicts the rest of its shard), and when such listings push the total
// over the budget, the other shards evict their oldest entries until it fits.
// An entry bigger than budget/MaxEntryFraction is never cached, so a handful
// of huge directories cannot flush everything else.
//
// A nil *Cache is a disabled cache: every lookup misses and nothing is kept.
package treecache

import (
	"sync"
	"sync/atomic"
	"unsafe"
)

// DefaultBudget is the default byte budget (TREE_CACHE_BYTES).
const DefaultBudget = 256 << 20

// MaxEntryFraction is the largest share of the budget one entry may take:
// a listing bigger than budget/MaxEntryFraction is not cached.
const MaxEntryFraction = 8

// DefaultShards is the number of shards of a cache built by New.
const DefaultShards = 16

// entryOverhead is the cache's own memory per entry beyond the value: the
// list node and the map slot that holds it (key, pointer and the map's
// bucket overhead, measured by TestCache_AccountingMatchesTheHeap).
var entryOverhead = int64(unsafe.Sizeof(node{})) + 48

// kind tells the cached values apart; ids of different kinds may collide.
type kind uint8

const (
	kindTree kind = iota
	kindChunks
	kindCount
)

var kindNames = [kindCount]string{"trees", "chunks"}

// value is what an entry holds: a *Tree or a *ChunkList.
type value interface {
	project() int64
}

type key struct {
	id   int64
	kind kind
}

type node struct {
	key        key
	val        value
	size       int64
	prev, next *node
}

// shard is one LRU list. The sentinel's next is the most recently used
// entry and its prev the least recently used one.
type shard struct {
	mu       sync.Mutex
	items    map[key]*node
	sentinel node
	bytes    int64
	stats    [kindCount]counters
	// pad keeps two shards' locks off one cache line.
	_ [64]byte
}

type counters struct {
	hits, misses, evictions, rejected uint64
}

// Cache is a bounded, sharded LRU of decoded tree listings, safe for
// concurrent use.
type Cache struct {
	shards   []shard
	mask     uint64
	budget   int64
	share    int64
	maxEntry int64
	bytes    atomic.Int64
	entries  atomic.Int64
	// sweep is the shard the next global eviction starts from, so the
	// shards give up their entries in turn.
	sweep atomic.Uint64
}

// New returns a cache bounded to budget bytes, or nil (disabled) when budget
// is not positive.
func New(budget int64) *Cache {
	return NewSharded(budget, DefaultShards)
}

// NewSharded is New with the number of shards (rounded up to a power of two).
func NewSharded(budget int64, shards int) *Cache {
	if budget <= 0 {
		return nil
	}
	n := 1
	for n < shards {
		n <<= 1
	}
	c := &Cache{
		shards:   make([]shard, n),
		mask:     uint64(n - 1),
		budget:   budget,
		share:    max(budget/int64(n), 1),
		maxEntry: budget / MaxEntryFraction,
	}
	for i := range c.shards {
		s := &c.shards[i]
		s.items = map[key]*node{}
		s.sentinel.next = &s.sentinel
		s.sentinel.prev = &s.sentinel
	}
	return c
}

// Budget is the byte budget (0 for a disabled cache).
func (c *Cache) Budget() int64 {
	if c == nil {
		return 0
	}
	return c.budget
}

// MaxEntry is the largest entry the cache admits, in bytes.
func (c *Cache) MaxEntry() int64 {
	if c == nil {
		return 0
	}
	return c.maxEntry
}

// Admits reports whether an entry of size bytes would be cached.
func (c *Cache) Admits(size int64) bool {
	return c != nil && size+entryOverhead <= c.maxEntry
}

func (c *Cache) shardOf(k key) *shard {
	h := (uint64(k.id) ^ uint64(k.kind)<<56) * 0x9E3779B97F4A7C15
	return &c.shards[(h>>32)&c.mask]
}

func (c *Cache) get(k key) (value, bool) {
	s := c.shardOf(k)
	s.mu.Lock()
	n, ok := s.items[k]
	if !ok {
		s.stats[k.kind].misses++
		s.mu.Unlock()
		return nil, false
	}
	s.moveToFront(n)
	s.stats[k.kind].hits++
	v := n.val
	s.mu.Unlock()
	return v, true
}

// Tree returns the cached listing of the tree id.
func (c *Cache) Tree(id int64) (*Tree, bool) {
	if c == nil {
		return nil, false
	}
	v, ok := c.get(key{id: id, kind: kindTree})
	if !ok {
		return nil, false
	}
	return v.(*Tree), true
}

// PutTree caches t. The caller guarantees t is the listing of a committed
// trees row. A listing already cached under the id is kept (it is the same
// listing) and only marked as recently used.
func (c *Cache) PutTree(t *Tree) {
	if c == nil || t == nil {
		return
	}
	c.put(key{id: t.id, kind: kindTree}, t, t.size)
}

// ChunkList returns the cached chunk list of the content id.
func (c *Cache) ChunkList(contentID int64) (*ChunkList, bool) {
	if c == nil {
		return nil, false
	}
	v, ok := c.get(key{id: contentID, kind: kindChunks})
	if !ok {
		return nil, false
	}
	return v.(*ChunkList), true
}

// PutChunkList caches l, the chunk list of a committed content (the caller
// guarantees it, as for PutTree).
func (c *Cache) PutChunkList(l *ChunkList) {
	if c == nil || l == nil {
		return
	}
	c.put(key{id: l.contentID, kind: kindChunks}, l, l.size)
}

// PutTrees caches every tree of ts (PutTree).
func (c *Cache) PutTrees(ts []*Tree) {
	for _, t := range ts {
		c.PutTree(t)
	}
}

func (c *Cache) put(k key, v value, size int64) {
	size += entryOverhead
	s := c.shardOf(k)
	if size > c.maxEntry {
		s.mu.Lock()
		s.stats[k.kind].rejected++
		s.mu.Unlock()
		return
	}
	s.mu.Lock()
	if n, ok := s.items[k]; ok {
		s.moveToFront(n)
		s.mu.Unlock()
		return
	}
	n := &node{key: k, val: v, size: size}
	s.items[k] = n
	s.pushFront(n)
	s.bytes += size
	c.bytes.Add(size)
	c.entries.Add(1)
	// Keep this shard within its share; the entry just admitted stays even
	// when it alone is bigger than the share.
	for s.bytes > c.share && s.sentinel.prev != n {
		c.evictTail(s)
	}
	s.mu.Unlock()
	if c.bytes.Load() > c.budget {
		c.evictGlobally(s)
	}
}

// evictGlobally evicts the least recently used entries of the other shards,
// in turn, until the cache is back within its budget. It holds one shard
// lock at a time.
func (c *Cache) evictGlobally(skip *shard) {
	start := c.sweep.Add(1)
	for i := uint64(0); i < uint64(len(c.shards)) && c.bytes.Load() > c.budget; i++ {
		s := &c.shards[(start+i)&c.mask]
		if s == skip {
			continue
		}
		s.mu.Lock()
		for c.bytes.Load() > c.budget && s.sentinel.prev != &s.sentinel {
			c.evictTail(s)
		}
		s.mu.Unlock()
	}
}

// evictTail drops the least recently used entry of s (locked, not empty).
func (c *Cache) evictTail(s *shard) {
	n := s.sentinel.prev
	s.unlink(n)
	delete(s.items, n.key)
	s.bytes -= n.size
	s.stats[n.key.kind].evictions++
	c.bytes.Add(-n.size)
	c.entries.Add(-1)
}

// DropProject removes every cached listing and chunk list of the project (a
// purged project's rows are never read again; dropping them frees their
// memory before eviction would). It is an optimisation, not needed for
// correctness: ids are never reused, so another instance that is not told
// keeps only unreachable entries until they age out.
func (c *Cache) DropProject(projectID int64) int {
	if c == nil {
		return 0
	}
	dropped := 0
	for i := range c.shards {
		s := &c.shards[i]
		s.mu.Lock()
		for k, n := range s.items {
			if n.val.project() != projectID {
				continue
			}
			s.unlink(n)
			delete(s.items, k)
			s.bytes -= n.size
			c.bytes.Add(-n.size)
			c.entries.Add(-1)
			dropped++
		}
		s.mu.Unlock()
	}
	return dropped
}

func (s *shard) pushFront(n *node) {
	n.prev = &s.sentinel
	n.next = s.sentinel.next
	n.next.prev = n
	s.sentinel.next = n
}

func (s *shard) unlink(n *node) {
	n.prev.next = n.next
	n.next.prev = n.prev
	n.prev, n.next = nil, nil
}

func (s *shard) moveToFront(n *node) {
	if s.sentinel.next == n {
		return
	}
	s.unlink(n)
	s.pushFront(n)
}

// KindStats are the counters of one kind of cached value.
type KindStats struct {
	Kind      string
	Hits      uint64
	Misses    uint64
	Evictions uint64
	// Rejected counts entries too big to cache (MaxEntryFraction).
	Rejected uint64
}

// Stats is a snapshot of the cache.
type Stats struct {
	Budget  int64
	Bytes   int64
	Entries int64
	Kinds   []KindStats
}

// Stats returns the counters (zero for a disabled cache).
func (c *Cache) Stats() Stats {
	if c == nil {
		return Stats{}
	}
	var sum [kindCount]counters
	for i := range c.shards {
		s := &c.shards[i]
		s.mu.Lock()
		for k := range sum {
			sum[k].hits += s.stats[k].hits
			sum[k].misses += s.stats[k].misses
			sum[k].evictions += s.stats[k].evictions
			sum[k].rejected += s.stats[k].rejected
		}
		s.mu.Unlock()
	}
	out := Stats{Budget: c.budget, Bytes: c.bytes.Load(), Entries: c.entries.Load()}
	for k := range sum {
		out.Kinds = append(out.Kinds, KindStats{
			Kind:      kindNames[k],
			Hits:      sum[k].hits,
			Misses:    sum[k].misses,
			Evictions: sum[k].evictions,
			Rejected:  sum[k].rejected,
		})
	}
	return out
}
