package treelisting

import (
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/chunker"
	"github.com/nipalab/nipa/internal/domain"
)

func testHash(i int) domain.Hash {
	var h domain.Hash
	binary.BigEndian.PutUint64(h[:], uint64(i)*0x9e3779b97f4a7c15)
	binary.BigEndian.PutUint64(h[8:], uint64(i)*0xbf58476d1ce4e5b9)
	binary.BigEndian.PutUint64(h[16:], uint64(i)*0x94d049bb133111eb)
	binary.BigEndian.PutUint64(h[24:], uint64(i)+12345)
	return h
}

// testEntries is the listing measured with a prototype before the tree
// redesign: n files named f000000.txt... and one sub-directory, sorted.
func testEntries(n int) []Entry {
	entries := make([]Entry, 0, n+1)
	for i := 0; i < n; i++ {
		entries = append(entries, Entry{
			Name: fmt.Sprintf("f%06d.txt", i), Mode: 0o644, ID: int64(1_000_000 + i*3), Hash: testHash(i),
			Size: int64(1000 + i*7), IsBinary: i%5 == 0, Encoding: []string{"raw", "zstd", "lz-other"}[i%3],
		})
	}
	entries = append(entries, Entry{Name: "sub", Kind: KindDir, Mode: 0o444, ID: 77, Hash: domain.Hash{1}})
	SortEntries(entries)
	return entries
}

func mustEncode(t testing.TB, entries []Entry) []byte {
	t.Helper()
	b, err := Encode(entries)
	require.NoError(t, err)
	return b
}

func requireRoundTrip(t *testing.T, entries []Entry) []byte {
	t.Helper()
	b := mustEncode(t, entries)
	got, err := Decode(b)
	require.NoError(t, err)
	if len(entries) == 0 {
		require.Empty(t, got)
	} else {
		require.Equal(t, entries, got)
	}
	again, err := Encode(got)
	require.NoError(t, err)
	require.Equal(t, b, again, "re-encoding a decoded listing must give the same bytes")

	l, err := Open(b)
	require.NoError(t, err)
	require.Equal(t, len(entries), l.Len())
	it := l.Iter()
	var walked []Entry
	for it.Next() {
		walked = append(walked, *it.Entry())
	}
	require.NoError(t, it.Err())
	require.False(t, it.Next())
	require.Equal(t, len(entries), len(walked))
	for i := range entries {
		require.Equal(t, entries[i], walked[i])
		found, ok, err := l.Find(entries[i].Name)
		require.NoError(t, err)
		require.True(t, ok, entries[i].Name)
		require.Equal(t, entries[i], found)
	}
	return b
}

func TestRoundTripFields(t *testing.T) {
	file := func(edit func(*Entry)) []Entry {
		e := Entry{Name: "a.txt", Mode: 0o644, ID: 42, Hash: testHash(1), Size: 10, Encoding: "raw"}
		edit(&e)
		return []Entry{e}
	}
	long := strings.Repeat("n", 64<<10)
	cases := map[string][]Entry{
		"empty listing":   nil,
		"one directory":   {{Name: "dir", Kind: KindDir, Mode: 0o444, ID: 3, Hash: testHash(2)}},
		"directory mode0": {{Name: "dir", Kind: KindDir}},
		"raw":             file(func(*Entry) {}),
		"zstd":            file(func(e *Entry) { e.Encoding = "zstd" }),
		"empty encoding":  file(func(e *Entry) { e.Encoding = "" }),
		"other encoding":  file(func(e *Entry) { e.Encoding = "lz4" }),
		"long encoding":   file(func(e *Entry) { e.Encoding = strings.Repeat("e", 300) }),
		"binary raw":      file(func(e *Entry) { e.IsBinary = true }),
		"binary zstd":     file(func(e *Entry) { e.IsBinary, e.Encoding = true, "zstd" }),
		"binary other":    file(func(e *Entry) { e.IsBinary, e.Encoding = true, "x" }),
		"zero size":       file(func(e *Entry) { e.Size = 0 }),
		"zero id/mode":    file(func(e *Entry) { e.ID, e.Mode = 0, 0 }),
		"int64 extremes": file(func(e *Entry) {
			e.ID, e.Size, e.Mode = math.MaxInt64, math.MaxInt64, math.MaxInt
		}),
		"legacy decimal mode": file(func(e *Entry) { e.Mode = 755 }),
		"zero hash":           file(func(e *Entry) { e.Hash = domain.Hash{} }),
		"non-ascii name":      file(func(e *Entry) { e.Name = "日本語 ファイル.txt" }),
		"non-utf8 name":       file(func(e *Entry) { e.Name = "\xff\xfe\x80" }),
		// Name semantics are the caller's: the codec stores what the server
		// holds, names admitted under older rules included.
		"backslash, NUL, dots": {{Name: ".", Kind: KindDir}, {Name: "..", Kind: KindDir}, {Name: "a\x00b\\c", Encoding: "raw"}},
		"max-length name":      file(func(e *Entry) { e.Name = long }),
		"prefix chain": {
			{Name: "a", Encoding: "raw"}, {Name: "ab", Kind: KindDir}, {Name: "abc", Encoding: "zstd"},
			{Name: "abd", Encoding: "raw"}, {Name: "b", Kind: KindDir},
		},
		"dir and file mix": testEntries(20),
	}
	for name, entries := range cases {
		t.Run(name, func(t *testing.T) { requireRoundTrip(t, entries) })
	}
}

func TestRoundTripSizes(t *testing.T) {
	for _, n := range []int{0, 1, 14, 15, 16, 17, 31, 32, 33, 70, 1000} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			entries := testEntries(n)
			b := requireRoundTrip(t, entries)
			require.Equal(t, restartCount(len(entries)), (len(entries)-1)/RestartInterval)
			l, err := Open(b)
			require.NoError(t, err)
			require.Len(t, l.restarts, restartCount(len(entries))*restartSize)
		})
	}
}

func TestEncodingConstantsMatchChunker(t *testing.T) {
	require.Equal(t, chunker.EncodingRaw, EncodingRaw)
	require.Equal(t, chunker.EncodingZstd, EncodingZstd)
	// Every value the chunker can store has a one-byte code.
	for _, enc := range []string{chunker.EncodingRaw, chunker.EncodingZstd} {
		_, ok := encodingCode(enc)
		require.True(t, ok, enc)
	}
	// A coded encoding costs no byte beyond the tag; another one is spelled.
	raw := mustEncode(t, []Entry{{Name: "a", Encoding: "raw"}})
	zstd := mustEncode(t, []Entry{{Name: "a", Encoding: "zstd"}})
	other := mustEncode(t, []Entry{{Name: "a", Encoding: "lz4"}})
	require.Equal(t, len(raw), len(zstd))
	require.Equal(t, len(raw)+1+3, len(other))
}

func TestEncodeRejectsInvalidInput(t *testing.T) {
	ok := Entry{Name: "b", Encoding: "raw"}
	cases := map[string][]Entry{
		"empty name":        {{Name: ""}},
		"slash":             {{Name: "a/b"}},
		"unsorted":          {ok, {Name: "a"}},
		"duplicate file":    {ok, ok},
		"duplicate kinds":   {{Name: "b", Kind: KindDir}, ok},
		"negative mode":     {{Name: "a", Mode: -1}},
		"negative id":       {{Name: "a", ID: -1}},
		"negative size":     {{Name: "a", Size: -1}},
		"unknown kind":      {{Name: "a", Kind: 7}},
		"dir with size":     {{Name: "a", Kind: KindDir, Size: 1}},
		"dir with binary":   {{Name: "a", Kind: KindDir, IsBinary: true}},
		"dir with encoding": {{Name: "a", Kind: KindDir, Encoding: "raw"}},
	}
	for name, entries := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := Encode(entries)
			require.ErrorIs(t, err, ErrInvalidEntry)
		})
	}
}

func TestDeterministic(t *testing.T) {
	entries := testEntries(500)
	first := mustEncode(t, entries)
	for i := 0; i < 3; i++ {
		require.Equal(t, first, mustEncode(t, entries))
	}
	// Builder order does not matter.
	shuffled := append([]Entry(nil), entries...)
	rand.New(rand.NewPCG(1, 2)).Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
	var b Builder
	for _, e := range shuffled {
		b.Add(e)
	}
	require.Equal(t, len(entries), b.Len())
	built, err := b.Encode()
	require.NoError(t, err)
	require.Equal(t, first, built)

	var dup Builder
	dup.Add(Entry{Name: "x", Encoding: "raw"})
	dup.Add(Entry{Name: "x", Kind: KindDir})
	_, err = dup.Encode()
	require.ErrorIs(t, err, ErrInvalidEntry)
}

func TestAppendKeepsPrefix(t *testing.T) {
	entries := testEntries(40)
	b, err := Append([]byte("prefix"), entries)
	require.NoError(t, err)
	require.Equal(t, "prefix", string(b[:6]))
	require.Equal(t, mustEncode(t, entries), b[6:])
	_, err = Append([]byte("x"), []Entry{{}})
	require.ErrorIs(t, err, ErrInvalidEntry)
}

// goldenEntries is the small listing whose bytes testdata/v1.hex pins.
func goldenEntries() []Entry {
	return []Entry{
		{Name: "README.md", Mode: 0o644, ID: 1, Hash: domain.Hash{0xaa}, Size: 120, Encoding: "zstd"},
		{Name: "assets", Kind: KindDir, Mode: 0o755, ID: 300, Hash: domain.Hash{0xbb, 0x01}},
		{Name: "assets.meta", Mode: 0o444, ID: 2, Hash: domain.Hash{0xcc}, Size: 0, Encoding: "raw"},
		{Name: "logo.png", Mode: 0o755, ID: math.MaxInt64, Hash: domain.Hash{0xdd}, Size: 1 << 40, IsBinary: true, Encoding: "raw"},
		{Name: "x.dat", Mode: 0o644, ID: 5, Hash: domain.Hash{0xee}, Size: 7, Encoding: "lz4"},
	}
}

// TestGoldenV1 fails on any change to the version 1 byte layout. Run with
// NIPA_UPDATE_GOLDEN=1 only when adding a test case, never to accept a layout
// change: a new layout is a new version.
func TestGoldenV1(t *testing.T) {
	path := filepath.Join("testdata", "v1.hex")
	got := mustEncode(t, goldenEntries())
	if os.Getenv("NIPA_UPDATE_GOLDEN") == "1" {
		var sb strings.Builder
		for i := 0; i < len(got); i += 32 {
			sb.WriteString(hex.EncodeToString(got[i:min(i+32, len(got))]))
			sb.WriteByte('\n')
		}
		require.NoError(t, os.WriteFile(path, []byte(sb.String()), 0o644))
	}
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	want, err := hex.DecodeString(strings.Join(strings.Fields(string(raw)), ""))
	require.NoError(t, err)
	require.Equal(t, want, got)
	decoded, err := Decode(want)
	require.NoError(t, err)
	require.Equal(t, goldenEntries(), decoded)
	// Spot checks of the documented layout.
	require.Equal(t, []byte{Version1, 5}, want[:2])
	require.Equal(t, byte(1<<encodingShift), want[2], "README.md: file, not binary, zstd")
	require.Equal(t, []byte{0, 9}, want[3:5], "no shared prefix, 9-byte suffix")
	require.Equal(t, "README.md", string(want[5:14]))
}

func TestSplitAndDomain(t *testing.T) {
	entries := goldenEntries()
	files, dirs := Split(entries)
	require.Len(t, files, 4)
	require.Len(t, dirs, 1)
	require.Equal(t, "assets", dirs[0].Name)
	require.True(t, dirs[0].IsDir())
	require.False(t, files[0].IsDir())

	domainFiles, domainDirs := ToDomain(entries, 99)
	require.Len(t, domainFiles, 4)
	require.Len(t, domainDirs, 1)
	logo := domainFiles[2]
	require.Equal(t, &domain.File{
		ID: math.MaxInt64, Hash: domain.Hash{0xdd}, Name: "logo.png", Mode: 0o755, TreeID: 99,
		SizeBytes: 1 << 40, IsBinary: true, Encoding: "raw",
	}, logo)
	require.Equal(t, &domain.TreeNode{ID: 300, Hash: domain.Hash{0xbb, 0x01}, Name: "assets", Mode: 0o755}, domainDirs[0])
	require.Nil(t, domainDirs[0].ParentID)

	// Domain values convert back to the same entries.
	back := []Entry{FileEntry(domainFiles[0]), DirEntry(domainDirs[0])}
	back = append(back, FileEntry(domainFiles[1]), FileEntry(domainFiles[2]), FileEntry(domainFiles[3]))
	require.Equal(t, entries, back)
}

func TestErrorTypes(t *testing.T) {
	_, err := Decode([]byte{2, 0})
	var version *UnsupportedVersionError
	require.True(t, errors.As(err, &version))
	require.Equal(t, byte(2), version.Version)
	require.Contains(t, err.Error(), "version 2")
	require.False(t, errors.Is(err, ErrCorrupt), "an unknown version is not corruption")
}
