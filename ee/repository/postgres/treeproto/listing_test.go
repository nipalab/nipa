//go:build treeproto

package treeproto

import (
	"encoding/binary"
	"errors"
	"fmt"
	"sort"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/treehash"
)

// listingVersion is the leading format byte of an encoded listing.
const listingVersion = 1

// Entry is one name of a directory listing: a subdirectory (Dir, ID is the
// child tree id) or a file (ID is the file content id).
type Entry struct {
	Name     string
	Dir      bool
	Mode     int
	ID       int64
	Hash     domain.Hash
	Size     int64
	IsBinary bool
	Encoding string
}

// Listing is a decoded directory: entries sorted by name.
type Listing struct {
	Entries []Entry
}

// encodings maps the common encodings to one byte; others are spelled out.
var encodingCodes = map[string]byte{"raw": 0, "zstd": 1}
var encodingNames = []string{"raw", "zstd"}

const encodingOther = 0xff

// EncodeListing writes the v1 format:
//
//	version (1) | uvarint count | entries
//
// entry: kind (0 file, 1 dir) | uvarint shared name prefix with the previous
// entry | uvarint suffix length | suffix | uvarint mode | uvarint id | hash (32)
// and for a file: uvarint size | flags (bit 0 binary) | encoding code (and
// uvarint length + name when not a known code).
//
// Names are front-coded: listings are sorted, so neighbours share prefixes.
func EncodeListing(l *Listing) []byte {
	buf := make([]byte, 0, 16+len(l.Entries)*56)
	buf = append(buf, listingVersion)
	buf = binary.AppendUvarint(buf, uint64(len(l.Entries)))
	prev := ""
	for i := range l.Entries {
		e := &l.Entries[i]
		kind := byte(0)
		if e.Dir {
			kind = 1
		}
		buf = append(buf, kind)
		shared := commonPrefix(prev, e.Name)
		buf = binary.AppendUvarint(buf, uint64(shared))
		buf = binary.AppendUvarint(buf, uint64(len(e.Name)-shared))
		buf = append(buf, e.Name[shared:]...)
		buf = binary.AppendUvarint(buf, uint64(e.Mode))
		buf = binary.AppendUvarint(buf, uint64(e.ID))
		buf = append(buf, e.Hash[:]...)
		if !e.Dir {
			buf = binary.AppendUvarint(buf, uint64(e.Size))
			flags := byte(0)
			if e.IsBinary {
				flags |= 1
			}
			buf = append(buf, flags)
			if code, ok := encodingCodes[e.Encoding]; ok {
				buf = append(buf, code)
			} else {
				buf = append(buf, encodingOther)
				buf = binary.AppendUvarint(buf, uint64(len(e.Encoding)))
				buf = append(buf, e.Encoding...)
			}
		}
		prev = e.Name
	}
	return buf
}

func commonPrefix(a, b string) int {
	n := min(len(a), len(b))
	for i := 0; i < n; i++ {
		if a[i] != b[i] {
			return i
		}
	}
	return n
}

var errListing = errors.New("corrupt listing")

// DecodeListing parses EncodeListing's output. Names share one backing
// string, so a listing costs few allocations whatever its size.
func DecodeListing(b []byte) (*Listing, error) {
	if len(b) == 0 || b[0] != listingVersion {
		return nil, fmt.Errorf("%w: version", errListing)
	}
	pos := 1
	uv := func() (uint64, error) {
		v, n := binary.Uvarint(b[pos:])
		if n <= 0 {
			return 0, errListing
		}
		pos += n
		return v, nil
	}
	count, err := uv()
	if err != nil {
		return nil, err
	}
	if count > uint64(len(b)) {
		return nil, errListing
	}
	entries := make([]Entry, count)
	// arena holds every name back to back; names are sliced from it at the
	// end so the whole listing takes one string allocation.
	arena := make([]byte, 0, len(b))
	type span struct{ start, end int }
	spans := make([]span, count)
	prevStart, prevEnd := 0, 0
	for i := range entries {
		if pos >= len(b) {
			return nil, errListing
		}
		e := &entries[i]
		e.Dir = b[pos] == 1
		pos++
		shared, err := uv()
		if err != nil {
			return nil, err
		}
		suffix, err := uv()
		if err != nil {
			return nil, err
		}
		if int(shared) > prevEnd-prevStart || pos+int(suffix) > len(b) {
			return nil, errListing
		}
		start := len(arena)
		arena = append(arena, arena[prevStart:prevStart+int(shared)]...)
		arena = append(arena, b[pos:pos+int(suffix)]...)
		pos += int(suffix)
		spans[i] = span{start, len(arena)}
		prevStart, prevEnd = start, len(arena)
		mode, err := uv()
		if err != nil {
			return nil, err
		}
		e.Mode = int(mode)
		id, err := uv()
		if err != nil {
			return nil, err
		}
		e.ID = int64(id)
		if pos+32 > len(b) {
			return nil, errListing
		}
		copy(e.Hash[:], b[pos:pos+32])
		pos += 32
		if !e.Dir {
			size, err := uv()
			if err != nil {
				return nil, err
			}
			e.Size = int64(size)
			if pos+2 > len(b) {
				return nil, errListing
			}
			e.IsBinary = b[pos]&1 == 1
			code := b[pos+1]
			pos += 2
			if code == encodingOther {
				n, err := uv()
				if err != nil || pos+int(n) > len(b) {
					return nil, errListing
				}
				e.Encoding = string(b[pos : pos+int(n)])
				pos += int(n)
			} else if int(code) < len(encodingNames) {
				e.Encoding = encodingNames[code]
			} else {
				return nil, errListing
			}
		}
	}
	names := string(arena)
	for i := range entries {
		entries[i].Name = names[spans[i].start:spans[i].end]
	}
	return &Listing{Entries: entries}, nil
}

// Sort orders the entries by name.
func (l *Listing) Sort() {
	sort.Slice(l.Entries, func(i, j int) bool { return l.Entries[i].Name < l.Entries[j].Name })
}

// TreeHash is the directory hash today's server stores for the same content
// (internal/treehash): file names, hashes and mode classes, subdirectory
// names and hashes.
func (l *Listing) TreeHash() domain.Hash {
	var files []treehash.FileEntry
	var trees []treehash.TreeEntry
	for _, e := range l.Entries {
		if e.Dir {
			trees = append(trees, treehash.TreeEntry{Name: e.Name, Hash: e.Hash})
		} else {
			files = append(files, treehash.FileEntry{Name: e.Name, Hash: e.Hash, Mode: e.Mode})
		}
	}
	return treehash.TreeHash(files, trees)
}

// Find returns the index of name, or -1.
func (l *Listing) Find(name string) int {
	i := sort.Search(len(l.Entries), func(i int) bool { return l.Entries[i].Name >= name })
	if i < len(l.Entries) && l.Entries[i].Name == name {
		return i
	}
	return -1
}

// Clone copies the entry slice so a cached listing is never edited in place.
func (l *Listing) Clone() *Listing {
	return &Listing{Entries: append([]Entry(nil), l.Entries...)}
}

func testListing(n int) *Listing {
	l := &Listing{}
	for i := 0; i < n; i++ {
		var h domain.Hash
		binary.BigEndian.PutUint64(h[:], uint64(i)*0x9e3779b97f4a7c15)
		binary.BigEndian.PutUint64(h[8:], uint64(i)*0xbf58476d1ce4e5b9)
		binary.BigEndian.PutUint64(h[16:], uint64(i)*0x94d049bb133111eb)
		binary.BigEndian.PutUint64(h[24:], uint64(i)+12345)
		l.Entries = append(l.Entries, Entry{
			Name: fmt.Sprintf("f%06d.txt", i), Mode: 0o644, ID: int64(1_000_000 + i*3), Hash: h,
			Size: int64(1000 + i*7), IsBinary: i%5 == 0, Encoding: []string{"raw", "zstd", "lz-other"}[i%3],
		})
	}
	l.Entries = append(l.Entries, Entry{Name: "sub", Dir: true, Mode: 0o444, ID: 77, Hash: domain.Hash{1}})
	l.Sort()
	return l
}

func TestListingRoundTrip(t *testing.T) {
	for _, n := range []int{0, 1, 70, 10_000} {
		l := testListing(n)
		got, err := DecodeListing(EncodeListing(l))
		require.NoError(t, err)
		require.Equal(t, l.Entries, got.Entries)
		require.Equal(t, l.TreeHash(), got.TreeHash())
	}
	_, err := DecodeListing([]byte{2})
	require.Error(t, err)
	_, err = DecodeListing(EncodeListing(testListing(5))[:40])
	require.Error(t, err)
	require.Equal(t, 0, testListing(3).Find("f000000.txt"))
	require.Equal(t, -1, testListing(3).Find("nope"))
}

func benchmarkEncode(b *testing.B, n int) {
	l := testListing(n)
	b.ReportAllocs()
	var size int
	for b.Loop() {
		size = len(EncodeListing(l))
	}
	b.ReportMetric(float64(size), "bytes")
}

func benchmarkDecode(b *testing.B, n int) {
	enc := EncodeListing(testListing(n))
	b.ReportAllocs()
	b.SetBytes(int64(len(enc)))
	for b.Loop() {
		if _, err := DecodeListing(enc); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkListingEncode70(b *testing.B)    { benchmarkEncode(b, 70) }
func BenchmarkListingEncode10000(b *testing.B) { benchmarkEncode(b, 10_000) }
func BenchmarkListingDecode70(b *testing.B)    { benchmarkDecode(b, 70) }
func BenchmarkListingDecode10000(b *testing.B) { benchmarkDecode(b, 10_000) }

// BenchmarkListingTreeHash10000 is the rehash a push into a 10,000-entry
// directory pays (today's push pays it too).
func BenchmarkListingTreeHash10000(b *testing.B) {
	l := testListing(10_000)
	for b.Loop() {
		_ = l.TreeHash()
	}
}
