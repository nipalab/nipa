package merge

import (
	"bytes"
	"strings"
	"testing"
)

// FuzzMergeTextUnchangedSide checks the merge identities: when one side keeps
// the base, or both sides made the same change, the result is that change and
// is never a conflict.
func FuzzMergeTextUnchangedSide(f *testing.F) {
	f.Add("", "")
	f.Add("a\nb\nc\n", "a\nx\nc\n")
	f.Add("a\nb\nc\n", "")
	f.Add("a\nb", "a\nb\nc")
	f.Add("one\n", "one\ntwo\nthree\n")
	f.Add("a\nb\n", "a\r\nx\r\n")
	f.Add("a\r\nb\n", "a\nb\r\nc\n")
	f.Add("a\r\r\n", "a\r\n\r")

	f.Fuzz(func(t *testing.T, base, changed string) {
		b, c := []byte(base), []byte(changed)

		check := func(name string, merged []byte, conflicted bool) {
			t.Helper()
			if conflicted {
				t.Fatalf("%s reported a conflict", name)
			}
			if !bytes.Equal(merged, c) {
				t.Fatalf("%s = %q, want %q", name, merged, c)
			}
		}
		merged, conflicted := MergeText(b, b, c)
		check("theirs-only change", merged, conflicted)
		merged, conflicted = MergeText(b, c, b)
		check("ours-only change", merged, conflicted)
		merged, conflicted = MergeText(b, c, c)
		check("identical change", merged, conflicted)
	})
}

// FuzzMergeTextWithoutCRLF checks that texts without a CRLF merge to the bytes
// they always did.
func FuzzMergeTextWithoutCRLF(f *testing.F) {
	f.Add("a\nb\nc\n", "a\nx\nc\n", "a\ny\nc\n")
	f.Add("a\nb", "a\nB", "a\nb\nc")
	f.Add("", "a\r", "\rb\n")

	f.Fuzz(func(t *testing.T, base, ours, theirs string) {
		if strings.Contains(base+"|"+ours+"|"+theirs, "\r\n") {
			return
		}
		want, wantConflict := refMergeText(base, ours, theirs)
		merged, conflicted := MergeText([]byte(base), []byte(ours), []byte(theirs))
		if string(merged) != want || conflicted != wantConflict {
			t.Fatalf("MergeText = %q, %v, want %q, %v", merged, conflicted, want, wantConflict)
		}
	})
}
