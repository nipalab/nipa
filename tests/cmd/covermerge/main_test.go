package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParseProfile(t *testing.T) {
	p, err := parseProfile(strings.NewReader("mode: atomic\n\nexample.go:1.2,3.4 5 7\nexample.go:5.1,6.2 3 1\n"))
	require.NoError(t, err)
	require.Equal(t, "atomic", p.mode)
	require.Len(t, p.blocks, 2)
	require.Equal(t, block{numStmt: 5, count: 7}, p.blocks[blockKey{file: "example.go", startLine: 1, startCol: 2, endLine: 3, endCol: 4}])
	require.Equal(t, block{numStmt: 3, count: 1}, p.blocks[blockKey{file: "example.go", startLine: 5, startCol: 1, endLine: 6, endCol: 2}])
}

func TestParseProfileSetNormalizes(t *testing.T) {
	p, err := parseProfile(strings.NewReader("mode: set\nexample.go:1.2,3.4 5 9\nexample.go:1.2,3.4 5 0\n"))
	require.NoError(t, err)
	require.Equal(t, int64(1), p.blocks[blockKey{file: "example.go", startLine: 1, startCol: 2, endLine: 3, endCol: 4}].count)
}

func TestParseProfileErrors(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{name: "empty", in: "", want: "empty coverage profile"},
		{name: "missing header", in: "not a header\n", want: "missing mode header"},
		{name: "unknown mode", in: "mode: bogus\n", want: "unknown covermode"},
		{name: "malformed line", in: "mode: atomic\nexample.go bad\n", want: "malformed coverage line"},
		{name: "numStmt changed", in: "mode: atomic\nexample.go:1.2,3.4 5 1\nexample.go:1.2,3.4 6 1\n", want: "statement count changed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseProfile(strings.NewReader(tc.in))
			require.ErrorContains(t, err, tc.want)
		})
	}
}

func TestMergeProfilesSumsBlocks(t *testing.T) {
	a, err := parseProfile(strings.NewReader("mode: atomic\nexample.go:1.2,3.4 5 2\nexample.go:5.1,6.2 3 1\n"))
	require.NoError(t, err)
	b, err := parseProfile(strings.NewReader("mode: atomic\nexample.go:1.2,3.4 5 4\nother.go:7.1,8.2 2 3\n"))
	require.NoError(t, err)

	merged, err := mergeProfiles([]*profile{a, b})
	require.NoError(t, err)
	require.Equal(t, "atomic", merged.mode)
	require.Equal(t, int64(6), merged.blocks[blockKey{file: "example.go", startLine: 1, startCol: 2, endLine: 3, endCol: 4}].count)
	require.Equal(t, int64(1), merged.blocks[blockKey{file: "example.go", startLine: 5, startCol: 1, endLine: 6, endCol: 2}].count)
	require.Equal(t, int64(3), merged.blocks[blockKey{file: "other.go", startLine: 7, startCol: 1, endLine: 8, endCol: 2}].count)
}

func TestMergeProfilesSetMode(t *testing.T) {
	a, err := parseProfile(strings.NewReader("mode: set\nexample.go:1.2,3.4 5 0\n"))
	require.NoError(t, err)
	b, err := parseProfile(strings.NewReader("mode: set\nexample.go:1.2,3.4 5 2\n"))
	require.NoError(t, err)

	merged, err := mergeProfiles([]*profile{a, b})
	require.NoError(t, err)
	require.Equal(t, int64(1), merged.blocks[blockKey{file: "example.go", startLine: 1, startCol: 2, endLine: 3, endCol: 4}].count)
}

func TestMergeProfilesErrors(t *testing.T) {
	_, err := mergeProfiles(nil)
	require.ErrorContains(t, err, "no coverage profiles")

	atomic, err := parseProfile(strings.NewReader("mode: atomic\nexample.go:1.2,3.4 5 1\n"))
	require.NoError(t, err)
	count, err := parseProfile(strings.NewReader("mode: count\nexample.go:1.2,3.4 5 1\n"))
	require.NoError(t, err)
	_, err = mergeProfiles([]*profile{atomic, count})
	require.ErrorContains(t, err, "cannot merge covermode")

	changed, err := parseProfile(strings.NewReader("mode: atomic\nexample.go:1.2,3.4 6 1\n"))
	require.NoError(t, err)
	_, err = mergeProfiles([]*profile{atomic, changed})
	require.ErrorContains(t, err, "statement count changed")
}

func TestWriteProfileSortsBlocks(t *testing.T) {
	p, err := parseProfile(strings.NewReader("mode: atomic\nb.go:1.1,2.1 1 1\na.go:4.1,5.1 2 3\na.go:1.1,2.1 1 2\n"))
	require.NoError(t, err)
	var buf bytes.Buffer
	require.NoError(t, writeProfile(&buf, p))
	require.Equal(t, "mode: atomic\na.go:1.1,2.1 1 2\na.go:4.1,5.1 2 3\nb.go:1.1,2.1 1 1\n", buf.String())
}

func TestMergeFiles(t *testing.T) {
	dir := t.TempDir()
	in1 := filepath.Join(dir, "one.out")
	in2 := filepath.Join(dir, "two.out")
	out := filepath.Join(dir, "merged.out")
	require.NoError(t, os.WriteFile(in1, []byte("mode: atomic\nexample.go:1.2,3.4 5 2\n"), 0o644))
	require.NoError(t, os.WriteFile(in2, []byte("mode: atomic\nexample.go:1.2,3.4 5 4\n"), 0o644))

	require.NoError(t, mergeFiles(out, []string{in1, in2}))
	data, err := os.ReadFile(out)
	require.NoError(t, err)
	require.Equal(t, "mode: atomic\nexample.go:1.2,3.4 5 6\n", string(data))

	require.Error(t, mergeFiles(out, []string{filepath.Join(dir, "missing.out")}))
	bad := filepath.Join(dir, "bad.out")
	require.NoError(t, os.WriteFile(bad, []byte("mode: atomic\nbad\n"), 0o644))
	require.ErrorContains(t, mergeFiles(out, []string{bad}), "bad.out")
	require.Error(t, mergeFiles(filepath.Join(dir, "missing-dir", "merged.out"), []string{in1}))
}
