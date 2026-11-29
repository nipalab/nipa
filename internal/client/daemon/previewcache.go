package daemon

import (
	"container/list"
	"fmt"
	"sync"
	"unsafe"

	"golang.org/x/sync/singleflight"
	"google.golang.org/protobuf/proto"

	"github.com/nipalab/nipa/internal/preview"
)

// defaultPreviewCacheBytes is the in-memory preview cache budget when
// Options.PreviewCacheBytes is zero.
const defaultPreviewCacheBytes = 256 << 20

// previewCache is the open viewer's in-memory cache for two-sided and
// full-size image previews. It never holds full-resolution pixels, only
// what is cheap to keep and expensive to recompute:
//
//   - each side's rendered (downscaled, PNG-encoded) preview, per side
//     identity, level, face and max size;
//   - the compare summary of a pair (preview.DiffSummary, a few KiB), per
//     both identities, level and face, which answers every threshold;
//   - the raw bytes of textures with several mip levels or faces (DDS,
//     KTX2), per side identity, so picking another level or face decodes
//     again but does not read the file again.
//
// Entries are evicted least recently used first once their total size
// exceeds the budget; an entry above half the budget is not stored. Keys
// embed the content hash (stored versions) or path, size and mtime (working
// files), so a changed file simply misses. Concurrent decodes of the same
// side, level and face share one decode through flight.
type previewCache struct {
	maxBytes int64
	flight   singleflight.Group

	mu    sync.Mutex
	used  int64
	order *list.List // front is most recently used
	items map[string]*list.Element
}

type previewCacheEntry struct {
	key   string
	value any
	size  int64
}

// newPreviewCache returns nil (no caching) for a negative budget.
func newPreviewCache(maxBytes int64) *previewCache {
	switch {
	case maxBytes < 0:
		return nil
	case maxBytes == 0:
		maxBytes = defaultPreviewCacheBytes
	}
	return &previewCache{maxBytes: maxBytes, order: list.New(), items: map[string]*list.Element{}}
}

func (c *previewCache) get(key string) (any, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.items[key]
	if !ok {
		return nil, false
	}
	c.order.MoveToFront(el)
	return el.Value.(*previewCacheEntry).value, true
}

func (c *previewCache) put(key string, value any, size int64) {
	if size > c.maxBytes/2 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[key]; ok {
		c.remove(el)
	}
	c.items[key] = c.order.PushFront(&previewCacheEntry{key: key, value: value, size: size})
	c.used += size
	for c.used > c.maxBytes {
		c.remove(c.order.Back())
	}
}

func (c *previewCache) remove(el *list.Element) {
	e := el.Value.(*previewCacheEntry)
	c.order.Remove(el)
	delete(c.items, e.key)
	c.used -= e.size
}

// usedBytes reports the accounted size of the cached entries.
func (c *previewCache) usedBytes() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.used
}

func (c *previewCache) rendered(key string) *renderedSide {
	if v, ok := c.get(key); ok {
		r := v.(renderedSide)
		return &r
	}
	return nil
}

func (c *previewCache) putRendered(key string, r renderedSide) {
	c.put(key, r, int64(len(r.png)+proto.Size(r.info)))
}

func (c *previewCache) summary(key string) *preview.DiffSummary {
	if v, ok := c.get(key); ok {
		return v.(*preview.DiffSummary)
	}
	return nil
}

func (c *previewCache) putSummary(key string, s *preview.DiffSummary) {
	c.put(key, s, int64(unsafe.Sizeof(*s)))
}

func (c *previewCache) raw(key string) (rawSide, bool) {
	if v, ok := c.get(key); ok {
		return v.(rawSide), true
	}
	return rawSide{}, false
}

func (c *previewCache) putRaw(key string, r rawSide) {
	c.put(key, r, int64(len(r.data)))
}

func selTail(sel preview.Select) string {
	return fmt.Sprintf("%d|%d", sel.Level, sel.Face)
}

// renderKey names one side's rendered preview.
func renderKey(ident string, sel preview.Select, maxSize int) string {
	return fmt.Sprintf("r|%s|%s|%d", ident, selTail(sel), maxSize)
}

// compareKey names a pair's compare summary. Identities are length
// prefixed so a path containing the separator cannot alias another pair.
func compareKey(oldIdent, newIdent string, sel preview.Select) string {
	return fmt.Sprintf("c|%d:%s|%d:%s|%s", len(oldIdent), oldIdent, len(newIdent), newIdent, selTail(sel))
}

// rawKey names a side's raw texture bytes; they serve every level and face.
func rawKey(ident string) string { return "b|" + ident }

// imageFlightKey names one in-flight decode of a side's surface.
func imageFlightKey(ident string, sel preview.Select) string {
	return fmt.Sprintf("i|%s|%s", ident, selTail(sel))
}
