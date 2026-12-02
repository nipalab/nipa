//go:build treeproto

package treeproto

import (
	"context"
	"database/sql"
	"sort"

	"github.com/nipalab/nipa/ee/repository/postgres"
	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/snow"
	"github.com/nipalab/nipa/internal/treehash"
	"github.com/nipalab/nipa/internal/usecase"
)

// currentLayout drives TODAY's implementation: the real postgres
// BranchRepository and PushRepository over tree_nodes / files / file_chunks.
// Its push mirrors usecase.buildNewTree + buildApplyRequest: it reads the base
// of every rebuilt directory (files with chunks, children), rewrites every
// file of each rebuilt directory and writes a ref row per kept sibling.
type currentLayout struct {
	db       *sql.DB
	branches *postgres.BranchRepository
	push     *postgres.PushRepository
	node     snow.Node
	project  snow.ID
}

func newCurrentLayout(db *sql.DB, node snow.Node, project snow.ID) *currentLayout {
	return &currentLayout{db: db, branches: postgres.NewBranchRepository(db), push: postgres.NewPushRepository(db), node: node, project: project}
}

func (c *currentLayout) Name() string { return "today" }

func (c *currentLayout) Root(ctx context.Context, commit commitRef) (*domain.TreeNode, error) {
	row, err := c.branches.GetCommit(ctx, commit.ID)
	if err != nil {
		return nil, err
	}
	return c.branches.GetTreeNode(ctx, row.TreeID)
}

func (c *currentLayout) ChildByName(ctx context.Context, parent *domain.TreeNode, name string) (*domain.TreeNode, error) {
	return c.branches.GetTreeChildByName(ctx, parent.ID, name)
}

func (c *currentLayout) Level(ctx context.Context, ids []int64, withChunks bool) (map[int64][]*domain.File, map[int64][]*domain.TreeNode, error) {
	var files map[int64][]*domain.File
	var err error
	if withChunks {
		files, err = c.branches.ListFilesByTrees(ctx, ids)
	} else {
		files, err = c.branches.ListFileMetaByTrees(ctx, ids)
	}
	if err != nil {
		return nil, nil, err
	}
	children, err := c.branches.ListTreeChildrenByTrees(ctx, ids)
	return files, children, err
}

func (c *currentLayout) ChunksByFiles(ctx context.Context, ids []int64) (map[int64][]domain.Chunk, error) {
	return c.branches.ListChunksByFiles(ctx, ids)
}

// pnode is a rebuilt directory of today's push.
type pnode struct {
	id       int64
	name     string
	hash     domain.Hash
	files    []usecase.PushFileRow
	children []*pnode
	keep     []*domain.TreeNode
}

// Push applies the changes on top of head and returns the new head; stats
// gets the rows it asked the repository to write.
func (c *currentLayout) Push(ctx context.Context, branchID snow.ID, head commitRef, changes []change, rows *int64) (commitRef, error) {
	root, err := c.Root(ctx, head)
	if err != nil {
		return commitRef{}, err
	}
	plan := newPushPlan(changes)
	var next int64
	var build func(path string, base *domain.TreeNode) (*pnode, error)
	build = func(path string, base *domain.TreeNode) (*pnode, error) {
		next++
		n := &pnode{id: next, name: baseName(path)}
		var baseFiles []*domain.File
		var baseChildren []*domain.TreeNode
		if base != nil {
			if baseFiles, err = c.branches.ListFilesByTree(ctx, base.ID); err != nil {
				return nil, err
			}
			if baseChildren, err = c.branches.ListTreeChildren(ctx, base.ID); err != nil {
				return nil, err
			}
		}
		byName := map[string]usecase.PushFileRow{}
		for _, ch := range plan.changed[path] {
			f := ch.File
			byName[ch.base()] = usecase.PushFileRow{Name: ch.base(), Mode: f.Mode, SizeBytes: f.Size, IsBinary: f.IsBinary, Encoding: f.Encoding, Hash: f.Hash, ChunkHashes: f.Chunks}
		}
		for _, bf := range baseFiles {
			if _, ok := byName[bf.Name]; ok {
				continue
			}
			chunks := make([]domain.Hash, 0, len(bf.Chunks))
			for _, ch := range bf.Chunks {
				chunks = append(chunks, ch.Hash)
			}
			byName[bf.Name] = usecase.PushFileRow{Name: bf.Name, Mode: bf.Mode, SizeBytes: bf.SizeBytes, IsBinary: bf.IsBinary, Encoding: bf.Encoding, Hash: bf.Hash, ChunkHashes: chunks}
		}
		for _, f := range byName {
			f.TreeID = n.id
			n.files = append(n.files, f)
		}
		sort.Slice(n.files, func(i, j int) bool { return n.files[i].Name < n.files[j].Name })
		baseByName := map[string]*domain.TreeNode{}
		for _, ch := range baseChildren {
			baseByName[ch.Name] = ch
		}
		for _, sub := range plan.subdirs[path] {
			child, err := build(joinPath(path, sub), baseByName[sub])
			if err != nil {
				return nil, err
			}
			n.children = append(n.children, child)
		}
		for _, ch := range baseChildren {
			if !plan.rebuild[joinPath(path, ch.Name)] {
				n.keep = append(n.keep, ch)
			}
		}
		return n, nil
	}
	tree, err := build("", root)
	if err != nil {
		return commitRef{}, err
	}
	var hashOfNode func(n *pnode) domain.Hash
	hashOfNode = func(n *pnode) domain.Hash {
		files := make([]treehash.FileEntry, 0, len(n.files))
		for _, f := range n.files {
			files = append(files, treehash.FileEntry{Name: f.Name, Hash: f.Hash, Mode: f.Mode})
		}
		var trees []treehash.TreeEntry
		for _, k := range n.keep {
			trees = append(trees, treehash.TreeEntry{Name: k.Name, Hash: k.Hash})
		}
		for _, ch := range n.children {
			trees = append(trees, treehash.TreeEntry{Name: ch.name, Hash: hashOfNode(ch)})
		}
		n.hash = treehash.TreeHash(files, trees)
		return n.hash
	}
	hashOfNode(tree)
	req := c.request(branchID, head, tree, &next)
	if rows != nil {
		*rows += int64(len(req.Nodes) + len(req.Files) + 1)
		for _, f := range req.Files {
			*rows += int64(len(f.ChunkHashes))
		}
	}
	if err := c.push.ApplyPush(ctx, req); err != nil {
		return commitRef{}, err
	}
	return commitRef{ID: req.CommitID, Hash: req.CommitHash}, nil
}

// request lays the rebuilt tree out breadth first exactly like
// buildApplyRequest: node, its files, then a ref row per kept sibling.
func (c *currentLayout) request(branchID snow.ID, head commitRef, tree *pnode, next *int64) usecase.ApplyPushRequest {
	commitID := c.node.Generate()
	req := usecase.ApplyPushRequest{
		ProjectID: c.project, BranchID: branchID, CommitID: commitID, UserID: 1,
		Message: "push", CommitHash: treehash.CommitHash(tree.hash, []domain.Hash{head.Hash}, commitID.Base36()),
	}
	if head.ID != 0 {
		parent := head.ID
		req.ParentID = &parent
	}
	type queued struct {
		n      *pnode
		parent *int64
	}
	queue := []queued{{n: tree}}
	for len(queue) > 0 {
		q := queue[0]
		queue = queue[1:]
		req.Nodes = append(req.Nodes, usecase.PushNodeRow{ID: q.n.id, Hash: q.n.hash, Name: q.n.name, Mode: 0o444, ParentID: q.parent})
		req.Files = append(req.Files, q.n.files...)
		for _, k := range q.n.keep {
			*next++
			id := q.n.id
			req.Nodes = append(req.Nodes, usecase.PushNodeRow{ID: *next, Hash: k.Hash, Name: k.Name, Mode: k.Mode, ParentID: &id})
		}
		for _, ch := range q.n.children {
			id := q.n.id
			queue = append(queue, queued{n: ch, parent: &id})
		}
	}
	return req
}

// Seed writes the whole seed tree as one root commit (like a first push).
func (c *currentLayout) Seed(ctx context.Context, branchID snow.ID, root *dirSpec) (commitRef, error) {
	var next int64
	var conv func(d *dirSpec) *pnode
	conv = func(d *dirSpec) *pnode {
		next++
		n := &pnode{id: next, name: d.Name, hash: d.hash}
		for _, f := range d.Files {
			n.files = append(n.files, usecase.PushFileRow{Name: f.Name, Mode: f.Mode, SizeBytes: f.Size, IsBinary: f.IsBinary, Encoding: f.Encoding, Hash: f.Hash, TreeID: n.id, ChunkHashes: f.Chunks})
		}
		for _, ch := range d.Dirs {
			n.children = append(n.children, conv(ch))
		}
		return n
	}
	tree := conv(root)
	req := c.request(branchID, commitRef{}, tree, &next)
	if err := c.push.ApplyPush(ctx, req); err != nil {
		return commitRef{}, err
	}
	return commitRef{ID: req.CommitID, Hash: req.CommitHash}, nil
}

func baseName(path string) string {
	if path == "" {
		return "root"
	}
	return path[lastSlash(path)+1:]
}

func lastSlash(p string) int {
	for i := len(p) - 1; i >= 0; i-- {
		if p[i] == '/' {
			return i
		}
	}
	return -1
}
