package treetest

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/treehash"
)

func TestDirs(t *testing.T) {
	root := int64(1)
	f := File{Name: "f", Mode: 0o755, SizeBytes: 3, IsBinary: true, Encoding: "zstd", Hash: domain.Hash{7}, TreeID: 2, ChunkHashes: []domain.Hash{{1}}}
	dirs := Dirs([]Node{
		{ID: 1, Name: "root"},
		{ID: 2, ParentID: &root, Name: "a"},
		{ID: 3, ParentID: &root, Name: "b", Base: 9, Hash: domain.Hash{5}, Removed: []string{"x"}},
	}, []File{f, {Name: "lost", TreeID: 99}})
	require.Len(t, dirs, 3)
	aHash := treehash.TreeHash([]treehash.FileEntry{{Name: "f", Mode: 0o755, Hash: f.Hash}}, nil)
	require.Equal(t, aHash, dirs[1].Hash)
	require.Equal(t, f.Row(), dirs[1].Files[0])
	require.Equal(t, domain.Hash{5}, dirs[2].Hash, "a node with a base keeps its hash")
	require.Equal(t, int64(9), dirs[2].BaseTreeID)
	require.Equal(t, []string{"x"}, dirs[2].Removed)
	require.Equal(t, treehash.TreeHash(nil, []treehash.TreeEntry{{Name: "a", Hash: aHash}, {Name: "b", Hash: domain.Hash{5}}}), dirs[0].Hash)
	require.Empty(t, Dirs(nil, nil))
	require.Len(t, Dirs([]Node{{ID: 1}, {ID: 1, ParentID: &root}}, nil), 2, "a cycle does not recurse forever")
}
