package treelisting

import (
	"errors"
	"strings"
	"testing"

	"github.com/nipalab/nipa/internal/domain"
)

// FuzzDecode feeds arbitrary bytes to every reader. None may panic; whatever
// Decode accepts must re-encode to the same bytes (the format is canonical),
// the iterator must agree with it and Find must locate every entry.
func FuzzDecode(f *testing.F) {
	seeds := [][]byte{
		{}, {Version1}, {Version1, 0}, {2, 0}, {Version1, 0x80, 0x00},
		mustEncode(f, nil),
		mustEncode(f, goldenEntries()),
		mustEncode(f, testEntries(3)),
		mustEncode(f, testEntries(17)),
		mustEncode(f, testEntries(40)),
		mustEncode(f, []Entry{{Name: "\xff", Encoding: ""}, {Name: "\xff\xff", Kind: KindDir}}),
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		entries, err := Decode(b)
		l, openErr := Open(b)
		if err != nil {
			var version *UnsupportedVersionError
			if !errors.Is(err, ErrCorrupt) && !errors.As(err, &version) {
				t.Fatalf("untyped error %v", err)
			}
			if openErr == nil {
				it := l.Iter()
				for it.Next() {
				}
				if it.Err() == nil {
					t.Fatalf("iterator accepted what Decode rejected: %v", err)
				}
				_, _, _ = l.Find("a")
				_, _, _ = l.Find("f000010.txt")
			}
			return
		}
		again, err := Encode(entries)
		if err != nil {
			t.Fatalf("decoded listing does not encode: %v", err)
		}
		if string(again) != string(b) {
			t.Fatalf("not canonical:\n in %x\nout %x", b, again)
		}
		it := l.Iter()
		i := 0
		for it.Next() {
			if *it.Entry() != entries[i] {
				t.Fatalf("iterator entry %d differs", i)
			}
			i++
		}
		if it.Err() != nil || i != len(entries) {
			t.Fatalf("iterator: %v after %d of %d", it.Err(), i, len(entries))
		}
		for _, e := range entries {
			got, ok, err := l.Find(e.Name)
			if err != nil || !ok || got != e {
				t.Fatalf("Find(%q) = %v %v %v", e.Name, got, ok, err)
			}
		}
	})
}

// FuzzRoundTrip builds listings from fuzzed fields: Encode either rejects
// them with ErrInvalidEntry or they decode back unchanged.
func FuzzRoundTrip(f *testing.F) {
	f.Add("a|b|c", int64(0o644), int64(7), int64(100), byte(0), "raw", []byte{1, 2, 3})
	f.Add("README.md|assets|logo.png", int64(0o755), int64(1<<62), int64(0), byte(0xff), "lz4", []byte{0xff})
	f.Add("x|x", int64(-1), int64(-1), int64(-1), byte(2), "", []byte{})
	f.Add("\xff|日本|a/b|", int64(755), int64(0), int64(1<<40), byte(5), "zstd", []byte("hash"))
	f.Fuzz(func(t *testing.T, names string, mode, id, size int64, flags byte, enc string, seed []byte) {
		var b Builder
		for i, name := range strings.Split(names, "|") {
			var h domain.Hash
			copy(h[:], seed)
			h[31] = byte(i)
			e := Entry{Name: name, Mode: int(mode) + i, ID: id + int64(i), Hash: h}
			if (flags>>(i%8))&1 == 1 {
				e.Kind = KindDir
			} else {
				e.Size, e.IsBinary, e.Encoding = size, flags&0x80 != 0, enc
				if i%3 == 1 {
					e.Encoding = EncodingZstd
				}
			}
			b.Add(e)
		}
		enc1, err := b.Encode()
		if err != nil {
			if !errors.Is(err, ErrInvalidEntry) {
				t.Fatalf("untyped error %v", err)
			}
			return
		}
		got, err := Decode(enc1)
		if err != nil {
			t.Fatalf("decode of encoded listing: %v", err)
		}
		if len(got) != len(b.entries) {
			t.Fatalf("decoded %d entries of %d", len(got), len(b.entries))
		}
		for i := range got {
			if got[i] != b.entries[i] {
				t.Fatalf("entry %d: %+v != %+v", i, got[i], b.entries[i])
			}
		}
		l, err := Open(enc1)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range got {
			found, ok, err := l.Find(e.Name)
			if err != nil || !ok || found != e {
				t.Fatalf("Find(%q) = %v %v", e.Name, ok, err)
			}
		}
	})
}
