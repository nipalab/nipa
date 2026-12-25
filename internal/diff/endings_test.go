package diff

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	serverDomain "github.com/nipalab/nipa/internal/domain"
)

func TestDetectEndings(t *testing.T) {
	tests := []struct {
		text string
		want EndingStyle
		name string
	}{
		{"", EndingsNone, "none"},
		{"abc", EndingsNone, "none"},
		{"a\rb", EndingsNone, "none"},
		{"a\r", EndingsNone, "none"},
		{"a\n", EndingsLF, "LF"},
		{"\n", EndingsLF, "LF"},
		{"a\rb\nc", EndingsLF, "LF"},
		{"a\r\n", EndingsCRLF, "CRLF"},
		{"\r\n\r\nb", EndingsCRLF, "CRLF"},
		{"a\r\r\n", EndingsCRLF, "CRLF"},
		{"a\r\nb\n", EndingsMixed, "mixed LF/CRLF"},
		{"\na\r\n", EndingsMixed, "mixed LF/CRLF"},
	}
	for _, tt := range tests {
		require.Equal(t, tt.want, DetectEndings([]byte(tt.text)), "%q", tt.text)
		require.Equal(t, tt.name, tt.want.String())
		// However the text is cut into writes, the style is the same.
		for cut := range len(tt.text) + 1 {
			var s EndingScanner
			for _, part := range []string{tt.text[:cut], "", tt.text[cut:]} {
				n, err := s.Write([]byte(part))
				require.NoError(t, err)
				require.Equal(t, len(part), n)
			}
			require.Equal(t, tt.want, s.Style(), "%q cut at %d", tt.text, cut)
		}
	}
}

func TestOnlyEndingsChanged(t *testing.T) {
	tests := []struct {
		old, new string
		want     bool
	}{
		{"a\nb\n", "a\r\nb\r\n", true},
		{"a\r\nb", "a\nb", true},
		{"a\r\nb\n", "a\nb\r\n", true},
		{"a\nb\n", "a\nb\n", false},
		{"a\nb\n", "a\r\nB\r\n", false},
		{"a\nb\n", "a\r\nb", false},
		{"a\n", "a\r\nb\r\n", false},
		{"a\nb\n", "a\r\n", false},
		{"", "a\n", false},
		{"a\n", "a\r\r\n", false},
		{"a\rb\n", "ab\r\n", false},
		{"a", "a\r", false},
	}
	for _, tt := range tests {
		require.Equal(t, tt.want, OnlyEndingsChanged([]byte(tt.old), []byte(tt.new)), "%q -> %q", tt.old, tt.new)
		require.Equal(t, tt.want, OnlyEndingsChanged([]byte(tt.new), []byte(tt.old)), "%q -> %q", tt.new, tt.old)
	}
}

func endingsDiff(status Status, old, new string) FileDiff {
	f := FileDiff{Change: Change{Path: "a.txt", Status: status}, Old: []byte(old), New: []byte(new)}
	f.Change.Old = Entry{Path: "a.txt", Mode: 2, Hash: serverDomain.Hash{1}}
	f.Change.New = Entry{Path: "a.txt", Mode: 2, Hash: serverDomain.Hash{2}}
	return f
}

func TestFilePatch_NoteEndings(t *testing.T) {
	note := Options{Context: 3, NoteEndings: true}
	header := "diff --nipa a/a.txt b/a.txt"
	for _, tt := range []struct{ old, new, want string }{
		{"a\nb\n", "a\r\nb\r\n", "Only line endings changed (LF -> CRLF)"},
		{"a\r\nb\r\n", "a\nb\n", "Only line endings changed (CRLF -> LF)"},
		{"a\r\nb\n", "a\nb\n", "Only line endings changed (mixed LF/CRLF -> LF)"},
		{"a\nb\n", "a\r\nb\n", "Only line endings changed (LF -> mixed LF/CRLF)"},
		{"a\r\nb\n", "a\nb\r\n", "Only line endings changed (still mixed LF/CRLF)"},
	} {
		f := endingsDiff(Modified, tt.old, tt.new)
		require.Equal(t, []string{header, tt.want}, FilePatch(f, note))
		require.Contains(t, strings.Join(FilePatch(f, Options{Context: 3}), "\n"), "@@", "without the option the hunks stay")
	}

	renamed := endingsDiff(Renamed, "a\n", "a\r\n")
	renamed.Change.Old.Path = "old.txt"
	require.Equal(t, []string{"diff --nipa a/old.txt b/a.txt", "rename from old.txt", "rename to a.txt", "Only line endings changed (LF -> CRLF)"}, FilePatch(renamed, note))

	chmod := endingsDiff(Modified, "a\n", "a\r\n")
	chmod.Change.New.Mode = 3
	require.Equal(t, []string{header, "old mode 100644", "new mode 100755", "Only line endings changed (LF -> CRLF)"}, FilePatch(chmod, note))

	// Anything else renders as it did.
	edited := endingsDiff(Modified, "a\nb\n", "a\r\nB\r\n")
	require.Equal(t, FilePatch(edited, Options{Context: 3}), FilePatch(edited, note))
	flip := endingsDiff(Modified, "a\n", "a\r\n")
	require.Nil(t, FilePatch(flip, Options{NoteEndings: true, IgnoreSpaceChange: true}))
	require.Nil(t, FilePatch(flip, Options{NoteEndings: true, IgnoreAllSpace: true}))
}

func TestEndingsChange_OnlyForLoadedText(t *testing.T) {
	require.Equal(t, "LF -> CRLF", EndingsChange(endingsDiff(Modified, "a\n", "a\r\n")))
	for name, change := range map[string]func(*FileDiff){
		"added":           func(f *FileDiff) { f.Change.Status = Added },
		"deleted":         func(f *FileDiff) { f.Change.Status = Deleted },
		"old binary":      func(f *FileDiff) { f.Change.Old.IsBinary = true },
		"new binary":      func(f *FileDiff) { f.Change.New.IsBinary = true },
		"old unavailable": func(f *FileDiff) { f.OldUnavailable = true },
		"new unavailable": func(f *FileDiff) { f.NewUnavailable = true },
		"truncated":       func(f *FileDiff) { f.Truncated = true },
	} {
		f := endingsDiff(Modified, "a\n", "a\r\n")
		change(&f)
		require.Empty(t, EndingsChange(f), name)
	}
}
