// Package treetest builds push requests by hand for the repository tests of
// both dialects: directories listed in full, the way the tests describe a
// tree, turned into the request shape the usecase produces
// (usecase.PushDir). It is test support only.
package treetest

import (
	"sort"

	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/treehash"
	"github.com/nipalab/nipa/internal/usecase"
)

// Node is a directory of a hand-built request. Without a Base, its files and
// child nodes are all its entries and Dirs gives it their tree hash. With a
// Base (a stored tree id), it is a change against that listing (its files
// and child nodes replace or add entries, Removed drops some) and keeps the
// Hash it carries, which the test computes.
type Node struct {
	ID       int64
	Hash     domain.Hash
	Name     string
	Mode     int
	ParentID *int64
	Base     int64
	Removed  []string
}

// File is a file written into the node with the id TreeID.
type File struct {
	Name        string
	Mode        int
	SizeBytes   int64
	IsBinary    bool
	Encoding    string
	Hash        domain.Hash
	TreeID      int64
	ChunkHashes []domain.Hash
}

// Row is f as the request carries it.
func (f File) Row() usecase.PushFileRow {
	return usecase.PushFileRow{
		Name: f.Name, Mode: f.Mode, SizeBytes: f.SizeBytes, IsBinary: f.IsBinary,
		Encoding: f.Encoding, Hash: f.Hash, ChunkHashes: f.ChunkHashes,
	}
}

// Dirs turns nodes (the root first, parents before children) and files into
// the request's directories, hashing every node without a base from its
// files and child nodes, children first.
func Dirs(nodes []Node, files []File) []usecase.PushDir {
	dirs := make([]usecase.PushDir, len(nodes))
	index := map[int64]int{}
	children := map[int64][]int{}
	for i, n := range nodes {
		index[n.ID] = i
		dirs[i] = usecase.PushDir{ID: n.ID, ParentID: n.ParentID, Name: n.Name, Mode: n.Mode, Hash: n.Hash, BaseTreeID: n.Base, Removed: n.Removed}
		if n.ParentID != nil {
			children[*n.ParentID] = append(children[*n.ParentID], i)
		}
	}
	for _, f := range files {
		if i, ok := index[f.TreeID]; ok {
			dirs[i].Files = append(dirs[i].Files, f.Row())
		}
	}
	// visiting stops a malformed request (a node its own ancestor) from
	// recursing forever; the repository refuses such a request.
	visiting := map[int]bool{}
	var hashOf func(i int) domain.Hash
	hashOf = func(i int) domain.Hash {
		d := &dirs[i]
		if visiting[i] {
			return d.Hash
		}
		visiting[i] = true
		var te []treehash.TreeEntry
		for _, c := range children[d.ID] {
			te = append(te, treehash.TreeEntry{Name: dirs[c].Name, Hash: hashOf(c)})
		}
		if d.BaseTreeID != 0 {
			return d.Hash
		}
		var fe []treehash.FileEntry
		for _, f := range d.Files {
			fe = append(fe, treehash.FileEntry{Name: f.Name, Mode: f.Mode, Hash: f.Hash})
		}
		sort.Slice(te, func(a, b int) bool { return te[a].Name < te[b].Name })
		d.Hash = treehash.TreeHash(fe, te)
		return d.Hash
	}
	if len(dirs) > 0 {
		hashOf(0)
	}
	return dirs
}
