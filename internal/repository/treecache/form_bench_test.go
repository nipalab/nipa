package treecache

import (
	"crypto/sha256"
	"fmt"
	"testing"

	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/repository/treelisting"
)

// testEntries is a listing of n entries named like the everyday mix's files
// (a few sub-directories, the rest files).
func testEntries(n int) []treelisting.Entry {
	entries := make([]treelisting.Entry, n)
	for i := range entries {
		e := &entries[i]
		e.ID = int64(1_000_000 + i)
		e.Hash = domain.Hash(sha256.Sum256([]byte(fmt.Sprint(i))))
		if i%20 == 0 {
			e.Name = fmt.Sprintf("dir_%06d", i)
			e.Kind = treelisting.KindDir
			e.Mode = 0o755
			continue
		}
		e.Name = fmt.Sprintf("asset_%06d.txt", i)
		e.Kind = treelisting.KindFile
		e.Mode = 0o644
		e.Size = int64(1000 + i)
		e.Encoding = treelisting.EncodingRaw
	}
	treelisting.SortEntries(entries)
	return entries
}

func encoded(tb testing.TB, n int) []byte {
	tb.Helper()
	b, err := treelisting.Encode(testEntries(n))
	if err != nil {
		tb.Fatal(err)
	}
	return b
}

// BenchmarkCachedForm compares the two forms a cached listing could take,
// per read path: the encoded bytes (every hit decodes, or opens and finds)
// and the decoded entries (every hit only builds the caller's values). It
// reports the bytes each form keeps per entry. The decoded form is what the
// cache keeps (docs/internals/server.md "Tree cache").
func BenchmarkCachedForm(b *testing.B) {
	for _, n := range []int{63, 10_000, 100_000} {
		raw := encoded(b, n)
		entries, err := treelisting.Decode(raw)
		if err != nil {
			b.Fatal(err)
		}
		tree := NewTree(1, 1, domain.Hash{}, entries)
		probe := entries[n/2].Name
		b.Run(fmt.Sprintf("level/raw/%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				e, err := treelisting.Decode(raw)
				if err != nil {
					b.Fatal(err)
				}
				treelisting.ToDomain(e, 1)
			}
			b.ReportMetric(float64(len(raw))/float64(n), "kept-B/entry")
		})
		b.Run(fmt.Sprintf("level/decoded/%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				tree.Domain()
			}
			b.ReportMetric(float64(tree.Size()+entryOverhead)/float64(n), "kept-B/entry")
		})
		b.Run(fmt.Sprintf("entries/raw/%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				e, err := treelisting.Decode(raw)
				if err != nil {
					b.Fatal(err)
				}
				NewTree(1, 1, domain.Hash{}, e).TreeEntries()
			}
		})
		b.Run(fmt.Sprintf("entries/decoded/%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				tree.TreeEntries()
			}
		})
		b.Run(fmt.Sprintf("find/raw/%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				l, err := treelisting.Open(raw)
				if err != nil {
					b.Fatal(err)
				}
				if _, ok, _ := l.Find(probe); !ok {
					b.Fatal("not found")
				}
			}
		})
		b.Run(fmt.Sprintf("find/decoded/%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, ok := tree.Find(probe); !ok {
					b.Fatal("not found")
				}
			}
		})
	}
}
