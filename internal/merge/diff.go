package merge

import (
	"bytes"
	"sort"
	"strings"

	"github.com/nipalab/nipa/internal/diff"
)

const (
	markerStart = "<<<<<<< ours"
	markerMid   = "======="
	markerEnd   = ">>>>>>> theirs"
)

// MergeText performs a diff3-style three-way merge of two modified versions of
// a base text. Regions both sides changed differently are reported as conflicts
// with markers. Overlapping changes are rendered as one conflict over the whole
// overlap; disjoint changes in different parts of the file splice cleanly. A
// change made identically on both sides is not a conflict.
//
// Lines are compared without their ending, so LF against CRLF is never a
// conflict. The ending is its own three-way choice: a side that changed it
// wins over one that did not, and ours wins when both did. When that gives the
// file one style (mergedEnding), every line has it, markers and the lines the
// other side wrote included. A mixed file is never normalized: the choice is
// then made per line for the lines both sides kept, and a line a side wrote
// keeps the ending it was written with.
func MergeText(base, ours, theirs []byte) (merged []byte, conflicted bool) {
	crlf := []byte("\r\n")
	b, o, t := splitText(base), splitText(ours), splitText(theirs)
	eol := ""
	// Without a CRLF on any side every ending is an LF and there is nothing
	// to resolve; the texts are not looked at again.
	if bytes.Contains(base, crlf) || bytes.Contains(ours, crlf) || bytes.Contains(theirs, crlf) {
		b.stripEndings()
		o.stripEndings()
		t.stripEndings()
		eol = mergedEnding(diff.DetectEndings(base), diff.DetectEndings(ours), diff.DetectEndings(theirs))
	}
	out, conflicted := mergeLines(b, o, t, eol)
	return []byte(strings.Join(out, "")), conflicted
}

// mergedEnding is the ending of the merged file when it has one style, chosen
// like any three-way change: theirs' style when ours kept the base's, ours'
// otherwise. A side without any line ending has no say. It is empty when the
// merged file is mixed, whose lines all keep their own endings.
func mergedEnding(base, ours, theirs diff.EndingStyle) string {
	style := ours
	if theirs != diff.EndingsNone && (ours == base || ours == diff.EndingsNone) {
		style = theirs
	}
	switch style {
	case diff.EndingsCRLF:
		return "\r\n"
	case diff.EndingsLF:
		return "\n"
	default:
		return ""
	}
}

// text is one side of a merge. keys are what lines are compared by: the lines
// with every CRLF written as LF, or the lines themselves when no side has a
// CRLF.
type text struct {
	lines, keys []string
}

func splitText(data []byte) *text {
	lines := splitWithNewlines(string(data))
	return &text{lines: lines, keys: lines}
}

func (t *text) stripEndings() {
	t.keys = make([]string, len(t.lines))
	for i, line := range t.lines {
		if content, ok := strings.CutSuffix(line, "\r\n"); ok {
			line = content + "\n"
		}
		t.keys[i] = line
	}
}

func splitWithNewlines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.SplitAfter(s, "\n")
}

// withEnding returns lines with every line ending set to eol; an empty eol
// keeps them as they are.
func withEnding(lines []string, eol string) []string {
	if eol == "" {
		return lines
	}
	out := make([]string, len(lines))
	for i, line := range lines {
		out[i] = setEnding(line, eol)
	}
	return out
}

// setEnding is line with its ending set to eol. An empty eol keeps it, and a
// last line without an ending stays without one.
func setEnding(line, eol string) string {
	if eol == "" || !strings.HasSuffix(line, "\n") || strings.HasSuffix(line, "\r\n") == (eol == "\r\n") {
		return line
	}
	return strings.TrimSuffix(line[:len(line)-1], "\r") + eol
}

// keptLine is the merged form of a line both sides kept. Only its ending can
// differ, so the lengths tell the versions apart.
func keptLine(base, ours, theirs string) string {
	if len(ours) == len(base) {
		return theirs
	}
	return ours
}

// srange is a changed region: base lines [aStart,aEnd) are replaced by side
// lines [bStart,bEnd).
type srange struct {
	aStart, aEnd, bStart, bEnd int
	side                       byte // 'A' = ours, 'B' = theirs
}

// mergeLines merges the lines. eol is the ending of the merged file
// (mergedEnding), given to every line when it is not empty.
func mergeLines(base, ours, theirs *text, eol string) ([]string, bool) {
	if len(base.lines) == 0 {
		switch {
		case len(ours.lines) == 0:
			return theirs.lines, false
		case len(theirs.lines) == 0, equalLines(ours.keys, theirs.keys):
			return ours.lines, false
		default:
			return conflictLines(ours.lines, theirs.lines, eol), true
		}
	}

	cA := changeRanges(base.keys, ours.keys, 'A')
	cB := changeRanges(base.keys, theirs.keys, 'B')
	all := make([]srange, 0, len(cA)+len(cB))
	all = append(all, cA...)
	all = append(all, cB...)
	sort.Slice(all, func(i, j int) bool {
		if all[i].aStart != all[j].aStart {
			return all[i].aStart < all[j].aStart
		}
		// Tie-break so a pure insertion at a position sorts before a
		// replacement at the same position (smaller end = earlier).
		if all[i].aEnd != all[j].aEnd {
			return all[i].aEnd < all[j].aEnd
		}
		return all[i].side < all[j].side
	})

	var out []string
	conflicted := false
	// The next line of each side; base line pos corresponds to ours line oPos
	// and theirs line tPos.
	pos, oPos, tPos := 0, 0, 0
	keepUntil := func(end int) {
		for ; pos < end; pos++ {
			out = append(out, setEnding(keptLine(base.lines[pos], ours.lines[oPos], theirs.lines[tPos]), eol))
			oPos++
			tPos++
		}
	}
	i := 0
	for i < len(all) {
		cStart := all[i].aStart
		keepUntil(cStart)
		cEnd := all[i].aEnd
		j := i + 1
		for j < len(all) && rangesIntersect(cStart, cEnd, all[j]) {
			cEnd = max(cEnd, all[j].aEnd)
			j++
		}

		// A side's view of the cluster is its own lines there: as many as the
		// base span has, plus what its changes in the cluster add or remove.
		hasA, hasB := false, false
		oEnd, tEnd := oPos+cEnd-cStart, tPos+cEnd-cStart
		for _, r := range all[i:j] {
			grown := (r.bEnd - r.bStart) - (r.aEnd - r.aStart)
			if r.side == 'A' {
				hasA = true
				oEnd += grown
			} else {
				hasB = true
				tEnd += grown
			}
		}
		o, t := ours.lines[oPos:oEnd], theirs.lines[tPos:tEnd]

		switch {
		case hasA && hasB && !equalLines(ours.keys[oPos:oEnd], theirs.keys[tPos:tEnd]):
			out = append(out, conflictLines(o, t, eol)...)
			conflicted = true
		case hasA:
			out = append(out, withEnding(o, eol)...)
		default:
			out = append(out, withEnding(t, eol)...)
		}

		pos, oPos, tPos = cEnd, oEnd, tEnd
		i = j
	}
	keepUntil(len(base.lines))
	return out, conflicted
}

// rangesIntersect reports whether a change range overlaps the base span
// [cStart,cEnd) of a cluster. Two changes conflict when their base regions
// overlap each other. Pure insertions (zero-width base ranges) interact only
// with other insertions at the exact same position or with a replacement that
// strictly contains the insertion point; insertions sitting on a cluster
// boundary are clean and stay separate.
func rangesIntersect(cStart, cEnd int, r srange) bool {
	if cStart == cEnd && r.aStart == r.aEnd {
		return cStart == r.aStart
	}
	if cStart == cEnd {
		return r.aStart < cStart && cStart < r.aEnd
	}
	if r.aStart == r.aEnd {
		return cStart < r.aStart && r.aStart < cEnd
	}
	return r.aStart < cEnd && cStart < r.aEnd
}

// conflictLines renders one conflict: both sides between marker lines. With an
// eol the whole block takes it, so a conflict does not leave a file of one
// style mixed; without one the sides keep their endings and the markers end
// in LF.
func conflictLines(ours, theirs []string, eol string) []string {
	markerEOL := eol
	if markerEOL == "" {
		markerEOL = "\n"
	}
	ours = ensureTrailingNL(withEnding(ours, eol), markerEOL)
	theirs = ensureTrailingNL(withEnding(theirs, eol), markerEOL)
	out := make([]string, 0, len(ours)+len(theirs)+3)
	out = append(out, markerStart+markerEOL)
	out = append(out, ours...)
	out = append(out, markerMid+markerEOL)
	out = append(out, theirs...)
	out = append(out, markerEnd+markerEOL)
	return out
}

// ensureTrailingNL guarantees the slice ends with a newline so the following
// conflict marker starts on its own line even if the changed lines lost the
// file's final newline.
func ensureTrailingNL(lines []string, eol string) []string {
	if len(lines) == 0 {
		return []string{""}
	}
	last := len(lines) - 1
	if strings.HasSuffix(lines[last], "\n") {
		return lines
	}
	cp := append([]string(nil), lines...)
	cp[last] += eol
	return cp
}

// changeRanges converts an edit script into the base ranges changed relative to
// the side, in base order. Pure insertions produce zero-width ranges
// (aStart == aEnd) at the insertion point.
func changeRanges(base, side []string, which byte) []srange {
	ops := diff.Lines(base, side)
	var out []srange
	aPos, bPos := 0, 0
	i := 0
	for i < len(ops) {
		if ops[i].Kind == ' ' {
			aPos = ops[i].A + 1
			bPos = ops[i].B + 1
			i++
			continue
		}
		aStart, bStart := aPos, bPos
		for i < len(ops) && ops[i].Kind != ' ' {
			if ops[i].Kind == '-' {
				aPos++
			} else {
				bPos++
			}
			i++
		}
		out = append(out, srange{
			aStart: aStart, aEnd: aPos,
			bStart: bStart, bEnd: bPos,
			side: which,
		})
	}
	return out
}

func equalLines(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
