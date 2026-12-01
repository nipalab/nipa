package treelisting

import (
	"encoding/binary"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

// rawEntry writes one entry the way Encode would, without any validation, so
// tests can build listings that break exactly one rule.
type rawEntry struct {
	tag          byte
	shared       uint64
	suffix       string
	mode, id     uint64
	size         uint64
	otherEnc     *string
	hash         []byte // nil: 32 zero bytes
	skipFileTail bool
}

func (r rawEntry) append(b []byte) []byte {
	b = append(b, r.tag)
	b = binary.AppendUvarint(b, r.shared)
	b = binary.AppendUvarint(b, uint64(len(r.suffix)))
	b = append(b, r.suffix...)
	b = binary.AppendUvarint(b, r.mode)
	b = binary.AppendUvarint(b, r.id)
	if r.hash == nil {
		b = append(b, make([]byte, hashSize)...)
	} else {
		b = append(b, r.hash...)
	}
	if r.tag&tagDir == 0 && !r.skipFileTail {
		b = binary.AppendUvarint(b, r.size)
		if r.otherEnc != nil {
			b = binary.AppendUvarint(b, uint64(len(*r.otherEnc)))
			b = append(b, *r.otherEnc...)
		}
	}
	return b
}

func rawListing(entries ...rawEntry) []byte {
	b := []byte{Version1}
	b = binary.AppendUvarint(b, uint64(len(entries)))
	for _, e := range entries {
		b = e.append(b)
	}
	return b
}

func str(s string) *string { return &s }

func TestRawListingMatchesEncode(t *testing.T) {
	// The hand-written writer agrees with Encode, so the corrupt cases below
	// differ from a valid listing in the one way they name.
	got := rawListing(
		rawEntry{tag: 0, suffix: "a", mode: 1, id: 2, size: 3},
		rawEntry{tag: 1 | 0, shared: 1, suffix: "b", mode: 4, id: 5},
		rawEntry{tag: 63 << 2, suffix: "c", size: 6, otherEnc: str("lz4")},
	)
	want := mustEncode(t, []Entry{
		{Name: "a", Mode: 1, ID: 2, Size: 3, Encoding: "raw"},
		{Name: "ab", Kind: KindDir, Mode: 4, ID: 5},
		{Name: "c", Size: 6, Encoding: "lz4"},
	})
	require.Equal(t, want, got)
}

func TestDecodeRejectsCorruptInput(t *testing.T) {
	overflow := []byte{0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x01} // 1<<63
	file := rawEntry{suffix: "a"}
	withTail := func(entries ...rawEntry) []byte { return rawListing(entries...) }
	patch := func(b []byte, at int, v ...byte) []byte {
		out := append([]byte(nil), b...)
		copy(out[at:], v)
		return out
	}
	// a valid one-file listing: version, count, tag, shared, len, "a", mode,
	// id, hash(32), size.
	one := withTail(file)
	require.Len(t, one, 2+1+1+1+1+1+1+32+1)

	cases := map[string][]byte{
		"empty input":           {},
		"count truncated":       {Version1},
		"count non-minimal":     {Version1, 0x80, 0x00},
		"count overflow":        append([]byte{Version1}, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x02),
		"count too long varint": append([]byte{Version1}, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x01),
		"count beyond input":    {Version1, 5, 0, 0, 1, 'a'},
		"huge count":            append(append([]byte{Version1}, binary.AppendUvarint(nil, 1<<40)...), make([]byte, 64)...),
		"trailing bytes":        append(append([]byte(nil), one...), 0),
		"empty listing trailer": append([]byte{Version1, 0}, make([]byte, 40)...),
		"directory extra bits":  withTail(rawEntry{tag: tagDir | tagBinary, suffix: "a"}),
		"reserved encoding":     withTail(rawEntry{tag: 2 << encodingShift, suffix: "a"}),
		"shared beyond prev":    withTail(rawEntry{shared: 1, suffix: "a"}),
		"empty suffix":          withTail(rawEntry{suffix: ""}, file),
		"name with slash":       withTail(rawEntry{suffix: "a/b"}),
		"duplicate name": withTail(file,
			rawEntry{shared: 1, suffix: ""}),
		"duplicate name kinds": withTail(file, rawEntry{tag: tagDir, shared: 0, suffix: "a"}),
		"non-longest shared":   withTail(rawEntry{suffix: "ab"}, rawEntry{shared: 0, suffix: "ac"}),
		"out of order":         withTail(rawEntry{suffix: "b"}, rawEntry{suffix: "a"}),
		"out of order shared":  withTail(rawEntry{suffix: "ab"}, rawEntry{shared: 1, suffix: "a"}),
		"prefix after longer":  withTail(rawEntry{suffix: "ab"}, rawEntry{shared: 0, suffix: "a"}),
		"mode out of range":    patchVarint(t, file, "mode", overflow),
		"id negative":          patchVarint(t, file, "id", overflow),
		"size negative":        patchVarint(t, file, "size", overflow),
		"size truncated":       withTail(rawEntry{suffix: "a", skipFileTail: true}),
		"hash truncated":       withTail(rawEntry{suffix: "a", hash: []byte{1, 2, 3}, skipFileTail: true}),
		"other encoding known": withTail(rawEntry{tag: encodingOther << encodingShift, suffix: "a", otherEnc: str("raw")}),
		"other encoding cut":   withTail(rawEntry{tag: encodingOther << encodingShift, suffix: "a"}),
		"suffix length beyond": patch(one, 4, 0x7f),
		"name length overflow": append(append([]byte{Version1, 1, 0, 0}, overflow...), make([]byte, 40)...),
		"mode non-minimal":     append(append([]byte{Version1, 1, 0, 0, 1, 'a'}, 0x80, 0x00), make([]byte, 40)...),
	}
	// "other encoding long" claims more bytes than follow.
	long := withTail(rawEntry{tag: encodingOther << encodingShift, suffix: "a", otherEnc: str("x")})
	cases["other encoding long"] = long[:len(long)-1]
	// A shared-prefix varint of 1<<63.
	cases["shared overflow"] = append(append([]byte{Version1, 1, 0}, overflow...), make([]byte, 40)...)

	for name, b := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := Decode(b)
			require.ErrorIs(t, err, ErrCorrupt)
			// The iterator reports the same failure, and Find never panics.
			if l, err := Open(b); err == nil {
				it := l.Iter()
				for it.Next() {
				}
				require.ErrorIs(t, it.Err(), ErrCorrupt)
				_, _, _ = l.Find("a")
				_, _, _ = l.Find("zzz")
			}
		})
	}
}

// patchVarint returns the one-file listing of e with the named varint field
// replaced by v.
func patchVarint(t *testing.T, e rawEntry, field string, v []byte) []byte {
	t.Helper()
	b := []byte{Version1, 1, e.tag, 0, byte(len(e.suffix))}
	b = append(b, e.suffix...)
	switch field {
	case "mode":
		b = append(b, v...)
		b = append(b, 0)
		b = append(b, make([]byte, hashSize)...)
		b = append(b, 0)
	case "id":
		b = append(b, 0)
		b = append(b, v...)
		b = append(b, make([]byte, hashSize)...)
		b = append(b, 0)
	case "size":
		b = append(b, 0, 0)
		b = append(b, make([]byte, hashSize)...)
		b = append(b, v...)
	default:
		t.Fatalf("unknown field %s", field)
	}
	return b
}

func TestDecodeRejectsEveryTruncation(t *testing.T) {
	b := mustEncode(t, testEntries(40))
	for n := 0; n < len(b); n++ {
		_, err := Decode(b[:n])
		require.ErrorIs(t, err, ErrCorrupt, "prefix of %d bytes", n)
	}
}

// TestDecodeSingleByteChanges flips every byte of a listing: each result is
// rejected or decodes to a listing that encodes back to exactly those bytes
// (the encoding is canonical), and nothing panics.
func TestDecodeSingleByteChanges(t *testing.T) {
	b := mustEncode(t, testEntries(40))
	for i := range b {
		for _, x := range []byte{0x01, 0x80, 0xff} {
			c := append([]byte(nil), b...)
			c[i] ^= x
			entries, err := Decode(c)
			if err != nil {
				var version *UnsupportedVersionError
				require.True(t, errors.Is(err, ErrCorrupt) || errors.As(err, &version), "byte %d: %v", i, err)
				continue
			}
			again, err := Encode(entries)
			require.NoError(t, err)
			require.Equal(t, c, again, "byte %d", i)
		}
	}
}

// restartListing is 33 entries named n00..n32: restart points at entries 16
// and 32.
func restartListing(t *testing.T) ([]Entry, []byte, *Listing) {
	t.Helper()
	var entries []Entry
	for i := 0; i < 33; i++ {
		entries = append(entries, Entry{Name: fmt.Sprintf("n%02d", i), ID: int64(i), Encoding: "raw"})
	}
	b := mustEncode(t, entries)
	l, err := Open(b)
	require.NoError(t, err)
	return entries, b, l
}

func TestDecodeRejectsBadRestarts(t *testing.T) {
	_, b, l := restartListing(t)
	tableStart := len(b) - 2*restartSize
	bodyStart := tableStart - len(l.body)
	off16 := int(binary.LittleEndian.Uint32(b[tableStart:]))

	set := func(at int, v uint32) []byte {
		c := append([]byte(nil), b...)
		binary.LittleEndian.PutUint32(c[at:], v)
		return c
	}
	cases := map[string][]byte{
		"offset points elsewhere": set(tableStart, uint32(off16+1)),
		"offset out of range":     set(tableStart+restartSize, 1<<30),
		"second offset swapped":   set(tableStart+restartSize, uint32(off16)),
	}
	// A restart entry that shares a prefix: n16 written as shared 1 + "16".
	shares := append([]byte(nil), b...)
	shares[bodyStart+off16+1] = 1
	cases["restart shares prefix"] = shares
	// A restart entry out of order: n16 spelled n00.
	order := append([]byte(nil), b...)
	copy(order[bodyStart+off16+3:], "n00")
	cases["restart out of order"] = order

	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := Decode(c)
			require.ErrorIs(t, err, ErrCorrupt)
		})
	}
	// Find reports what it reads: a restart offset beyond the body is an error.
	bad, err := Open(set(tableStart+restartSize, 1<<30))
	require.NoError(t, err)
	_, _, err = bad.Find("n40")
	require.ErrorIs(t, err, ErrCorrupt)
	// A lookup whose search never reaches the bad offset still succeeds.
	_, ok, err := bad.Find("n05")
	require.NoError(t, err)
	require.True(t, ok)
	// A restart that shares a prefix fails Find's restart read.
	sharesL, err := Open(shares)
	require.NoError(t, err)
	_, _, err = sharesL.Find("n20")
	require.ErrorIs(t, err, ErrCorrupt)
}

func TestFind(t *testing.T) {
	entries, _, l := restartListing(t)
	for _, e := range entries {
		got, ok, err := l.Find(e.Name)
		require.NoError(t, err)
		require.True(t, ok)
		require.Equal(t, e, got)
	}
	for _, missing := range []string{"", "a", "n", "n0", "n015", "n16a", "n33", "n99", "o", "\xff"} {
		_, ok, err := l.Find(missing)
		require.NoError(t, err)
		require.False(t, ok, missing)
	}
	empty, err := Open(mustEncode(t, nil))
	require.NoError(t, err)
	_, ok, err := empty.Find("a")
	require.NoError(t, err)
	require.False(t, ok)
}

func TestFindLarge(t *testing.T) {
	entries := testEntries(5000)
	l, err := Open(mustEncode(t, entries))
	require.NoError(t, err)
	for i := 0; i < len(entries); i += 7 {
		got, ok, err := l.Find(entries[i].Name)
		require.NoError(t, err)
		require.True(t, ok)
		require.Equal(t, entries[i], got)
	}
	_, ok, err := l.Find("f000001.txu")
	require.NoError(t, err)
	require.False(t, ok)
}

func TestFindCorruptEntryInGroup(t *testing.T) {
	_, b, l := restartListing(t)
	tableStart := len(b) - 2*restartSize
	bodyStart := tableStart - len(l.body)
	off16 := int(binary.LittleEndian.Uint32(b[tableStart:]))
	// Corrupt the tag of entry 17 (the one after restart 16).
	c := append([]byte(nil), b...)
	entry17 := bodyStart + off16 + 1 + 1 + 1 + 3 + 1 + 1 + hashSize + 1
	require.Equal(t, byte(0), c[entry17])
	c[entry17] = 0xff
	cl, err := Open(c)
	require.NoError(t, err)
	_, _, err = cl.Find("n18")
	require.ErrorIs(t, err, ErrCorrupt)
	got, ok, err := cl.Find("n16")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "n16", got.Name)
}
