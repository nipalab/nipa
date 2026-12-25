package merge

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMergeText_LineEndings(t *testing.T) {
	tests := []struct {
		name                       string
		base, ours, theirs, merged string
		conflicted                 bool
	}{
		{
			name: "ours flipped, theirs edited",
			base: "a\nb\nc\n", ours: "a\r\nb\r\nc\r\n", theirs: "a\nB\nc\n",
			merged: "a\r\nB\r\nc\r\n",
		},
		{
			name: "theirs flipped, ours edited",
			base: "a\nb\nc\n", ours: "a\nB\nc\n", theirs: "a\r\nb\r\nc\r\n",
			merged: "a\r\nB\r\nc\r\n",
		},
		{
			name: "flip back to LF, other side edited",
			base: "a\r\nb\r\nc\r\n", ours: "a\nb\nc\n", theirs: "a\r\nB\r\nc\r\n",
			merged: "a\nB\nc\n",
		},
		{
			name: "lines inserted by the side that did not flip follow the file",
			base: "a\nb\n", ours: "a\r\nb\r\n", theirs: "a\nnew\nb\nend\n",
			merged: "a\r\nnew\r\nb\r\nend\r\n",
		},
		{
			name: "lines deleted by the side that did not flip",
			base: "a\nb\nc\n", ours: "a\r\nb\r\nc\r\n", theirs: "a\nc\n",
			merged: "a\r\nc\r\n",
		},
		{
			name: "both edited, one flipped",
			base: "a\nb\nc\nd\n", ours: "A\r\nb\r\nc\r\nd\r\n", theirs: "a\nb\nc\nD\n",
			merged: "A\r\nb\r\nc\r\nD\r\n",
		},
		{
			name: "same edit, ours flipped",
			base: "a\nb\n", ours: "a\r\nB\r\n", theirs: "a\nB\n",
			merged: "a\r\nB\r\n",
		},
		{
			name: "same edit, theirs flipped",
			base: "a\nb\n", ours: "a\nB\n", theirs: "a\r\nB\r\n",
			merged: "a\r\nB\r\n",
		},
		{
			name: "both restyled a mixed file differently: ours wins",
			base: "a\r\nb\n", ours: "a\nb\n", theirs: "a\r\nb\r\n",
			merged: "a\nb\n",
		},
		{
			name: "one side normalized a mixed file, the other edited it",
			base: "a\r\nb\nc\r\n", ours: "a\r\nb\nC\r\n", theirs: "a\nb\nc\n",
			merged: "a\nb\nC\n",
		},
		{
			name: "mixed file: every line keeps its bytes",
			base: "a\r\nb\nc\r\nd\n", ours: "a\r\nb\nc\r\nD\n", theirs: "A\r\nb\nc\r\nd\n",
			merged: "A\r\nb\nc\r\nD\n",
		},
		{
			name: "mixed file: an ending changed on one line only",
			base: "a\r\nb\nc\r\nd\n", ours: "a\r\nb\r\nc\r\nd\n", theirs: "a\r\nb\nc\r\nd\nnew\n",
			merged: "a\r\nb\r\nc\r\nd\nnew\n",
		},
		{
			name: "a side that became mixed is not normalized",
			base: "a\nb\nc\n", ours: "a\r\nb\nc\n", theirs: "a\nb\nC\n",
			merged: "a\r\nb\nC\n",
		},
		{
			name: "conflict in a CRLF file has CRLF markers",
			base: "a\r\nb\r\n", ours: "a\r\nX\r\n", theirs: "a\r\nY\r\n",
			merged:     "a\r\n<<<<<<< ours\r\nX\r\n=======\r\nY\r\n>>>>>>> theirs\r\n",
			conflicted: true,
		},
		{
			name: "conflict with a flipped side is wholly in its style",
			base: "a\nb\n", ours: "a\nX\n", theirs: "a\r\nY\r\n",
			merged:     "a\r\n<<<<<<< ours\r\nX\r\n=======\r\nY\r\n>>>>>>> theirs\r\n",
			conflicted: true,
		},
		{
			name: "conflict after a flip to LF is wholly LF",
			base: "a\r\nb\r\n", ours: "a\nX\n", theirs: "a\r\nY\r\n",
			merged:     "a\n<<<<<<< ours\nX\n=======\nY\n>>>>>>> theirs\n",
			conflicted: true,
		},
		{
			name: "conflict in a mixed file has LF markers and untouched sides",
			base: "a\r\nb\nc\n", ours: "a\r\nX\r\nc\n", theirs: "a\r\nY\nc\n",
			merged:     "a\r\n<<<<<<< ours\nX\r\n=======\nY\n>>>>>>> theirs\nc\n",
			conflicted: true,
		},
		{
			name: "missing final newline stays strict",
			base: "a\r\nb", ours: "a\r\nB", theirs: "a\r\nb\r\nc",
			merged:     "a\r\n<<<<<<< ours\r\nB\r\n=======\r\nb\r\nc\r\n>>>>>>> theirs\r\n",
			conflicted: true,
		},
		{
			name: "missing final newline survives a flip",
			base: "a\nb", ours: "a\r\nb", theirs: "A\nb",
			merged: "A\r\nb",
		},
		{
			name: "removing the final newline is an edit, not an ending",
			base: "a\nb\n", ours: "a\r\nb\r\n", theirs: "a\nb",
			merged: "a\r\nb",
		},
		{
			name: "empty base, same text: ours wins",
			base: "", ours: "a\nb\n", theirs: "a\r\nb\r\n",
			merged: "a\nb\n",
		},
		{
			name: "empty base, only theirs",
			base: "", ours: "", theirs: "a\r\n",
			merged: "a\r\n",
		},
		{
			name: "empty base, only ours",
			base: "", ours: "a\r\n", theirs: "",
			merged: "a\r\n",
		},
		{
			name: "empty base, different text",
			base: "", ours: "a\r\n", theirs: "b\n",
			merged:     "<<<<<<< ours\r\na\r\n\r\n=======\r\nb\r\n\r\n>>>>>>> theirs\r\n",
			conflicted: true,
		},
		{
			name: "ours without any ending leaves the style to theirs",
			base: "a\nb\n", ours: "a", theirs: "a\r\nb\r\nc\r\n",
			merged:     "<<<<<<< ours\r\na\r\n=======\r\na\r\nb\r\nc\r\n\r\n>>>>>>> theirs\r\n",
			conflicted: true,
		},
		{
			name: "a lone CR is content",
			base: "a\rb\nc\n", ours: "a\rb\r\nc\r\n", theirs: "a\rB\nc\n",
			merged: "a\rB\r\nc\r\n",
		},
		{
			name: "only the last CR belongs to the ending",
			base: "a\r\r\nb\n", ours: "a\r\nb\n", theirs: "a\r\r\nB\n",
			merged: "a\r\nB\n",
		},
		{
			name: "removing a lone CR against another edit conflicts",
			base: "a\r!\n", ours: "a!\n", theirs: "a\r?\n",
			merged:     "<<<<<<< ours\na!\n=======\na\r?\n>>>>>>> theirs\n",
			conflicted: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			merged, conflicted := MergeText([]byte(tt.base), []byte(tt.ours), []byte(tt.theirs))
			require.Equal(t, tt.merged, string(merged))
			require.Equal(t, tt.conflicted, conflicted)
		})
	}
}

func TestResult_EndingCandidates(t *testing.T) {
	base := map[string]File{"mod.txt": file(t, "mod.txt", []byte("base\n"))}
	add := func(content string) File { return file(t, "", []byte(content)) }
	exec := add("a\nb\n")
	exec.Mode = 0o755
	huge := add("a\n")
	huge.SizeBytes = maxEndingCheckBytes + 1
	ours := map[string]File{
		"same.txt": add("a\nb\n"), "other.txt": add("x\ny\n"), "bin": add("\x00a\n"),
		"mode.sh": exec, "long.txt": add("a\nb\nc\nd\ne\nf\n"), "huge.txt": huge,
	}
	theirs := map[string]File{
		"same.txt": add("a\r\nb\r\n"), "other.txt": add("z\r\ny\r\n"), "bin": add("\x00a\r\n"),
		"mode.sh": add("a\r\nb\r\n"), "long.txt": add("a\n"), "huge.txt": add("a\r\n"),
		"mod.txt": add("theirs\n"),
	}
	res := ThreeWay(base, ours, theirs)
	require.Len(t, res.Conflicts, 7)

	var paths []string
	for _, c := range res.EndingCandidates() {
		paths = append(paths, c.Path)
	}
	require.Equal(t, []string{"other.txt", "same.txt"}, paths)

	res.KeepOurs()
	require.Len(t, res.Conflicts, 7)
	res.KeepOurs("same.txt", "not-a-conflict")
	require.Len(t, res.Conflicts, 6)
	require.Equal(t, KeepOurs, res.Entries["same.txt"].Decision)
	require.Equal(t, AddAddConflict, res.Entries["other.txt"].Decision)
	require.NotContains(t, res.Entries, "not-a-conflict")
}
