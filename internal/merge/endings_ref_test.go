package merge

import (
	"math/rand/v2"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// refMergeText is MergeText as it was before line endings were merged on their
// own: lines are compared with their ending. MergeText must give the same
// bytes for texts without a CRLF.
func refMergeText(base, ours, theirs string) (string, bool) {
	out, conflicted := refMergeLines(splitWithNewlines(base), splitWithNewlines(ours), splitWithNewlines(theirs))
	return strings.Join(out, ""), conflicted
}

func refMergeLines(base, ours, theirs []string) ([]string, bool) {
	if len(base) == 0 {
		switch {
		case len(ours) == 0:
			return append([]string(nil), theirs...), false
		case len(theirs) == 0:
			return append([]string(nil), ours...), false
		case equalLines(ours, theirs):
			return append([]string(nil), ours...), false
		default:
			return refConflictMarkers(append([]string(nil), ours...), append([]string(nil), theirs...)), true
		}
	}

	cA := changeRanges(base, ours, 'A')
	cB := changeRanges(base, theirs, 'B')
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
	pos := 0
	i := 0
	for i < len(all) {
		cStart := all[i].aStart
		for pos < cStart {
			out = append(out, base[pos])
			pos++
		}
		cEnd := all[i].aEnd
		j := i + 1
		for j < len(all) && rangesIntersect(cStart, cEnd, all[j]) {
			if all[j].aStart < cStart {
				cStart = all[j].aStart
			}
			if all[j].aEnd > cEnd {
				cEnd = all[j].aEnd
			}
			j++
		}
		cluster := all[i:j]

		hasA, hasB := false, false
		for k := range cluster {
			switch cluster[k].side {
			case 'A':
				hasA = true
			default:
				hasB = true
			}
		}

		switch {
		case hasA && hasB:
			o := refSideView(cluster, 'A', base, ours, cStart, cEnd)
			t := refSideView(cluster, 'B', base, theirs, cStart, cEnd)
			if equalLines(o, t) {
				out = append(out, o...)
			} else {
				out = append(out, refConflictMarkers(o, t)...)
				conflicted = true
			}
		case hasA:
			out = append(out, refSideView(cluster, 'A', base, ours, cStart, cEnd)...)
		default:
			out = append(out, refSideView(cluster, 'B', base, theirs, cStart, cEnd)...)
		}

		pos = cEnd
		i = j
	}
	for pos < len(base) {
		out = append(out, base[pos])
		pos++
	}
	return out, conflicted
}

// refSideView builds one side's view of the cluster span [cStart,cEnd): kept base
// lines where the side did not change them, replaced by the side's lines where
// it did. Pure insertions (zero-width base ranges) contribute their lines
// directly.
func refSideView(cluster []srange, side byte, base, sideLines []string, cStart, cEnd int) []string {
	var out []string
	pos := cStart
	for k := range cluster {
		r := &cluster[k]
		if r.side != side {
			continue
		}
		for pos < r.aStart {
			out = append(out, base[pos])
			pos++
		}
		out = append(out, sideLines[r.bStart:r.bEnd]...)
		pos = r.aEnd
		if pos > cEnd {
			pos = cEnd
		}
	}
	for pos < cEnd {
		out = append(out, base[pos])
		pos++
	}
	return out
}

func refConflictMarkers(ours, theirs []string) []string {
	ours = refEnsureTrailingNL(ours)
	theirs = refEnsureTrailingNL(theirs)
	out := make([]string, 0, len(ours)+len(theirs)+3)
	out = append(out, "<<<<<<< ours\n")
	out = append(out, ours...)
	out = append(out, "=======\n")
	out = append(out, theirs...)
	out = append(out, ">>>>>>> theirs\n")
	return out
}

// refEnsureTrailingNL guarantees the slice ends with a newline so the following
// conflict marker starts on its own line even if the changed lines lost the
// file's final newline.
func refEnsureTrailingNL(lines []string) []string {
	if len(lines) == 0 {
		return []string{""}
	}
	last := len(lines) - 1
	if strings.HasSuffix(lines[last], "\n") {
		return lines
	}
	cp := append([]string(nil), lines...)
	cp[last] += "\n"
	return cp
}

// randomLines is a text of up to maxLines lines over a small alphabet, so that
// sides share lines, with "\r" inside lines and without a final newline at
// times.
func randomLines(r *rand.Rand, maxLines int) []string {
	lines := make([]string, r.IntN(maxLines+1))
	for i := range lines {
		lines[i] = []string{"", "a", "b", "c", "d", "\rx", "e\rf"}[r.IntN(7)] + "\n"
	}
	if n := len(lines); n > 0 && r.IntN(4) == 0 {
		lines[n-1] = strings.TrimSuffix(lines[n-1], "\n") + "z"
	}
	return lines
}

// randomEdit changes a few lines of base.
func randomEdit(r *rand.Rand, base []string) []string {
	out := append([]string(nil), base...)
	for range r.IntN(4) {
		at := r.IntN(len(out) + 1)
		switch {
		case r.IntN(3) == 0 || at == len(out):
			out = append(out[:at], append([]string{[]string{"new\n", "a\n", "n2\n"}[r.IntN(3)]}, out[at:]...)...)
		case r.IntN(2) == 0:
			out = append(out[:at], out[at+1:]...)
		default:
			out[at] = []string{"edit\n", "b\n", "last"}[r.IntN(3)]
		}
	}
	return out
}

func TestMergeText_WithoutCRLFMatchesReference(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	conflicts := 0
	for range 50_000 {
		baseLines := randomLines(r, 10)
		base := strings.Join(baseLines, "")
		ours := strings.Join(randomEdit(r, baseLines), "")
		theirs := strings.Join(randomEdit(r, baseLines), "")
		if r.IntN(10) == 0 {
			theirs = strings.Join(randomLines(r, 10), "")
		}
		want, wantConflict := refMergeText(base, ours, theirs)
		got, conflicted := MergeText([]byte(base), []byte(ours), []byte(theirs))
		require.Equal(t, want, string(got), "base %q ours %q theirs %q", base, ours, theirs)
		require.Equal(t, wantConflict, conflicted)
		if conflicted {
			conflicts++
		}
	}
	require.Greater(t, conflicts, 1000, "the inputs must cover conflicts")
}

// toCRLF is text with every ending written as CRLF.
func toCRLF(text string) string {
	return strings.ReplaceAll(text, "\n", "\r\n")
}

// A side that flipped every ending merges like one that did not, and the
// result, conflicts included, is wholly in the flipped style.
func TestMergeText_FlippedSideMatchesUnflippedMerge(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	clean := func(lines []string) string {
		return strings.ReplaceAll(strings.Join(lines, ""), "\r", "")
	}
	for range 20_000 {
		baseLines := randomLines(r, 10)
		base, ours, theirs := clean(baseLines), clean(randomEdit(r, baseLines)), clean(randomEdit(r, baseLines))
		if !strings.Contains(base, "\n") {
			continue
		}
		merged, wantConflict := MergeText([]byte(base), []byte(ours), []byte(theirs))
		// A side without any ending has no style to flip to.
		if strings.Contains(ours, "\n") {
			got, conflicted := MergeText([]byte(base), []byte(toCRLF(ours)), []byte(theirs))
			require.Equal(t, toCRLF(string(merged)), string(got), "ours flipped: base %q ours %q theirs %q", base, ours, theirs)
			require.Equal(t, wantConflict, conflicted)
		}
		if strings.Contains(theirs, "\n") {
			got, conflicted := MergeText([]byte(base), []byte(ours), []byte(toCRLF(theirs)))
			require.Equal(t, toCRLF(string(merged)), string(got), "theirs flipped: base %q ours %q theirs %q", base, ours, theirs)
			require.Equal(t, wantConflict, conflicted)
		}
	}
}
