//go:build treeproto

package treeproto

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/treehash"
)

// layout is the read side the walks below need; it is the shape of the
// usecase layer's treeBatchReader plus the root and path lookups.
type layout interface {
	Name() string
	Root(ctx context.Context, commit commitRef) (*domain.TreeNode, error)
	ChildByName(ctx context.Context, parent *domain.TreeNode, name string) (*domain.TreeNode, error)
	// Level reads the files (with chunk lists when withChunks) and child
	// directories of the given directories.
	Level(ctx context.Context, ids []int64, withChunks bool) (map[int64][]*domain.File, map[int64][]*domain.TreeNode, error)
	ChunksByFiles(ctx context.Context, ids []int64) (map[int64][]domain.Chunk, error)
}

var emptyTree = treehash.TreeHash(nil, nil)

type walkEntry struct {
	node *domain.TreeNode
	path string
}

// fileDigest is what a manifest says about one path.
type fileDigest struct {
	Hash     domain.Hash
	Mode     int
	Size     int64
	IsBinary bool
	Encoding string
	Chunks   string
}

type manifestCount struct {
	files, chunks, dirs, levels int
}

// manifest loads node's subtree level by level with chunk lists, like
// Branch.loadTreeManifest (ListFilesByTrees + ListTreeChildrenByTrees per
// level). collect, when set, receives every file.
func manifest(ctx context.Context, l layout, node *domain.TreeNode, path string, collect map[string]fileDigest) (manifestCount, error) {
	var out manifestCount
	level := []walkEntry{{node: node, path: path}}
	for len(level) > 0 {
		out.levels++
		ids := make([]int64, 0, len(level))
		seen := map[int64]struct{}{}
		for _, e := range level {
			if _, ok := seen[e.node.ID]; !ok {
				seen[e.node.ID] = struct{}{}
				ids = append(ids, e.node.ID)
			}
		}
		files, children, err := l.Level(ctx, ids, true)
		if err != nil {
			return out, err
		}
		var next []walkEntry
		for _, e := range level {
			out.dirs++
			for _, f := range files[e.node.ID] {
				out.files++
				out.chunks += len(f.Chunks)
				if collect != nil {
					var sb strings.Builder
					for _, c := range f.Chunks {
						sb.WriteString(c.Hash.String()[:8])
					}
					collect[joinPath(e.path, f.Name)] = fileDigest{Hash: f.Hash, Mode: f.Mode, Size: f.SizeBytes, IsBinary: f.IsBinary, Encoding: f.Encoding, Chunks: sb.String()}
				}
			}
			for _, c := range children[e.node.ID] {
				if c.Hash == emptyTree {
					continue
				}
				next = append(next, walkEntry{node: c, path: joinPath(e.path, c.Name)})
			}
		}
		level = next
	}
	return out, nil
}

// resolveDir walks from the commit's root to dirPath by name.
func resolveDir(ctx context.Context, l layout, commit commitRef, dirPath string) (*domain.TreeNode, error) {
	node, err := l.Root(ctx, commit)
	if err != nil {
		return nil, err
	}
	if dirPath == "" {
		return node, nil
	}
	for _, seg := range strings.Split(dirPath, "/") {
		if node, err = l.ChildByName(ctx, node, seg); err != nil {
			return nil, err
		}
	}
	return node, nil
}

// sparseManifest is a sparse clone / manifest of one directory.
func sparseManifest(ctx context.Context, l layout, commit commitRef, dirPath string) (manifestCount, error) {
	node, err := resolveDir(ctx, l, commit, dirPath)
	if err != nil {
		return manifestCount{}, err
	}
	return manifest(ctx, l, node, dirPath, nil)
}

// compareCommits is compareTrees between two commits (both sides deciding):
// level by level over directories whose hashes differ, metadata only, then
// one chunk batch for the differing files. It returns the differing paths.
func compareCommits(ctx context.Context, l layout, a, b commitRef) ([]string, error) {
	ra, err := l.Root(ctx, a)
	if err != nil {
		return nil, err
	}
	rb, err := l.Root(ctx, b)
	if err != nil {
		return nil, err
	}
	type dir struct {
		path  string
		nodes [2]*domain.TreeNode
	}
	var out []string
	var outFiles []*domain.File
	if ra.Hash == rb.Hash {
		return nil, nil
	}
	level := []dir{{nodes: [2]*domain.TreeNode{ra, rb}}}
	for len(level) > 0 {
		var ids []int64
		for _, d := range level {
			for _, n := range d.nodes {
				if n != nil && n.Hash != emptyTree {
					ids = append(ids, n.ID)
				}
			}
		}
		ids = slices.Compact(ids)
		files, children, err := l.Level(ctx, ids, false)
		if err != nil {
			return nil, err
		}
		var next []dir
		for _, d := range level {
			var sideFiles [2]map[string]*domain.File
			var sideDirs [2]map[string]*domain.TreeNode
			var names, dnames []string
			for s, n := range d.nodes {
				sideFiles[s] = map[string]*domain.File{}
				sideDirs[s] = map[string]*domain.TreeNode{}
				if n == nil {
					continue
				}
				for _, f := range files[n.ID] {
					sideFiles[s][f.Name] = f
					names = append(names, f.Name)
				}
				for _, c := range children[n.ID] {
					sideDirs[s][c.Name] = c
					dnames = append(dnames, c.Name)
				}
			}
			slices.Sort(names)
			for _, name := range slices.Compact(names) {
				fa, fb := sideFiles[0][name], sideFiles[1][name]
				if fa == nil || fb == nil || fa.Hash != fb.Hash || fa.Mode != fb.Mode {
					out = append(out, joinPath(d.path, name))
					if fa != nil {
						outFiles = append(outFiles, fa)
					}
					if fb != nil {
						outFiles = append(outFiles, fb)
					}
				}
			}
			slices.Sort(dnames)
			for _, name := range slices.Compact(dnames) {
				da, db := sideDirs[0][name], sideDirs[1][name]
				if da != nil && db != nil && da.Hash == db.Hash {
					continue
				}
				next = append(next, dir{path: joinPath(d.path, name), nodes: [2]*domain.TreeNode{da, db}})
			}
		}
		level = next
	}
	if len(outFiles) > 0 {
		ids := make([]int64, 0, len(outFiles))
		for _, f := range outFiles {
			ids = append(ids, f.ID)
		}
		slices.Sort(ids)
		chunks, err := l.ChunksByFiles(ctx, slices.Compact(ids))
		if err != nil {
			return nil, err
		}
		for _, f := range outFiles {
			if f.SizeBytes > 0 && len(chunks[f.ID]) == 0 {
				return nil, fmt.Errorf("%s: no chunks for file %d", l.Name(), f.ID)
			}
		}
	}
	slices.Sort(out)
	return out, nil
}
