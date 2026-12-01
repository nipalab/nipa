package treelisting

import (
	"fmt"
	"sort"
	"testing"
)

var benchSizes = []int{70, 10_000, 100_000}

// noRestartSize is what the listing would take with every name front-coded
// against its predecessor and no restart table: the price of Find's index is
// the difference.
func noRestartSize(entries []Entry, encoded int) int {
	size := encoded - restartCount(len(entries))*restartSize
	for i := RestartInterval; i < len(entries); i += RestartInterval {
		size -= commonPrefix(entries[i-1].Name, entries[i].Name)
	}
	return size
}

func BenchmarkEncode(b *testing.B) {
	for _, n := range benchSizes {
		entries := testEntries(n)
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			b.ReportAllocs()
			var size int
			for b.Loop() {
				enc, err := Encode(entries)
				if err != nil {
					b.Fatal(err)
				}
				size = len(enc)
			}
			b.ReportMetric(float64(size)/float64(len(entries)), "B/entry")
			b.ReportMetric(float64(size-noRestartSize(entries, size))/float64(len(entries)), "index-B/entry")
		})
	}
}

func BenchmarkDecode(b *testing.B) {
	for _, n := range benchSizes {
		enc := mustEncode(b, testEntries(n))
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(enc)))
			for b.Loop() {
				if _, err := Decode(enc); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkIterate(b *testing.B) {
	for _, n := range benchSizes {
		enc := mustEncode(b, testEntries(n))
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				l, err := Open(enc)
				if err != nil {
					b.Fatal(err)
				}
				it := l.Iter()
				for it.Next() {
				}
				if it.Err() != nil {
					b.Fatal(it.Err())
				}
			}
		})
	}
}

// BenchmarkFind is one path-segment lookup from the encoded bytes (Open plus
// Find), what a path resolution pays per directory.
func BenchmarkFind(b *testing.B) {
	for _, n := range benchSizes {
		entries := testEntries(n)
		enc := mustEncode(b, entries)
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			b.ReportAllocs()
			i := 0
			for b.Loop() {
				l, err := Open(enc)
				if err != nil {
					b.Fatal(err)
				}
				if _, ok, err := l.Find(entries[i%len(entries)].Name); !ok || err != nil {
					b.Fatal("not found", err)
				}
				i += 7919
			}
		})
	}
}

// BenchmarkFindByFullDecode is the same lookup without the restart index:
// decode everything, then binary-search.
func BenchmarkFindByFullDecode(b *testing.B) {
	for _, n := range benchSizes {
		entries := testEntries(n)
		enc := mustEncode(b, entries)
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			b.ReportAllocs()
			i := 0
			for b.Loop() {
				got, err := Decode(enc)
				if err != nil {
					b.Fatal(err)
				}
				name := entries[i%len(entries)].Name
				j := sort.Search(len(got), func(k int) bool { return got[k].Name >= name })
				if j == len(got) || got[j].Name != name {
					b.Fatal("not found")
				}
				i += 7919
			}
		})
	}
}
