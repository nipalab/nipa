package serverapp

import (
	"log/slog"

	"github.com/nipalab/nipa/internal/config"
	"github.com/nipalab/nipa/internal/obs"
	"github.com/nipalab/nipa/internal/repository/treecache"
)

// NewTreeCache builds the server's tree listing cache from TREE_CACHE_BYTES
// (nil, disabled, when it is 0 or less) and exposes its counters on
// metrics. The mains hand the same cache to the branch and push
// repositories (WithTreeCache).
func NewTreeCache(cfg *config.Config, metrics *obs.Metrics) *treecache.Cache {
	cache := treecache.New(cfg.TreeCacheBytes)
	if cache == nil {
		slog.Info("tree cache disabled (TREE_CACHE_BYTES <= 0)")
		return nil
	}
	slog.Info("tree cache enabled", "budget_bytes", cache.Budget(), "max_entry_bytes", cache.MaxEntry())
	metrics.RegisterTreeCache(func() obs.TreeCacheStats { return TreeCacheStats(cache) })
	return cache
}

// TreeCacheStats is the cache's snapshot in the metrics' shape.
func TreeCacheStats(cache *treecache.Cache) obs.TreeCacheStats {
	s := cache.Stats()
	out := obs.TreeCacheStats{Budget: s.Budget, Bytes: s.Bytes, Entries: s.Entries}
	for _, k := range s.Kinds {
		out.Kinds = append(out.Kinds, obs.TreeCacheKindStats{
			Kind:      k.Kind,
			Hits:      k.Hits,
			Misses:    k.Misses,
			Evictions: k.Evictions,
			Rejected:  k.Rejected,
		})
	}
	return out
}
