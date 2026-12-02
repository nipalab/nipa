package obs

import "github.com/prometheus/client_golang/prometheus"

// TreeCacheStats is a snapshot of the tree listing cache
// (internal/repository/treecache) for the metrics endpoint.
type TreeCacheStats struct {
	Budget  int64
	Bytes   int64
	Entries int64
	Kinds   []TreeCacheKindStats
}

// TreeCacheKindStats are the counters of one kind of cached value.
type TreeCacheKindStats struct {
	Kind      string
	Hits      uint64
	Misses    uint64
	Evictions uint64
	Rejected  uint64
}

// RegisterTreeCache exposes the tree listing cache: nipa_tree_cache_bytes,
// nipa_tree_cache_budget_bytes and nipa_tree_cache_entries, and per kind the
// counters nipa_tree_cache_hits_total, _misses_total, _evictions_total and
// _rejected_total (entries too big to cache).
func (m *Metrics) RegisterTreeCache(fn func() TreeCacheStats) {
	if m == nil || fn == nil {
		return
	}
	m.registry.MustRegister(newTreeCacheCollector(fn))
}

type treeCacheCollector struct {
	fn        func() TreeCacheStats
	bytes     *prometheus.Desc
	budget    *prometheus.Desc
	entries   *prometheus.Desc
	hits      *prometheus.Desc
	misses    *prometheus.Desc
	evictions *prometheus.Desc
	rejected  *prometheus.Desc
}

func newTreeCacheCollector(fn func() TreeCacheStats) *treeCacheCollector {
	name := func(n string) string { return metricsNamespace + "_tree_cache_" + n }
	kind := []string{"kind"}
	return &treeCacheCollector{
		fn:        fn,
		bytes:     prometheus.NewDesc(name("bytes"), "Bytes the tree listing cache holds (its own accounting).", nil, nil),
		budget:    prometheus.NewDesc(name("budget_bytes"), "Byte budget of the tree listing cache (TREE_CACHE_BYTES).", nil, nil),
		entries:   prometheus.NewDesc(name("entries"), "Entries the tree listing cache holds.", nil, nil),
		hits:      prometheus.NewDesc(name("hits_total"), "Tree cache lookups served from memory.", kind, nil),
		misses:    prometheus.NewDesc(name("misses_total"), "Tree cache lookups that went to the database.", kind, nil),
		evictions: prometheus.NewDesc(name("evictions_total"), "Entries evicted to stay within the budget.", kind, nil),
		rejected:  prometheus.NewDesc(name("rejected_total"), "Entries not cached because they are bigger than the largest admitted entry.", kind, nil),
	}
}

func (c *treeCacheCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- c.bytes
	ch <- c.budget
	ch <- c.entries
	ch <- c.hits
	ch <- c.misses
	ch <- c.evictions
	ch <- c.rejected
}

func (c *treeCacheCollector) Collect(ch chan<- prometheus.Metric) {
	s := c.fn()
	ch <- prometheus.MustNewConstMetric(c.bytes, prometheus.GaugeValue, float64(s.Bytes))
	ch <- prometheus.MustNewConstMetric(c.budget, prometheus.GaugeValue, float64(s.Budget))
	ch <- prometheus.MustNewConstMetric(c.entries, prometheus.GaugeValue, float64(s.Entries))
	for _, k := range s.Kinds {
		ch <- prometheus.MustNewConstMetric(c.hits, prometheus.CounterValue, float64(k.Hits), k.Kind)
		ch <- prometheus.MustNewConstMetric(c.misses, prometheus.CounterValue, float64(k.Misses), k.Kind)
		ch <- prometheus.MustNewConstMetric(c.evictions, prometheus.CounterValue, float64(k.Evictions), k.Kind)
		ch <- prometheus.MustNewConstMetric(c.rejected, prometheus.CounterValue, float64(k.Rejected), k.Kind)
	}
}
