package oldlayout

import (
	"context"

	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/treeconvert"
)

// Dirs reads single old-layout directories through a dialect's old readers
// (the verifier's treeconvert.OldTrees), so a push usecase over the old
// layout reads exactly what the verifier compares with: each node resolves
// to the oldest node of its hash that owns rows.
type Dirs struct {
	Old treeconvert.OldTrees
}

var _ Reader = Dirs{}

// GetTreeNode reads a commit's root node. Like the readers of the immutable
// tables it reports the name "root" and mode 0o444, which is what the old
// layout stored for roots.
func (d Dirs) GetTreeNode(ctx context.Context, id int64) (*domain.TreeNode, error) {
	hashes, err := d.Old.OldRootHashes(ctx, []int64{id})
	if err != nil {
		return nil, err
	}
	h, ok := hashes[id]
	if !ok {
		return nil, domain.NewErrorRecordNotFound()
	}
	return &domain.TreeNode{ID: id, Hash: hashFrom(h), Name: "root", Mode: 0o444}, nil
}

func (d Dirs) level(ctx context.Context, id int64) (treeconvert.OldLevel, error) {
	return d.Old.ReadOld(ctx, []int64{id})
}

// ListTreeChildren lists a node's sub-directories in name order.
func (d Dirs) ListTreeChildren(ctx context.Context, parentID int64) ([]*domain.TreeNode, error) {
	level, err := d.level(ctx, parentID)
	if err != nil {
		return nil, err
	}
	out := make([]*domain.TreeNode, 0, len(level.Children[parentID]))
	for _, c := range level.Children[parentID] {
		out = append(out, &domain.TreeNode{ID: c.ID, Hash: hashFrom(c.Hash), Name: c.Name, Mode: int(c.Mode)})
	}
	return out, nil
}

// GetTreeChildByName finds a sub-directory by name.
func (d Dirs) GetTreeChildByName(ctx context.Context, parentID int64, name string) (*domain.TreeNode, error) {
	children, err := d.ListTreeChildren(ctx, parentID)
	if err != nil {
		return nil, err
	}
	for _, c := range children {
		if c.Name == name {
			return c, nil
		}
	}
	return nil, domain.NewErrorRecordNotFound()
}

// ListFilesByTree lists a node's files with their chunk lists (hash and
// size), in name order.
func (d Dirs) ListFilesByTree(ctx context.Context, treeID int64) ([]*domain.File, error) {
	level, err := d.level(ctx, treeID)
	if err != nil {
		return nil, err
	}
	out := make([]*domain.File, 0, len(level.Files[treeID]))
	for _, f := range level.Files[treeID] {
		file := &domain.File{ID: f.ID, Hash: hashFrom(f.Hash), Name: f.Name, Mode: int(f.Mode), TreeID: treeID,
			SizeBytes: f.SizeBytes, IsBinary: f.IsBinary, Encoding: f.Encoding}
		for _, c := range level.Chunks[f.ID] {
			file.Chunks = append(file.Chunks, domain.Chunk{Hash: hashFrom(c.Hash), SizeBytes: c.SizeBytes})
		}
		out = append(out, file)
	}
	return out, nil
}

// ListFileMetaByTree is ListFilesByTree; the chunk lists come along.
func (d Dirs) ListFileMetaByTree(ctx context.Context, treeID int64) ([]*domain.File, error) {
	return d.ListFilesByTree(ctx, treeID)
}

// ListTreeEntries lists a node's files and sub-directories in bytewise name
// order.
func (d Dirs) ListTreeEntries(ctx context.Context, treeID int64) ([]domain.TreeEntry, error) {
	return Entries(ctx, d, treeID)
}

func hashFrom(b []byte) domain.Hash {
	var h domain.Hash
	copy(h[:], b)
	return h
}
