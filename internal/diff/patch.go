package diff

import (
	"fmt"
	"strings"
)

// FileDiff pairs one change with the contents needed to render it.
type FileDiff struct {
	Change         Change
	Old            []byte
	New            []byte
	OldUnavailable bool
	NewUnavailable bool
	// Truncated is set when a side was larger than its loader's cap: Old or
	// New then holds only a prefix of that side, enough to tell it exceeds
	// the cap. Its hunks are omitted and never rendered from the prefix.
	Truncated bool
}

// DefaultContext is the default number of context lines around a hunk.
const DefaultContext = 3

const contentUnavailable = "content not available locally (run 'nipa update' to fetch it)"

const contentTooLarge = "content too large to diff"

// EndingsNotePrefix starts the note rendered with Options.NoteEndings.
const EndingsNotePrefix = "Only line endings changed"

// Options controls rendering of diffs.
type Options struct {
	Context int
	// IgnoreAllSpace ignores all whitespace when comparing lines (-w).
	IgnoreAllSpace bool
	// IgnoreSpaceChange treats whitespace runs as equivalent (-b).
	IgnoreSpaceChange bool
	// NoteEndings makes FilePatch render a change of line endings alone as
	// one note instead of a hunk that removes and re-adds every line. Such a
	// patch is for reading: it does not carry the change.
	NoteEndings bool
}

// endingsNote is the line FilePatch renders instead of the hunks of f, empty
// when it renders the hunks. With a whitespace option the endings are already
// ignored.
func (o Options) endingsNote(f FileDiff) string {
	if !o.NoteEndings || o.IgnoreAllSpace || o.IgnoreSpaceChange {
		return ""
	}
	change := EndingsChange(f)
	if change == "" {
		return ""
	}
	return EndingsNotePrefix + " (" + change + ")"
}

func (o Options) equalFunc() EqualFunc {
	if !o.IgnoreAllSpace && !o.IgnoreSpaceChange {
		return nil
	}
	return func(a, b string) bool {
		return normalizeLine(a, o) == normalizeLine(b, o)
	}
}

func normalizeLine(line string, o Options) string {
	s := strings.TrimSuffix(line, "\n")
	switch {
	case o.IgnoreAllSpace:
		return strings.Join(strings.Fields(s), "")
	case o.IgnoreSpaceChange:
		return strings.Join(strings.Fields(s), " ")
	}
	return s
}

// HeaderLine returns the "diff --nipa" line for a change.
func HeaderLine(c Change) string {
	oldPath, newPath := c.Path, c.Path
	if c.Status == Renamed {
		oldPath, newPath = c.Old.Path, c.Path
	}
	return fmt.Sprintf("diff --nipa a/%s b/%s", oldPath, newPath)
}

// FilePatch renders one change as unified patch lines.
func FilePatch(f FileDiff, opts Options) []string {
	return filePatch(f, opts.endingsNote(f), func() []Hunk { return Hunks(f.Old, f.New, opts) })
}

// FilePatchHunks renders one change as unified patch lines from hunks the
// caller already computed for it (FileHunks or FileHunksBudget with the same
// options), so a caller that needs both does not diff the file twice.
func FilePatchHunks(f FileDiff, hunks []Hunk) []string {
	return filePatch(f, "", func() []Hunk { return hunks })
}

// filePatch renders f with its hunks, or with note in their place when there
// is one.
func filePatch(f FileDiff, note string, hunks func() []Hunk) []string {
	c := f.Change
	lines := []string{HeaderLine(c)}
	oldPath, newPath := "a/"+c.Path, "b/"+c.Path

	switch c.Status {
	case Added:
		oldPath = "/dev/null"
		lines = append(lines, "new file mode "+ModeString(c.New.Mode))
	case Deleted:
		newPath = "/dev/null"
		lines = append(lines, "deleted file mode "+ModeString(c.Old.Mode))
	case Renamed:
		oldPath, newPath = "a/"+c.Old.Path, "b/"+c.Path
		if c.Old.Mode != c.New.Mode {
			lines = append(lines,
				"old mode "+ModeString(c.Old.Mode),
				"new mode "+ModeString(c.New.Mode),
			)
		}
		if c.Similarity > 0 {
			lines = append(lines, fmt.Sprintf("similarity index %d%%", c.Similarity))
		}
		lines = append(lines, "rename from "+c.Old.Path, "rename to "+c.Path)
		if c.Old.Hash == c.New.Hash {
			return lines
		}
	case Modified:
		if c.Old.Mode != c.New.Mode {
			lines = append(lines,
				"old mode "+ModeString(c.Old.Mode),
				"new mode "+ModeString(c.New.Mode),
			)
			if c.Old.Hash == c.New.Hash {
				return lines
			}
		}
	}

	if c.Old.IsBinary || c.New.IsBinary {
		return append(lines, fmt.Sprintf("Binary files %s and %s differ", oldPath, newPath))
	}
	if f.OldUnavailable || f.NewUnavailable {
		return append(lines, contentUnavailable)
	}
	if f.Truncated {
		return append(lines, contentTooLarge)
	}
	if note != "" {
		return append(lines, note)
	}

	hunkLines := renderHunks(hunks())
	switch {
	case len(hunkLines) > 0:
		lines = append(lines, "--- "+oldPath, "+++ "+newPath)
		lines = append(lines, hunkLines...)
	case c.Status == Added || c.Status == Deleted || c.Status == Renamed:
		// empty added/deleted files and renames without content changes
		// have no ---/+++ section
	default:
		// every difference is ignored by the whitespace options
		return nil
	}
	return lines
}

// Patch renders a batch of file changes as one patch.
func Patch(files []FileDiff, opts Options) []string {
	var out []string
	for _, f := range files {
		out = append(out, FilePatch(f, opts)...)
	}
	return out
}

// FilterIgnored drops Modified changes whose differences are entirely ignored
// by the whitespace options, so all output formats agree with the patch
// renderer. Renamed changes are always kept.
func FilterIgnored(files []FileDiff, opts Options) []FileDiff {
	if opts.equalFunc() == nil {
		return files
	}
	out := make([]FileDiff, 0, len(files))
	for _, f := range files {
		c := f.Change
		if c.Status != Modified || c.Old.Hash == c.New.Hash || c.Old.Mode != c.New.Mode {
			out = append(out, f)
			continue
		}
		if f.OldUnavailable || f.NewUnavailable || f.Truncated || c.Old.IsBinary || c.New.IsBinary {
			out = append(out, f)
			continue
		}
		if sameLines(splitLines(f.Old), splitLines(f.New), opts.equalFunc()) {
			continue
		}
		out = append(out, f)
	}
	return out
}

// sameLines reports whether a diff of a and b under eq has no edits, which
// holds exactly when they pair up line by line; no diff is needed.
func sameLines(a, b []string, eq EqualFunc) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !eq(a[i], b[i]) {
			return false
		}
	}
	return true
}

func renderHunks(hunks []Hunk) []string {
	var out []string
	for _, hunk := range hunks {
		out = append(out, hunk.Render()...)
	}
	return out
}

// hunkRanges groups changed ops into hunk index ranges, each padded with
// context lines. Change groups separated by more than twice the context start
// a new hunk.
func hunkRanges(ops []Op, context int) [][2]int {
	var changes []int
	for i, op := range ops {
		if op.Kind != ' ' {
			changes = append(changes, i)
		}
	}
	if len(changes) == 0 {
		return nil
	}
	fuse := 2 * context
	var ranges [][2]int
	start := max(0, changes[0]-context)
	for i := 1; i < len(changes); i++ {
		if changes[i]-changes[i-1]-1 > fuse {
			ranges = append(ranges, [2]int{start, min(len(ops), changes[i-1]+context+1)})
			start = max(0, changes[i]-context)
		}
	}
	return append(ranges, [2]int{start, min(len(ops), changes[len(changes)-1]+context+1)})
}

// hunkStartCount renders a git-style hunk range. For an empty side the start
// is the line the change follows (e.g. -0,0 for an insertion at the top).
func hunkStartCount(prefix []int, start, end int) (int, int) {
	count := prefix[end] - prefix[start]
	if count == 0 {
		return prefix[start], 0
	}
	return prefix[start] + 1, count
}

func splitLines(data []byte) []string {
	if len(data) == 0 {
		return nil
	}
	lines := strings.SplitAfter(string(data), "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// ModeString renders a Nipa file mode as a git-style octal mode.
func ModeString(mode int) string {
	switch mode {
	case 1:
		return "100444"
	case 3:
		return "100755"
	default:
		return "100644"
	}
}
