package diff

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRestoreLines(t *testing.T) {
	for _, tc := range []struct {
		name               string
		old, new, want     string
		oldLines, newLines []int
	}{
		{"one of two blocks", "a\nb\nc\nd\n", "A\nb\nc\nD\n", "a\nb\nc\nD\n", []int{1}, []int{1}},
		{"first line of an edited block", "x\na\nb\ny\n", "x\nA\nB\ny\n", "x\na\nB\ny\n", []int{2}, []int{2}},
		{"last line of an edited block stays in place", "x\na\nb\ny\n", "x\nA\nB\ny\n", "x\nA\nb\ny\n", []int{3}, []int{3}},
		{"whole block", "x\na\nb\ny\n", "x\nA\nB\ny\n", "x\na\nb\ny\n", []int{2, 3}, []int{2, 3}},
		{"added line", "a\nb\n", "a\nn\nm\nb\n", "a\nm\nb\n", nil, []int{2}},
		{"removed line", "a\nx\ny\nb\n", "a\nb\n", "a\ny\nb\n", []int{3}, nil},
		{"emptied file", "a\nb\n", "", "a\nb\n", []int{1, 2}, nil},
		{"CRLF kept", "a\r\nb\r\n", "A\r\nB\r\n", "A\r\nb\r\n", []int{2}, []int{2}},
		{"line ending itself", "a\nb\n", "a\r\nb\r\n", "a\nb\r\n", []int{1}, []int{1}},
		{"missing final newline comes back", "a\nb", "a\nB\n", "a\nb", []int{2}, []int{2}},
		{"unterminated line moved inside", "a\nb", "a\nB\nc\n", "a\nb\nc\n", []int{2}, []int{2}},
		{"unterminated CRLF line moved inside", "a\r\nb", "a\r\nB\r\nc\r\n", "a\r\nb\r\nc\r\n", []int{2}, []int{2}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := RestoreLines([]byte(tc.old), []byte(tc.new), tc.oldLines, tc.newLines, DefaultBudget)
			require.NoError(t, err)
			require.Equal(t, tc.want, string(got))
		})
	}
}

func TestRestoreLines_RejectsLinesOutsideTheChanges(t *testing.T) {
	old, cur := []byte("a\nb\nc\n"), []byte("a\nB\nc\n")
	for _, tc := range [][2][]int{{nil, nil}, {{1}, nil}, {nil, {3}}, {{2}, {2, 99}}, {{0}, nil}} {
		_, err := RestoreLines(old, cur, tc[0], tc[1], DefaultBudget)
		require.ErrorIs(t, err, ErrLinesMismatch)
	}
}

func TestRestoreLines_Budget(t *testing.T) {
	old, cur := []byte("a\nb\nc\n"), []byte("x\nb\nz\n")
	for _, b := range []Budget{{MaxBytes: 2}, {MaxLines: 2}, {MaxCost: 1}} {
		_, err := RestoreLines(old, cur, []int{1}, []int{1}, b)
		require.ErrorIs(t, err, ErrTooLarge)
	}
}

// Restoring every line the hunks show gives the old file back, and the line
// numbers are the ones the hunks carry.
func TestRestoreLines_AllHunkLinesGiveOld(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	file := func() []byte {
		var b strings.Builder
		for range r.Intn(12) {
			fmt.Fprintf(&b, "%d\n", r.Intn(4))
		}
		if r.Intn(3) == 0 {
			b.WriteString("end")
		}
		return []byte(b.String())
	}
	for range 2000 {
		old, cur := file(), file()
		var back, drop []int
		for _, h := range HunksBudget(old, cur, Options{Context: DefaultContext}, DefaultBudget).Hunks {
			for _, l := range h.Lines {
				switch l.Kind {
				case '-':
					back = append(back, l.Old)
				case '+':
					drop = append(drop, l.New)
				}
			}
		}
		if len(back)+len(drop) == 0 {
			continue
		}
		got, err := RestoreLines(old, cur, back, drop, DefaultBudget)
		require.NoError(t, err)
		require.Equal(t, string(old), string(got), "from %q", cur)
	}
}
