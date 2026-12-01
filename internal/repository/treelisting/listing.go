package treelisting

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/nipalab/nipa/internal/domain"
)

// Version1 is the leading format byte of the layout described in the package
// documentation.
const Version1 byte = 1

// RestartInterval is the distance, in entries, between two restart points of
// a version 1 listing. It is part of the format.
const RestartInterval = 16

// Encoding names with a one-byte code. They are the values chunker.EncodingRaw
// and chunker.EncodingZstd hold (a test pins that); every other string is
// spelled out.
const (
	EncodingRaw  = "raw"
	EncodingZstd = "zstd"
)

const (
	tagDir         byte = 1 << 0
	tagBinary      byte = 1 << 1
	encodingShift       = 2
	encodingOther  byte = 63
	hashSize            = len(domain.Hash{})
	restartSize         = 4
	minEntrySize        = 1 + 1 + 1 + 1 + 1 + 1 + hashSize // tag shared len suffix mode id hash
	maxRestartBody      = math.MaxUint32
)

var encodingNames = [...]string{EncodingRaw, EncodingZstd}

// encodingCode is the one-byte code of a known encoding.
func encodingCode(enc string) (byte, bool) {
	switch enc {
	case EncodingRaw:
		return 0, true
	case EncodingZstd:
		return 1, true
	}
	return encodingOther, false
}

// Kind tells a file entry from a sub-directory entry.
type Kind uint8

const (
	// KindFile is a file entry.
	KindFile Kind = iota
	// KindDir is a sub-directory entry.
	KindDir
)

// Entry is one name of a directory listing.
type Entry struct {
	Name string
	Kind Kind
	// Mode is the raw stored mode (not its class).
	Mode int
	// ID is the child tree id of a directory or the content id of a file.
	ID int64
	// Hash is the child tree hash of a directory or the file hash of a file.
	Hash domain.Hash
	// Size, IsBinary and Encoding describe a file; they are zero for a
	// directory.
	Size     int64
	IsBinary bool
	Encoding string
}

// IsDir reports whether e is a sub-directory.
func (e *Entry) IsDir() bool { return e.Kind == KindDir }

// ErrCorrupt is wrapped by every error decoding reports for bytes that are
// not a valid listing of a known version.
var ErrCorrupt = errors.New("treelisting: corrupt listing")

// ErrInvalidEntry is wrapped by every error Encode reports for input that
// breaks a listing invariant.
var ErrInvalidEntry = errors.New("treelisting: invalid entry")

// UnsupportedVersionError reports a listing whose version byte this build
// does not know, typically one written by a newer server.
type UnsupportedVersionError struct {
	Version byte
}

func (e *UnsupportedVersionError) Error() string {
	return fmt.Sprintf("treelisting: unsupported listing version %d", e.Version)
}

func corrupt(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrCorrupt}, args...)...)
}

func invalid(i int, name, format string, args ...any) error {
	return fmt.Errorf("%w: entry %d %q: "+format, append([]any{ErrInvalidEntry, i, name}, args...)...)
}

// Encode returns the version 1 encoding of entries, which must already be
// sorted bytewise by name with unique names (see Builder or SortEntries for
// unsorted input). It validates instead of fixing: unsorted or duplicate
// names, an empty name or one holding '/', a negative mode, id or size, an
// unknown kind and a directory carrying file fields are errors wrapping
// ErrInvalidEntry. The same entries always encode to the same bytes.
func Encode(entries []Entry) ([]byte, error) {
	return Append(nil, entries)
}

// Append is Encode appending to dst.
func Append(dst []byte, entries []Entry) ([]byte, error) {
	if err := validate(entries); err != nil {
		return nil, err
	}
	need := 1 + binary.MaxVarintLen64 + restartCount(len(entries))*restartSize
	for i := range entries {
		need += len(entries[i].Name) + 48
	}
	buf := slices.Grow(dst, need)
	buf = append(buf, Version1)
	buf = binary.AppendUvarint(buf, uint64(len(entries)))
	body := len(buf)
	restarts := make([]uint32, 0, restartCount(len(entries)))
	prev := ""
	for i := range entries {
		e := &entries[i]
		shared := 0
		if i%RestartInterval == 0 {
			if i > 0 {
				off := len(buf) - body
				if off > maxRestartBody {
					return nil, fmt.Errorf("%w: listing larger than 4 GiB", ErrInvalidEntry)
				}
				restarts = append(restarts, uint32(off))
			}
		} else {
			shared = commonPrefix(prev, e.Name)
		}
		buf = append(buf, tagOf(e))
		buf = binary.AppendUvarint(buf, uint64(shared))
		buf = binary.AppendUvarint(buf, uint64(len(e.Name)-shared))
		buf = append(buf, e.Name[shared:]...)
		buf = binary.AppendUvarint(buf, uint64(e.Mode))
		buf = binary.AppendUvarint(buf, uint64(e.ID))
		buf = append(buf, e.Hash[:]...)
		if e.Kind == KindFile {
			buf = binary.AppendUvarint(buf, uint64(e.Size))
			if _, known := encodingCode(e.Encoding); !known {
				buf = binary.AppendUvarint(buf, uint64(len(e.Encoding)))
				buf = append(buf, e.Encoding...)
			}
		}
		prev = e.Name
	}
	for _, off := range restarts {
		buf = binary.LittleEndian.AppendUint32(buf, off)
	}
	return buf, nil
}

func validate(entries []Entry) error {
	for i := range entries {
		e := &entries[i]
		switch {
		case e.Name == "":
			return invalid(i, e.Name, "empty name")
		case strings.IndexByte(e.Name, '/') >= 0:
			return invalid(i, e.Name, "name holds '/'")
		case i > 0 && e.Name <= entries[i-1].Name:
			return invalid(i, e.Name, "not after %q (names must be sorted and unique)", entries[i-1].Name)
		case e.Mode < 0:
			return invalid(i, e.Name, "negative mode %d", e.Mode)
		case e.ID < 0:
			return invalid(i, e.Name, "negative id %d", e.ID)
		}
		switch e.Kind {
		case KindDir:
			if e.Size != 0 || e.IsBinary || e.Encoding != "" {
				return invalid(i, e.Name, "directory with file fields")
			}
		case KindFile:
			if e.Size < 0 {
				return invalid(i, e.Name, "negative size %d", e.Size)
			}
		default:
			return invalid(i, e.Name, "unknown kind %d", e.Kind)
		}
	}
	return nil
}

func tagOf(e *Entry) byte {
	if e.Kind == KindDir {
		return tagDir
	}
	var tag byte
	if e.IsBinary {
		tag |= tagBinary
	}
	code, _ := encodingCode(e.Encoding)
	return tag | code<<encodingShift
}

// restartCount is the number of stored restart offsets of a listing with n
// entries: entry 0 is an implicit restart point at offset 0.
func restartCount(n int) int {
	if n == 0 {
		return 0
	}
	return (n - 1) / RestartInterval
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

// SortEntries sorts entries bytewise by name, in place. It does not remove
// duplicates: Encode rejects them.
func SortEntries(entries []Entry) {
	slices.SortFunc(entries, func(a, b Entry) int { return strings.Compare(a.Name, b.Name) })
}

// Builder collects the entries of one directory in any order.
type Builder struct {
	entries []Entry
}

// Add appends one entry.
func (b *Builder) Add(e Entry) { b.entries = append(b.entries, e) }

// Len is the number of entries added.
func (b *Builder) Len() int { return len(b.entries) }

// Encode sorts the entries by name and encodes them; a name added twice is an
// error wrapping ErrInvalidEntry.
func (b *Builder) Encode() ([]byte, error) {
	SortEntries(b.entries)
	return Encode(b.entries)
}

// Split returns the files and the sub-directories of entries, each in the
// order of entries.
func Split(entries []Entry) (files, dirs []Entry) {
	for i := range entries {
		if entries[i].Kind == KindDir {
			dirs = append(dirs, entries[i])
		} else {
			files = append(files, entries[i])
		}
	}
	return files, dirs
}
