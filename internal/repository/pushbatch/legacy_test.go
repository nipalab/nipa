package pushbatch

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/usecase"
)

// legacyTree answers the old-layout reads from maps keyed by node id.
type legacyTree struct {
	files    map[int64][]*domain.File
	children map[int64][]*domain.TreeNode
	failOn   string
}

var errLegacy = errors.New("legacy read failed")

func (l legacyTree) ListFilesByTree(_ context.Context, id int64) ([]*domain.File, error) {
	if l.failOn == "files" {
		return nil, errLegacy
	}
	return l.files[id], nil
}

func (l legacyTree) ListTreeChildren(_ context.Context, id int64) ([]*domain.TreeNode, error) {
	if l.failOn == "children" {
		return nil, errLegacy
	}
	return l.children[id], nil
}

func TestLegacyRows_ExpandsTheChange(t *testing.T) {
	tree := legacyTree{
		files: map[int64][]*domain.File{
			10: {{Name: "keep.txt", Mode: 0o755, SizeBytes: 3, IsBinary: true, Encoding: "zstd", Hash: domain.Hash{1}, Chunks: []domain.Chunk{{Hash: domain.Hash{11}}, {Hash: domain.Hash{12}}}},
				{Name: "gone.txt", Hash: domain.Hash{2}}, {Name: "edit.txt", Hash: domain.Hash{3}}},
			20: {{Name: "x", Hash: domain.Hash{4}}},
		},
		children: map[int64][]*domain.TreeNode{
			10: {{ID: 20, Name: "a", Hash: domain.Hash{5}}, {ID: 30, Name: "kept", Hash: domain.Hash{6}}, {ID: 40, Name: "empty", Hash: domain.Hash{7}}},
		},
	}
	root := int64(1)
	req := usecase.ApplyPushRequest{Dirs: []usecase.PushDir{
		{ID: 1, Name: "root", Mode: 0o444, Hash: domain.Hash{8}, BaseTreeID: 10, Removed: []string{"empty", "gone.txt"},
			Files: []usecase.PushFileRow{{Name: "edit.txt", Mode: 0o644, Hash: domain.Hash{9}, ChunkHashes: []domain.Hash{{13}}}}},
		{ID: 2, ParentID: &root, Name: "a", Mode: 0o444, Hash: domain.Hash{14}, BaseTreeID: 20,
			Files: []usecase.PushFileRow{{Name: "y", Mode: 0o644, Hash: domain.Hash{15}}}},
		{ID: 3, ParentID: &root, Name: "new", Mode: 0o444, Hash: domain.Hash{16},
			Files: []usecase.PushFileRow{{Name: "n", Mode: 0o644, Hash: domain.Hash{17}}}},
	}}
	nodes, files, err := LegacyRows(context.Background(), tree, req)
	require.NoError(t, err)
	require.Equal(t, []NodeRow{
		{ID: 1, Hash: domain.Hash{8}, Name: "root", Mode: 0o444},
		{ID: 4, Hash: domain.Hash{6}, Name: "kept", Mode: 0o444, ParentID: &root},
		{ID: 2, Hash: domain.Hash{14}, Name: "a", Mode: 0o444, ParentID: &root},
		{ID: 3, Hash: domain.Hash{16}, Name: "new", Mode: 0o444, ParentID: &root},
	}, nodes)
	byName := map[string]FileRow{}
	for _, f := range files {
		byName[f.Name] = f
	}
	require.Len(t, files, 5, "edit.txt, keep.txt; y and the carried x; n")
	require.Equal(t, FileRow{Name: "keep.txt", Mode: 0o755, SizeBytes: 3, IsBinary: true, Encoding: "zstd", Hash: domain.Hash{1}, TreeID: 1,
		ChunkHashes: []domain.Hash{{11}, {12}}}, byName["keep.txt"])
	require.Equal(t, domain.Hash{9}, byName["edit.txt"].Hash)
	require.Equal(t, int64(2), byName["x"].TreeID)
	require.Equal(t, int64(3), byName["n"].TreeID)

	for _, fail := range []string{"files", "children"} {
		tree.failOn = fail
		_, _, err := LegacyRows(context.Background(), tree, req)
		require.ErrorIs(t, err, errLegacy, fail)
		_, err = LegacyEntries(context.Background(), tree, 10)
		require.ErrorIs(t, err, errLegacy, fail)
	}
	_, _, err = LegacyRows(context.Background(), tree, usecase.ApplyPushRequest{})
	require.Error(t, err)
}

func TestLegacyEntries(t *testing.T) {
	tree := legacyTree{
		files:    map[int64][]*domain.File{1: {{ID: 5, Name: "b", Mode: 0o644, Hash: domain.Hash{1}, SizeBytes: 2, IsBinary: true, Encoding: "raw"}}},
		children: map[int64][]*domain.TreeNode{1: {{ID: 6, Name: "a", Mode: 0o444, Hash: domain.Hash{2}}, {ID: 7, Name: "c", Hash: domain.Hash{3}}}},
	}
	got, err := LegacyEntries(context.Background(), tree, 1)
	require.NoError(t, err)
	require.Equal(t, []domain.TreeEntry{
		{Name: "a", IsDir: true, Mode: 0o444, ID: 6, Hash: domain.Hash{2}},
		{Name: "b", Mode: 0o644, ID: 5, Hash: domain.Hash{1}, SizeBytes: 2, IsBinary: true, Encoding: "raw"},
		{Name: "c", IsDir: true, ID: 7, Hash: domain.Hash{3}},
	}, got)
}
