package pushbatch

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/usecase"
)

// LegacyReader reads a directory of the old tree layout (tree_nodes, files,
// file_chunks) by node id: its files with their chunk lists and its
// sub-directories.
type LegacyReader interface {
	ListFilesByTree(ctx context.Context, treeID int64) ([]*domain.File, error)
	ListTreeChildren(ctx context.Context, parentID int64) ([]*domain.TreeNode, error)
}

// LegacyRows expands a push request, whose directories carry only what the
// change writes and drops, into the rows the old layout stored for it: every
// rebuilt directory with all its files (and their chunk lists) and a
// reference node, mode 0o444, per sub-directory it keeps. The base trees of
// the request must be old-layout nodes (a request built by the push usecase
// over a reader of the old tables). Only the conversion tests write the old
// layout.
func LegacyRows(ctx context.Context, reader LegacyReader, req usecase.ApplyPushRequest) ([]NodeRow, []FileRow, error) {
	nextID := int64(0)
	rebuilt := map[int64][]string{}
	for _, d := range req.Dirs {
		nextID = max(nextID, d.ID)
		if d.ParentID != nil {
			rebuilt[*d.ParentID] = append(rebuilt[*d.ParentID], d.Name)
		}
	}
	var nodes []NodeRow
	var files []FileRow
	for _, d := range req.Dirs {
		nodes = append(nodes, NodeRow{ID: d.ID, Hash: d.Hash, Name: d.Name, Mode: d.Mode, ParentID: d.ParentID})
		replaced := map[string]bool{}
		for _, name := range d.Removed {
			replaced[name] = true
		}
		for _, name := range rebuilt[d.ID] {
			replaced[name] = true
		}
		for _, f := range d.Files {
			replaced[f.Name] = true
			files = append(files, FileRow{
				Name: f.Name, Mode: f.Mode, SizeBytes: f.SizeBytes, IsBinary: f.IsBinary,
				Encoding: f.Encoding, Hash: f.Hash, TreeID: d.ID, ChunkHashes: f.ChunkHashes,
			})
		}
		if d.BaseTreeID == 0 {
			continue
		}
		baseFiles, err := reader.ListFilesByTree(ctx, d.BaseTreeID)
		if err != nil {
			return nil, nil, err
		}
		for _, f := range baseFiles {
			if replaced[f.Name] {
				continue
			}
			chunks := make([]domain.Hash, len(f.Chunks))
			for i, c := range f.Chunks {
				chunks[i] = c.Hash
			}
			files = append(files, FileRow{
				Name: f.Name, Mode: f.Mode, SizeBytes: f.SizeBytes, IsBinary: f.IsBinary,
				Encoding: f.Encoding, Hash: f.Hash, TreeID: d.ID, ChunkHashes: chunks,
			})
		}
		children, err := reader.ListTreeChildren(ctx, d.BaseTreeID)
		if err != nil {
			return nil, nil, err
		}
		for _, c := range children {
			if replaced[c.Name] {
				continue
			}
			nextID++
			parent := d.ID
			nodes = append(nodes, NodeRow{ID: nextID, Hash: c.Hash, Name: c.Name, Mode: 0o444, ParentID: &parent})
		}
	}
	if len(nodes) == 0 {
		return nil, nil, fmt.Errorf("push request has no directories")
	}
	return nodes, files, nil
}

// LegacyEntries is ListTreeEntries over the old layout: the files and
// sub-directories of one old node, in bytewise name order.
func LegacyEntries(ctx context.Context, reader LegacyReader, treeID int64) ([]domain.TreeEntry, error) {
	files, err := reader.ListFilesByTree(ctx, treeID)
	if err != nil {
		return nil, err
	}
	children, err := reader.ListTreeChildren(ctx, treeID)
	if err != nil {
		return nil, err
	}
	out := make([]domain.TreeEntry, 0, len(files)+len(children))
	for _, f := range files {
		out = append(out, domain.TreeEntry{Name: f.Name, Mode: f.Mode, ID: f.ID, Hash: f.Hash,
			SizeBytes: f.SizeBytes, IsBinary: f.IsBinary, Encoding: f.Encoding})
	}
	for _, c := range children {
		out = append(out, domain.TreeEntry{Name: c.Name, IsDir: true, Mode: c.Mode, ID: c.ID, Hash: c.Hash})
	}
	slices.SortFunc(out, func(a, b domain.TreeEntry) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}
