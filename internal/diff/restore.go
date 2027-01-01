package diff

import (
	"errors"
	"strings"
)

// ErrLinesMismatch reports a line selection that does not name changed lines
// of the diff it is applied to, usually because the file changed meanwhile.
var ErrLinesMismatch = errors.New("the selected lines are not part of the changes")

// ErrTooLarge reports a file over the diff budget.
var ErrTooLarge = errors.New("the file is too large to compare by line")

// RestoreLines undoes part of the change from old to new and returns the
// resulting content. oldLines are removed lines to bring back and newLines
// added lines to drop, numbered from 1 as in the hunks HunksBudget returns for
// the same budget and no whitespace options. Every other line keeps its
// bytes, line ending included.
//
// Inside one block of changed lines the first removed line stands against the
// first added one and so on, so restoring one line of an edited block puts it
// back in its place.
func RestoreLines(old, new []byte, oldLines, newLines []int, b Budget) ([]byte, error) {
	if (b.MaxBytes > 0 && (len(old) > b.MaxBytes || len(new) > b.MaxBytes)) ||
		(b.MaxLines > 0 && (countLines(old) > b.MaxLines || countLines(new) > b.MaxLines)) {
		return nil, ErrTooLarge
	}
	a, c := splitLines(old), splitLines(new)
	maxCost := Unlimited
	if b.MaxCost > 0 && !pureInsertOrDelete(a, c, nil) {
		maxCost = b.MaxCost
	}
	ops, ok := LinesBudget(a, c, nil, maxCost)
	if !ok {
		return nil, ErrTooLarge
	}

	back, drop := lineSet(oldLines), lineSet(newLines)
	if len(back)+len(drop) == 0 {
		return nil, ErrLinesMismatch
	}
	found := 0
	out := make([]string, 0, len(c)+len(back))
	var removed, added []Op
	flush := func() {
		for i := 0; i < max(len(removed), len(added)); i++ {
			if i < len(removed) && back[removed[i].A+1] {
				found++
				out = append(out, removed[i].Line)
			}
			if i < len(added) {
				if drop[added[i].B+1] {
					found++
				} else {
					out = append(out, added[i].Line)
				}
			}
		}
		removed, added = removed[:0], added[:0]
	}
	for _, op := range ops {
		switch op.Kind {
		case '-':
			removed = append(removed, op)
		case '+':
			added = append(added, op)
		default:
			flush()
			out = append(out, op.Line)
		}
	}
	flush()
	if found != len(back)+len(drop) {
		return nil, ErrLinesMismatch
	}
	return joinLines(out, new), nil
}

// joinLines joins lines, ending any unterminated one that is no longer the
// last (the last line of a file without a trailing newline) the way like does.
func joinLines(lines []string, like []byte) []byte {
	var b strings.Builder
	for i, line := range lines {
		b.WriteString(line)
		if i < len(lines)-1 && !strings.HasSuffix(line, "\n") {
			if DetectEndings(like) == EndingsCRLF {
				b.WriteByte('\r')
			}
			b.WriteByte('\n')
		}
	}
	return []byte(b.String())
}

func lineSet(lines []int) map[int]bool {
	set := make(map[int]bool, len(lines))
	for _, n := range lines {
		set[n] = true
	}
	return set
}
