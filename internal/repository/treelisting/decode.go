package treelisting

import (
	"bytes"
	"encoding/binary"
	"math"
)

// Listing is an encoded listing whose header has been checked. Opening costs
// O(1) and allocates nothing for the entries; Iter, Find and Decode read them
// on demand.
type Listing struct {
	count    int
	body     []byte // the entries
	restarts []byte // the restart table
}

// Open checks the version byte, the entry count and the restart table size of
// b. An unknown version is an *UnsupportedVersionError; anything else wrong
// wraps ErrCorrupt. The returned Listing reads b in place, so b must not be
// changed while it is in use.
func Open(b []byte) (*Listing, error) {
	if len(b) == 0 {
		return nil, corrupt("empty input")
	}
	if b[0] != Version1 {
		return nil, &UnsupportedVersionError{Version: b[0]}
	}
	count, pos, err := readUvarint(b, 1)
	if err != nil {
		return nil, corrupt("entry count: %v", err)
	}
	rest := uint64(len(b) - pos)
	// Every entry takes at least minEntrySize bytes: an untrusted count never
	// sizes an allocation the input cannot back.
	// The first test keeps the product below from overflowing.
	if count > rest/uint64(minEntrySize) ||
		count*uint64(minEntrySize)+uint64(restartCount(int(count))*restartSize) > rest {
		return nil, corrupt("%d entries cannot fit in %d bytes", count, rest)
	}
	n := int(count)
	end := len(b) - restartCount(n)*restartSize
	return &Listing{count: n, body: b[pos:end], restarts: b[end:]}, nil
}

// Len is the number of entries.
func (l *Listing) Len() int { return l.count }

// Decode returns every entry of b. All names share one backing string, so a
// listing costs a few allocations whatever its size.
func Decode(b []byte) ([]Entry, error) {
	l, err := Open(b)
	if err != nil {
		return nil, err
	}
	return l.Decode()
}

// Decode returns every entry, verifying the whole listing.
func (l *Listing) Decode() ([]Entry, error) {
	entries := make([]Entry, l.count)
	// ends[i] is where name i ends in arena; it starts where name i-1 ends.
	ends := make([]int, l.count)
	// arena holds the names back to back.
	arena := make([]byte, 0, len(l.body))
	c := cursor{l: l}
	prevStart := 0
	for i := range entries {
		shared, suffix, err := c.next(&entries[i], arena[prevStart:])
		if err != nil {
			return nil, err
		}
		start := len(arena)
		// Front coding expands names, but a restart point every
		// RestartInterval entries bounds the names to RestartInterval times
		// the input: growth follows decoded bytes, not a claimed length.
		arena = append(arena, arena[prevStart:prevStart+shared]...)
		arena = append(arena, suffix...)
		ends[i] = len(arena)
		prevStart = start
	}
	if err := c.finish(); err != nil {
		return nil, err
	}
	names := string(arena)
	start := 0
	for i := range entries {
		entries[i].Name = names[start:ends[i]]
		start = ends[i]
	}
	return entries, nil
}

// Iterator walks a listing entry by entry without decoding it all.
type Iterator struct {
	c     cursor
	name  []byte
	entry Entry
	err   error
	done  bool
}

// Iter returns an iterator over the entries in name order.
func (l *Listing) Iter() *Iterator {
	return &Iterator{c: cursor{l: l}}
}

// Next advances to the next entry. It returns false at the end of the listing
// or on an error; Err tells which. The end is reached only after the whole
// listing verified, trailing bytes and restart table included.
func (it *Iterator) Next() bool {
	if it.done {
		return false
	}
	if it.c.index == it.c.l.count {
		it.done = true
		it.err = it.c.finish()
		return false
	}
	shared, suffix, err := it.c.next(&it.entry, it.name)
	if err != nil {
		it.done, it.err = true, err
		return false
	}
	it.name = append(it.name[:shared], suffix...)
	it.entry.Name = string(it.name)
	return true
}

// Entry is the current entry. It is overwritten by the next call to Next.
func (it *Iterator) Entry() *Entry { return &it.entry }

// Err is the error that ended the iteration, nil at a clean end.
func (it *Iterator) Err() error { return it.err }

// Find returns the entry called name. It binary-searches the restart points
// and decodes at most RestartInterval entries, so its cost does not grow with
// the listing beyond a logarithmic search. Find checks every byte it reads
// and never panics on corrupt input, but unlike Decode it does not verify the
// parts of the listing it skips.
func (l *Listing) Find(name string) (Entry, bool, error) {
	if l.count == 0 || name == "" {
		return Entry{}, false, nil
	}
	target := []byte(name)
	groups := restartCount(l.count) + 1
	// Find the last restart point whose name is <= target.
	lo, hi := 0, groups // invariant: restart names before lo are <= target
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		restartName, err := l.restartName(mid)
		if err != nil {
			return Entry{}, false, err
		}
		if bytes.Compare(restartName, target) <= 0 {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	if lo == 0 {
		return Entry{}, false, nil
	}
	group := lo - 1
	off, err := l.restartOffset(group)
	if err != nil {
		return Entry{}, false, err
	}
	c := cursor{l: l, pos: off, index: group * RestartInterval}
	var e Entry
	cur := make([]byte, 0, len(name)+16)
	end := min(c.index+RestartInterval, l.count)
	for c.index < end {
		shared, suffix, err := c.next(&e, cur)
		if err != nil {
			return Entry{}, false, err
		}
		cur = append(cur[:shared], suffix...)
		switch bytes.Compare(cur, target) {
		case 0:
			e.Name = name
			return e, true, nil
		case 1:
			return Entry{}, false, nil
		}
	}
	return Entry{}, false, nil
}

// restartOffset is the body offset of restart point group (entry
// group*RestartInterval).
func (l *Listing) restartOffset(group int) (int, error) {
	if group == 0 {
		return 0, nil
	}
	off := int64(binary.LittleEndian.Uint32(l.restarts[(group-1)*restartSize:]))
	if off >= int64(len(l.body)) {
		return 0, corrupt("restart offset %d out of range", off)
	}
	return int(off), nil
}

// restartName reads the whole name a restart point stores.
func (l *Listing) restartName(group int) ([]byte, error) {
	off, err := l.restartOffset(group)
	if err != nil {
		return nil, err
	}
	c := cursor{l: l, pos: off, index: group * RestartInterval}
	var e Entry
	shared, suffix, err := c.next(&e, nil)
	if err != nil {
		return nil, err
	}
	if shared != 0 {
		return nil, corrupt("restart entry %d shares a prefix", c.index-1)
	}
	return suffix, nil
}

// cursor decodes entries from a position of a listing body.
type cursor struct {
	l         *Listing
	pos       int
	index     int
	lastOther string
}

// next decodes the entry at the cursor into e (all fields but Name) given the
// previous entry's name, and returns the shared prefix length and the suffix
// (a slice of the input). It enforces every per-entry invariant.
func (c *cursor) next(e *Entry, prev []byte) (int, []byte, error) {
	b := c.l.body
	i := c.index
	if i%RestartInterval == 0 && i > 0 {
		off, err := c.l.restartOffset(i / RestartInterval)
		if err != nil {
			return 0, nil, err
		}
		if off != c.pos {
			return 0, nil, corrupt("restart offset of entry %d is %d, entry starts at %d", i, off, c.pos)
		}
	}
	if c.pos >= len(b) {
		return 0, nil, corrupt("entry %d: truncated", i)
	}
	tag := b[c.pos]
	pos := c.pos + 1
	// Every field but Name is set below: e may hold a previous entry.
	e.Size, e.Encoding = 0, ""
	if tag&tagDir != 0 {
		if tag != tagDir {
			return 0, nil, corrupt("entry %d: directory tag %#x", i, tag)
		}
		e.Kind, e.IsBinary = KindDir, false
	} else {
		e.Kind, e.IsBinary = KindFile, tag&tagBinary != 0
		code := tag >> encodingShift
		switch {
		case int(code) < len(encodingNames):
			e.Encoding = encodingNames[code]
		case code != encodingOther:
			return 0, nil, corrupt("entry %d: reserved encoding code %d", i, code)
		}
	}
	shared64, pos, err := readUvarint(b, pos)
	if err != nil {
		return 0, nil, corrupt("entry %d shared prefix: %v", i, err)
	}
	suffix, pos, err := readBytes(b, pos)
	if err != nil {
		return 0, nil, corrupt("entry %d name: %v", i, err)
	}
	if shared64 > uint64(len(prev)) {
		return 0, nil, corrupt("entry %d shares %d bytes of a %d-byte name", i, shared64, len(prev))
	}
	shared := int(shared64)
	if err := checkName(i, prev, shared, suffix); err != nil {
		return 0, nil, err
	}
	mode, pos, err := readInt(b, pos, math.MaxInt)
	if err != nil {
		return 0, nil, corrupt("entry %d mode: %v", i, err)
	}
	e.Mode = int(mode)
	if e.ID, pos, err = readInt[int64](b, pos, math.MaxInt64); err != nil {
		return 0, nil, corrupt("entry %d id: %v", i, err)
	}
	if len(b)-pos < hashSize {
		return 0, nil, corrupt("entry %d hash: truncated", i)
	}
	copy(e.Hash[:], b[pos:pos+hashSize])
	pos += hashSize
	if e.Kind == KindFile {
		if e.Size, pos, err = readInt[int64](b, pos, math.MaxInt64); err != nil {
			return 0, nil, corrupt("entry %d size: %v", i, err)
		}
		if tag>>encodingShift == encodingOther {
			var enc []byte
			if enc, pos, err = readBytes(b, pos); err != nil {
				return 0, nil, corrupt("entry %d encoding: %v", i, err)
			}
			if _, known := encodingCode(string(enc)); known {
				return 0, nil, corrupt("entry %d spells out the coded encoding %q", i, enc)
			}
			// Listings repeat their few encodings: reuse the last string.
			if string(enc) != c.lastOther {
				c.lastOther = string(enc)
			}
			e.Encoding = c.lastOther
		}
	}
	c.pos = pos
	c.index++
	return shared, suffix, nil
}

// checkName enforces non-empty, '/'-free, canonically front-coded and
// strictly increasing names.
func checkName(i int, prev []byte, shared int, suffix []byte) error {
	if len(suffix) == 0 {
		return corrupt("entry %d: empty name suffix", i)
	}
	if bytes.IndexByte(suffix, '/') >= 0 {
		return corrupt("entry %d: name holds '/'", i)
	}
	if i%RestartInterval == 0 {
		if shared != 0 {
			return corrupt("entry %d: restart entry shares a prefix", i)
		}
		if i > 0 && bytes.Compare(suffix, prev) <= 0 {
			return corrupt("entry %d: name out of order", i)
		}
		return nil
	}
	if shared < len(prev) {
		switch {
		case suffix[0] == prev[shared]:
			return corrupt("entry %d: shared prefix is not the longest", i)
		case suffix[0] < prev[shared]:
			return corrupt("entry %d: name out of order", i)
		}
	}
	return nil
}

// finish checks what follows the last entry: nothing but the restart table.
func (c *cursor) finish() error {
	if c.pos != len(c.l.body) {
		return corrupt("%d trailing bytes after the last entry", len(c.l.body)-c.pos)
	}
	return nil
}

// readUvarint reads a minimal uvarint at pos.
func readUvarint(b []byte, pos int) (uint64, int, error) {
	if pos < len(b) && b[pos] < 0x80 {
		return uint64(b[pos]), pos + 1, nil
	}
	var x uint64
	var s uint
	for i := 0; i < binary.MaxVarintLen64; i++ {
		if pos+i >= len(b) {
			return 0, 0, errTruncated
		}
		c := b[pos+i]
		if c < 0x80 {
			if i == binary.MaxVarintLen64-1 && c > 1 {
				return 0, 0, errOverflow
			}
			if i > 0 && c == 0 {
				return 0, 0, errNonMinimal
			}
			return x | uint64(c)<<s, pos + i + 1, nil
		}
		x |= uint64(c&0x7f) << s
		s += 7
	}
	return 0, 0, errOverflow
}

// readInt reads a uvarint no larger than limit.
func readInt[T int | int64](b []byte, pos int, limit T) (T, int, error) {
	v, pos, err := readUvarint(b, pos)
	if err != nil {
		return 0, 0, err
	}
	if v > uint64(limit) {
		return 0, 0, errOverflow
	}
	return T(v), pos, nil
}

// readBytes reads a uvarint length and that many bytes, bounded by the input.
func readBytes(b []byte, pos int) ([]byte, int, error) {
	n, pos, err := readUvarint(b, pos)
	if err != nil {
		return nil, 0, err
	}
	if n > uint64(len(b)-pos) {
		return nil, 0, errTruncated
	}
	end := pos + int(n)
	return b[pos:end:end], end, nil
}

type decodeError string

func (e decodeError) Error() string { return string(e) }

const (
	errTruncated  decodeError = "truncated"
	errOverflow   decodeError = "value out of range"
	errNonMinimal decodeError = "non-minimal varint"
)
