package obs

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMetrics_RegisterTreeCache(t *testing.T) {
	m := NewMetrics()
	m.RegisterTreeCache(func() TreeCacheStats {
		return TreeCacheStats{Budget: 1024, Bytes: 512, Entries: 3, Kinds: []TreeCacheKindStats{
			{Kind: "trees", Hits: 7, Misses: 2, Evictions: 1, Rejected: 4},
		}}
	})
	body := scrapeMetrics(t, m)
	for _, line := range []string{
		"nipa_tree_cache_bytes 512",
		"nipa_tree_cache_budget_bytes 1024",
		"nipa_tree_cache_entries 3",
		`nipa_tree_cache_hits_total{kind="trees"} 7`,
		`nipa_tree_cache_misses_total{kind="trees"} 2`,
		`nipa_tree_cache_evictions_total{kind="trees"} 1`,
		`nipa_tree_cache_rejected_total{kind="trees"} 4`,
	} {
		require.Contains(t, body, line)
	}
}

func TestMetrics_RegisterTreeCacheNilSafe(t *testing.T) {
	var m *Metrics
	m.RegisterTreeCache(func() TreeCacheStats { return TreeCacheStats{} })
	NewMetrics().RegisterTreeCache(nil)
}
