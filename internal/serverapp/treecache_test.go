package serverapp

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/config"
	"github.com/nipalab/nipa/internal/obs"
)

func TestNewTreeCache(t *testing.T) {
	require.Nil(t, NewTreeCache(&config.Config{TreeCacheBytes: 0}, obs.NewMetrics()), "0 disables the cache")
	require.Nil(t, NewTreeCache(&config.Config{TreeCacheBytes: -1}, nil))

	metrics := obs.NewMetrics()
	cache := NewTreeCache(&config.Config{TreeCacheBytes: 1 << 20}, metrics)
	require.NotNil(t, cache)
	require.Equal(t, int64(1<<20), cache.Budget())
	_, ok := cache.Tree(1)
	require.False(t, ok)

	stats := TreeCacheStats(cache)
	require.Equal(t, int64(1<<20), stats.Budget)
	require.Equal(t, "trees", stats.Kinds[0].Kind)
	require.Equal(t, uint64(1), stats.Kinds[0].Misses)

	rr := httptest.NewRecorder()
	metrics.Handler().ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	require.Contains(t, rr.Body.String(), `nipa_tree_cache_misses_total{kind="trees"} 1`)
	require.Contains(t, rr.Body.String(), "nipa_tree_cache_budget_bytes 1.048576e+06")
}
