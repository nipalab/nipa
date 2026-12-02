package oldlayout

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/treeconvert"
)

// fakeOld answers the old readers from fixed levels.
type fakeOld struct {
	roots map[int64][]byte
	level treeconvert.OldLevel
	err   error
}

func (f fakeOld) ConvertedProjects(context.Context) ([]int64, error) { return nil, nil }
func (f fakeOld) ConvertedCommits(context.Context, int64) ([]treeconvert.ConvertedCommit, error) {
	return nil, nil
}
func (f fakeOld) OldRootHashes(_ context.Context, ids []int64) (map[int64][]byte, error) {
	out := map[int64][]byte{}
	for _, id := range ids {
		if h, ok := f.roots[id]; ok {
			out[id] = h
		}
	}
	return out, f.err
}
func (f fakeOld) ReadOld(context.Context, []int64) (treeconvert.OldLevel, error) {
	return f.level, f.err
}

func TestDirs_ReadsOneNode(t *testing.T) {
	old := fakeOld{
		roots: map[int64][]byte{1: {7}},
		level: treeconvert.OldLevel{
			Files:    map[int64][]treeconvert.OldFile{1: {{ID: 10, Name: "b.txt", Mode: 0o644, Hash: []byte{2}, SizeBytes: 5, IsBinary: true, Encoding: "zstd"}}},
			Children: map[int64][]treeconvert.OldDir{1: {{ID: 3, Name: "a", Mode: 0o444, Hash: []byte{4}}}},
			Chunks:   map[int64][]treeconvert.OldChunk{10: {{Hash: []byte{5}, SizeBytes: 2}, {Hash: []byte{6}, SizeBytes: 3}}},
		},
	}
	d := Dirs{Old: old}
	ctx := context.Background()

	root, err := d.GetTreeNode(ctx, 1)
	require.NoError(t, err)
	require.Equal(t, &domain.TreeNode{ID: 1, Hash: domain.Hash{7}, Name: "root", Mode: 0o444}, root)
	_, err = d.GetTreeNode(ctx, 2)
	require.True(t, domain.IsErrorNotFound(err))

	files, err := d.ListFileMetaByTree(ctx, 1)
	require.NoError(t, err)
	require.Len(t, files, 1)
	require.Equal(t, []domain.Chunk{{Hash: domain.Hash{5}, SizeBytes: 2}, {Hash: domain.Hash{6}, SizeBytes: 3}}, files[0].Chunks)
	require.Equal(t, "zstd", files[0].Encoding)

	child, err := d.GetTreeChildByName(ctx, 1, "a")
	require.NoError(t, err)
	require.Equal(t, int64(3), child.ID)
	_, err = d.GetTreeChildByName(ctx, 1, "zz")
	require.True(t, domain.IsErrorNotFound(err))

	entries, err := d.ListTreeEntries(ctx, 1)
	require.NoError(t, err)
	require.Equal(t, []string{"a", "b.txt"}, []string{entries[0].Name, entries[1].Name})
	require.True(t, entries[0].IsDir)
}

func TestDirs_Errors(t *testing.T) {
	boom := errors.New("old read failed")
	d := Dirs{Old: fakeOld{err: boom}}
	ctx := context.Background()
	_, err := d.GetTreeNode(ctx, 1)
	require.ErrorIs(t, err, boom)
	_, err = d.ListFilesByTree(ctx, 1)
	require.ErrorIs(t, err, boom)
	_, err = d.GetTreeChildByName(ctx, 1, "a")
	require.ErrorIs(t, err, boom)
}
