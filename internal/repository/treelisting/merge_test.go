package treelisting

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/domain"
)

func names(entries []Entry) []string {
	out := make([]string, len(entries))
	for i := range entries {
		out[i] = entries[i].Name
	}
	return out
}

func TestMerge_PutsReplaceAddAndDeletesDrop(t *testing.T) {
	base := []Entry{
		{Name: "a.txt", Mode: 0o644, ID: 1, Hash: testHash(1), Size: 1},
		{Name: "dir", Kind: KindDir, Mode: 0o444, ID: 2, Hash: testHash(2)},
		{Name: "gone.txt", Mode: 0o644, ID: 3, Hash: testHash(3), Size: 3},
		{Name: "keep", Kind: KindDir, Mode: 0o555, ID: 4, Hash: testHash(4)},
		{Name: "z.txt", Mode: 0o755, ID: 5, Hash: testHash(5), Size: 5, IsBinary: true, Encoding: "zstd"},
	}
	encoded, err := Encode(base)
	require.NoError(t, err)
	l, err := Open(encoded)
	require.NoError(t, err)

	puts := []Entry{
		{Name: "zz", Kind: KindDir, Mode: 0o444, ID: 9, Hash: testHash(9)},  // added after the last entry
		{Name: "a.txt", Mode: 0o644, ID: 6, Hash: testHash(6), Size: 6},     // replaces a file
		{Name: "dir", Mode: 0o644, ID: 7, Hash: testHash(7), Size: 7},       // replaces a directory by a file
		{Name: "b.txt", Mode: 0o644, ID: 8, Hash: testHash(8), Size: 8},     // added between entries
		{Name: "0first", Mode: 0o644, ID: 10, Hash: testHash(10), Size: 10}, // added before the first entry
	}
	got, err := l.Merge(puts, []string{"gone.txt"})
	require.NoError(t, err)
	require.Equal(t, []string{"0first", "a.txt", "b.txt", "dir", "keep", "z.txt", "zz"}, names(got))
	require.Equal(t, int64(6), got[1].ID)
	require.Equal(t, KindFile, got[3].Kind)
	require.Equal(t, base[3], got[4], "untouched entries are carried over as stored")
	require.Equal(t, base[4], got[5])
	_, err = Encode(got)
	require.NoError(t, err)

	// The puts were not reordered in place.
	require.Equal(t, "zz", puts[0].Name)
}

func TestMerge_EmptyAndNil(t *testing.T) {
	var l *Listing
	got, err := l.Merge([]Entry{{Name: "b"}, {Name: "a"}}, nil)
	require.NoError(t, err)
	require.Equal(t, []string{"a", "b"}, names(got))

	got, err = MergeEntries(nil, nil, nil)
	require.NoError(t, err)
	require.Empty(t, got)
	_, err = MergeEntries(nil, nil, []string{"a", "b"})
	require.ErrorIs(t, err, ErrInvalidEntry, "nothing to delete from an empty listing")

	empty, err := Open([]byte{Version1, 0})
	require.NoError(t, err)
	got, err = empty.Merge(nil, nil)
	require.NoError(t, err)
	require.Empty(t, got)
}

func TestMerge_DeletesEverything(t *testing.T) {
	base := []Entry{{Name: "a"}, {Name: "b"}, {Name: "c"}}
	got, err := MergeEntries(base, nil, []string{"c", "a", "b"})
	require.NoError(t, err)
	require.Empty(t, got)
}

func TestMerge_RefusesChangesThatDoNotFit(t *testing.T) {
	base := []Entry{{Name: "a"}, {Name: "c"}}
	cases := map[string]struct {
		puts    []Entry
		deletes []string
		want    string
	}{
		"put twice":                    {puts: []Entry{{Name: "b"}, {Name: "b"}}, want: `"b" is put twice`},
		"deleted twice":                {deletes: []string{"a", "a"}, want: `"a" is deleted twice`},
		"put and deleted":              {puts: []Entry{{Name: "a"}}, deletes: []string{"a"}, want: `"a" is both put and deleted`},
		"put and deleted, not in base": {puts: []Entry{{Name: "b"}}, deletes: []string{"b"}, want: `"b" is both put and deleted`},
		"delete before an entry":       {deletes: []string{"b"}, want: `deleted "b" is not in the listing`},
		"delete after the last":        {deletes: []string{"d"}, want: `deleted "d" is not in the listing`},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := MergeEntries(base, tc.puts, tc.deletes)
			require.ErrorIs(t, err, ErrInvalidEntry)
			require.ErrorContains(t, err, tc.want)
		})
	}
}

func TestMerge_CorruptListing(t *testing.T) {
	encoded, err := Encode([]Entry{{Name: "a"}, {Name: "b"}})
	require.NoError(t, err)
	encoded[len(encoded)-1] ^= 0xff
	l, err := Open(encoded)
	require.NoError(t, err)
	_, err = l.Merge(nil, nil)
	require.ErrorIs(t, err, ErrCorrupt)
}

// TestMerge_MatchesRebuild checks Merge against rebuilding the listing from a
// map, over random listings and changes.
func TestMerge_MatchesRebuild(t *testing.T) {
	rng := rand.New(rand.NewPCG(7, 11))
	for round := 0; round < 200; round++ {
		byName := map[string]Entry{}
		n := rng.IntN(60)
		for i := 0; i < n; i++ {
			name := fmt.Sprintf("n%03d", rng.IntN(100))
			byName[name] = Entry{Name: name, ID: int64(i), Hash: testHash(i), Size: int64(i)}
		}
		base := make([]Entry, 0, len(byName))
		for _, e := range byName {
			base = append(base, e)
		}
		SortEntries(base)

		var puts []Entry
		var deletes []string
		touched := map[string]bool{}
		for i := 0; i < rng.IntN(20); i++ {
			name := fmt.Sprintf("n%03d", rng.IntN(100))
			if touched[name] {
				continue
			}
			touched[name] = true
			if _, ok := byName[name]; ok && rng.IntN(2) == 0 {
				deletes = append(deletes, name)
				delete(byName, name)
				continue
			}
			e := Entry{Name: name, Kind: KindDir, ID: int64(1000 + i), Hash: domain.Hash{byte(i)}}
			puts = append(puts, e)
			byName[name] = e
		}
		want := make([]Entry, 0, len(byName))
		for _, e := range byName {
			want = append(want, e)
		}
		SortEntries(want)

		got, err := MergeEntries(base, puts, deletes)
		require.NoError(t, err)
		if len(want) == 0 {
			require.Empty(t, got)
			continue
		}
		require.Equal(t, want, got, "round %d", round)
		require.True(t, slices.IsSortedFunc(got, compareEntries))
	}
}

func BenchmarkMerge(b *testing.B) {
	for _, n := range []int{70, 10_000} {
		encoded, err := Encode(testEntries(n))
		if err != nil {
			b.Fatal(err)
		}
		put := Entry{Name: "f000007.txt", Mode: 0o644, ID: 1, Hash: testHash(99), Size: 3}
		b.Run(fmt.Sprintf("entries=%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				l, err := Open(encoded)
				if err != nil {
					b.Fatal(err)
				}
				merged, err := l.Merge([]Entry{put}, nil)
				if err != nil {
					b.Fatal(err)
				}
				if _, err := Encode(merged); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
