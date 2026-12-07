package usecase

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/snow"
)

// TestBuildApplyRequest_CarriesOnlyTheChange checks the request a build
// produces against clashBaseTree: each rebuilt directory names its base
// listing, the files written, the rebuilt sub-directories and the base names
// it drops; nothing for the entries it keeps, and nothing for a directory
// left empty, which is dropped from its parent.
func TestBuildApplyRequest_CarriesOnlyTheChange(t *testing.T) {
	node, err := snow.NewNode(1)
	require.NoError(t, err)
	type dir struct {
		base    bool
		files   []string
		removed []string
	}
	cases := []struct {
		name    string
		files   []string
		removed []string
		want    map[string]dir
	}{
		{name: "an edit keeps every sibling", files: []string{"a/x/one"},
			want: map[string]dir{"root": {base: true}, "a": {base: true}, "x": {base: true, files: []string{"one"}}}},
		{name: "a removed file", removed: []string{"rootfile"},
			want: map[string]dir{"root": {base: true, removed: []string{"rootfile"}}}},
		{name: "an emptied folder", removed: []string{"e/only"},
			want: map[string]dir{"root": {base: true, removed: []string{"e"}}}},
		{name: "a file becomes a folder", files: []string{"a/b/c"}, removed: []string{"a/b"},
			want: map[string]dir{"root": {base: true}, "a": {base: true}, "b": {files: []string{"c"}}}},
		{name: "a folder becomes a file", files: []string{"a/x"}, removed: []string{"a/x/one", "a/x/two", "a/x/sub/deep"},
			want: map[string]dir{"root": {base: true}, "a": {base: true, files: []string{"x"}}}},
		{name: "a new folder", files: []string{"n/p/q"},
			want: map[string]dir{"root": {base: true}, "n": {}, "p": {files: []string{"q"}}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo, head := clashBaseTree.repo(t)
			root, err := buildNewTree(context.Background(), repo, head, pushFilesAt(tc.files...), tc.removed)
			require.NoError(t, err)
			req := buildApplyRequest(node, 1, 2, &head.ID, nil, nil, "m", "", root)
			got := map[string]dir{}
			for i, d := range req.Dirs {
				if i == 0 {
					require.Nil(t, d.ParentID)
				} else {
					require.NotNil(t, d.ParentID)
				}
				var names []string
				for _, f := range d.Files {
					names = append(names, f.Name)
				}
				got[d.Name] = dir{base: d.BaseTreeID != 0, files: names, removed: d.Removed}
			}
			require.Equal(t, tc.want, got)
		})
	}
}

// TestBuildApplyRequest_SharesTheBuiltRows: the request's file rows are the
// built tree's (one copy per pushed file), and a name pushed twice by a
// caller that skips validation keeps the last file, as before.
func TestBuildApplyRequest_SharesTheBuiltRows(t *testing.T) {
	node, err := snow.NewNode(1)
	require.NoError(t, err)
	files := pushFilesAt("n/a", "n/b", "n/a")
	files[0].SizeBytes, files[2].SizeBytes = 1, 3
	root, err := buildNewTree(context.Background(), nil, nil, files, nil)
	require.NoError(t, err)
	req := buildApplyRequest(node, 1, 2, nil, nil, nil, "m", "", root)
	require.Len(t, req.Dirs, 2)
	dir := req.Dirs[1]
	require.Equal(t, []string{"a", "b"}, []string{dir.Files[0].Name, dir.Files[1].Name})
	require.Equal(t, int64(3), dir.Files[0].SizeBytes, "the last file of a name wins")
	require.Same(t, &root.Children[0].Files[0], &dir.Files[0], "the request holds the built rows, not a copy")
}
