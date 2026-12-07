package domain

import (
	"context"
	"sync/atomic"
)

// BulkRead marks the tree reads of one request that walks a whole tree once,
// such as the full recursive manifest a clone asks for. Such a walk reads
// every listing and chunk list of a commit, far more than an in-process
// cache keeps, and would only evict what everyday requests reuse; a
// repository that caches tree reads still serves its hits but admits only a
// bounded share of what it misses (see docs/internals/server.md "Tree
// cache"). It is safe for concurrent use.
type BulkRead struct {
	listingBytes atomic.Int64
}

type bulkReadKey struct{}

// ContextWithBulkRead returns a context whose tree reads count against b.
func ContextWithBulkRead(ctx context.Context, b *BulkRead) context.Context {
	if b == nil {
		return ctx
	}
	return context.WithValue(ctx, bulkReadKey{}, b)
}

// BulkReadFromContext returns the bulk read ctx carries, nil when none.
func BulkReadFromContext(ctx context.Context) *BulkRead {
	b, _ := ctx.Value(bulkReadKey{}).(*BulkRead)
	return b
}

// AdmitListing reports whether a listing of size bytes may still be cached
// for this read: true while the listings it admitted, size included, stay
// within limit bytes, and then it counts them.
func (b *BulkRead) AdmitListing(size, limit int64) bool {
	for {
		used := b.listingBytes.Load()
		if used+size > limit {
			return false
		}
		if b.listingBytes.CompareAndSwap(used, used+size) {
			return true
		}
	}
}
