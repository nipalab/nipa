package usecase

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/nipalab/nipa/internal/diff"
	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/externals"
	"github.com/nipalab/nipa/internal/snow"
)

// chunkReader reads stored chunk content back for the browser endpoints.
type chunkReader interface {
	Get(ctx context.Context, projectID snow.ID, hash domain.Hash) ([]byte, error)
}

// NewBranchWithChunks builds a Branch with content access for tree, blob and
// commit-diff browsing.
func NewBranchWithChunks(permUc permissionUsecase, branchRepo branchRepository, snowNode snow.Node, chunks chunkReader) *Branch {
	branch := NewBranch(permUc, branchRepo, snowNode)
	branch.chunks = chunks
	return branch
}

// TreeAt returns the readable subtree at path for a branch name, commit id or
// the default branch when rev is empty. Hidden paths return not found.
func (b *Branch) TreeAt(ctx context.Context, projectID snow.ID, rev, path string) (*domain.TreeNode, error) {
	listing, err := b.listTree(ctx, projectID, rev, path, false, nil)
	if err != nil {
		return nil, err
	}
	return listing.Node, nil
}

// TreeAtWithHistory returns the readable subtree at path together with the
// latest commit that touched the directory and each of its entries.
func (b *Branch) TreeAtWithHistory(ctx context.Context, projectID snow.ID, rev, path string) (*domain.TreeNode, *TreeHistory, error) {
	listing, err := b.listTree(ctx, projectID, rev, path, true, nil)
	if err != nil {
		return nil, nil, err
	}
	return listing.Node, listing.History, nil
}

// listTree lists the directory at path; with an origin it also adds the
// externals of the root .nipaexternals (TreeListing), and a path at or
// below a declared external that the parent does not track lists as an
// empty directory with Inside set instead of not found.
func (b *Branch) listTree(ctx context.Context, projectID snow.ID, rev, path string, withHistory bool, origin *ExternalsOrigin) (*TreeListing, error) {
	if !b.permUc.HasProjectAccess(ctx, projectID, domain.PermissionRead) {
		return nil, domain.NewErrorNoPermission()
	}
	commitID, err := b.resolveRevision(ctx, projectID, rev)
	if err != nil {
		return nil, err
	}
	path = strings.Trim(path, "/")
	if commitID == nil {
		if path != "" {
			return nil, domain.NewErrorNotFound(fmt.Sprintf("path %q not found", path))
		}
		return &TreeListing{Node: &domain.TreeNode{}, History: &TreeHistory{ByPath: map[string]*domain.CommitLogEntry{}}}, nil
	}
	filter, err := b.permUc.CompileFilter(ctx, projectID, domain.PermissionRead)
	if err != nil {
		return nil, err
	}
	var node *domain.TreeNode
	var file *externals.File
	switch {
	case filter.All() && origin != nil:
		node, file, err = b.shallowDirWithExternals(ctx, projectID, *commitID, path)
	case filter.All():
		node, err = b.shallowDirAt(ctx, *commitID, path)
	default:
		var root *domain.TreeNode
		root, err = b.commitTreeManifest(ctx, projectID, *commitID, true)
		if err != nil {
			return nil, err
		}
		if origin != nil {
			file = b.fileExternals(ctx, projectID, root.FileChildren)
		}
		node = root
		if path != "" {
			if !filter.CanDescend(path) {
				return nil, domain.NewErrorNotFound(fmt.Sprintf("path %q not found", path))
			}
			node = findLoadedTreeNode(root, path)
		}
	}
	if err != nil {
		return nil, err
	}
	listing := &TreeListing{Node: node}
	if origin != nil {
		b.addExternals(ctx, listing, file, path, filter, *origin)
	}
	if node == nil {
		if listing.Inside == nil {
			return nil, domain.NewErrorNotFound(fmt.Sprintf("path %q not found", path))
		}
		listing.Node = &domain.TreeNode{}
		return listing, nil
	}
	if withHistory {
		if listing.History, err = b.treeHistory(ctx, projectID, *commitID, path, node); err != nil {
			return nil, err
		}
	}
	return listing, nil
}

// shallowDirAt loads the direct files and sub-directories of path using the
// stored tree hashes. It must only be used when the caller can read everything.
func (b *Branch) shallowDirAt(ctx context.Context, commitID snow.ID, path string) (*domain.TreeNode, error) {
	node, err := b.treeNodeAtCommit(ctx, commitID, path)
	if err != nil || node == nil {
		return nil, err
	}
	return b.loadShallow(ctx, node)
}

func (b *Branch) loadShallow(ctx context.Context, node *domain.TreeNode) (*domain.TreeNode, error) {
	files, err := b.branchRepo.ListFilesByTree(ctx, node.ID)
	if err != nil {
		return nil, err
	}
	children, err := b.branchRepo.ListTreeChildren(ctx, node.ID)
	if err != nil {
		return nil, err
	}
	node.FileChildren = files
	node.TreeChildren = children
	return node, nil
}

// fileEntryAt resolves one readable file by walking only its ancestor
// directories.
func (b *Branch) fileEntryAt(ctx context.Context, projectID snow.ID, commitID snow.ID, path string) (diff.Entry, bool, error) {
	segments := splitPath(path)
	if len(segments) == 0 {
		return diff.Entry{}, false, nil
	}
	filter, err := b.permUc.CompileFilter(ctx, projectID, domain.PermissionRead)
	if err != nil {
		return diff.Entry{}, false, err
	}
	if !filter.Allow(path) {
		return diff.Entry{}, false, nil
	}
	parent := strings.Join(segments[:len(segments)-1], "/")
	if parent != "" && !filter.CanDescend(parent) {
		return diff.Entry{}, false, nil
	}
	node, err := b.treeNodeAtCommit(ctx, commitID, parent)
	if err != nil || node == nil {
		return diff.Entry{}, false, err
	}
	files, err := b.branchRepo.ListFilesByTree(ctx, node.ID)
	if err != nil {
		return diff.Entry{}, false, err
	}
	name := segments[len(segments)-1]
	for _, file := range files {
		if file.Name != name {
			continue
		}
		entry := diff.FromTree(&domain.TreeNode{FileChildren: []*domain.File{file}})[name]
		entry.Path = strings.Join(segments, "/")
		return entry, true, nil
	}
	return diff.Entry{}, false, nil
}

// TreeFilesAt flattens every readable file under path with repo-relative paths.
func (b *Branch) TreeFilesAt(ctx context.Context, projectID snow.ID, rev, path string) ([]diff.Entry, error) {
	if !b.permUc.HasProjectAccess(ctx, projectID, domain.PermissionRead) {
		return nil, domain.NewErrorNoPermission()
	}
	commitID, err := b.resolveRevision(ctx, projectID, rev)
	if err != nil {
		return nil, err
	}
	path = strings.Trim(path, "/")
	if commitID == nil {
		return []diff.Entry{}, nil
	}
	if path != "" {
		filter, err := b.permUc.CompileFilter(ctx, projectID, domain.PermissionRead)
		if err != nil {
			return nil, err
		}
		if !filter.CanDescend(path) {
			return nil, domain.NewErrorNotFound(fmt.Sprintf("path %q not found", path))
		}
	}
	root, err := b.commitTreeManifest(ctx, projectID, *commitID, true)
	if err != nil {
		return nil, err
	}
	if path != "" && findLoadedTreeNode(root, path) == nil {
		return nil, domain.NewErrorNotFound(fmt.Sprintf("path %q not found", path))
	}
	prefix := path
	if prefix != "" {
		prefix += "/"
	}
	files := make([]diff.Entry, 0)
	for filePath, entry := range diff.FromTree(root) {
		if prefix == "" || strings.HasPrefix(filePath, prefix) {
			files = append(files, entry)
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	return files, nil
}

// FileEntry resolves one readable file at the given revision without reading
// its content.
func (b *Branch) FileEntry(ctx context.Context, projectID snow.ID, rev, path string) (diff.Entry, error) {
	if !b.permUc.HasProjectAccess(ctx, projectID, domain.PermissionRead) {
		return diff.Entry{}, domain.NewErrorNoPermission()
	}
	commitID, err := b.resolveRevision(ctx, projectID, rev)
	if err != nil {
		return diff.Entry{}, err
	}
	path = strings.Trim(path, "/")
	if commitID == nil {
		return diff.Entry{}, domain.NewErrorNotFound(fmt.Sprintf("file %q not found", path))
	}
	entry, ok, err := b.fileEntryAt(ctx, projectID, *commitID, path)
	if err != nil {
		return diff.Entry{}, err
	}
	if !ok {
		return diff.Entry{}, domain.NewErrorNotFound(fmt.Sprintf("file %q not found", path))
	}
	return entry, nil
}

// ReadEntry reassembles the content of an entry returned by FileEntry.
func (b *Branch) ReadEntry(ctx context.Context, projectID snow.ID, entry diff.Entry) ([]byte, error) {
	if b.chunks == nil {
		return nil, domain.NewErrorInternalServer("chunk store is not configured")
	}
	data, err := diff.LoadContent(b.loadChunk(ctx, projectID), entry)
	if err != nil {
		return nil, domain.NewErrorInternalServer(err.Error())
	}
	return data, nil
}

// FileContent reassembles one readable file at the given revision.
func (b *Branch) FileContent(ctx context.Context, projectID snow.ID, rev, path string) ([]byte, diff.Entry, error) {
	entry, err := b.FileEntry(ctx, projectID, rev, path)
	if err != nil {
		return nil, diff.Entry{}, err
	}
	data, err := b.ReadEntry(ctx, projectID, entry)
	if err != nil {
		return nil, diff.Entry{}, err
	}
	return data, entry, nil
}

// CommitDiff returns the path-filtered diff between a commit and its first
// parent (or an explicit base) plus the resolved base commit id.
func (b *Branch) CommitDiff(ctx context.Context, projectID snow.ID, commitID snow.ID, baseID *snow.ID) ([]diff.FileDiff, *snow.ID, error) {
	if !b.permUc.HasProjectAccess(ctx, projectID, domain.PermissionRead) {
		return nil, nil, domain.NewErrorNoPermission()
	}
	commit, err := b.commitByIDInProject(ctx, projectID, commitID)
	if err != nil {
		return nil, nil, err
	}
	resolvedBase := baseID
	if resolvedBase == nil {
		resolvedBase = commit.Parent1ID
	}

	headRoot, err := b.branchRepo.GetTreeNode(ctx, commit.TreeID)
	if err != nil {
		return nil, nil, err
	}
	var baseRoot *domain.TreeNode
	if resolvedBase != nil {
		baseCommit, err := b.commitByIDInProject(ctx, projectID, *resolvedBase)
		if err != nil {
			return nil, nil, err
		}
		baseRoot, err = b.branchRepo.GetTreeNode(ctx, baseCommit.TreeID)
		if err != nil {
			return nil, nil, err
		}
	}
	files, err := b.diffRoots(ctx, projectID, baseRoot, headRoot)
	if err != nil {
		return nil, nil, err
	}
	return files, resolvedBase, nil
}

func (b *Branch) resolveRevision(ctx context.Context, projectID snow.ID, rev string) (*snow.ID, error) {
	if rev == "" {
		branch, err := b.branchRepo.GetDefaultBranch(ctx, projectID)
		if err != nil {
			return nil, err
		}
		return branch.CommitID, nil
	}
	branch, err := b.branchRepo.GetBranchByName(ctx, projectID, rev)
	if err == nil {
		return branch.CommitID, nil
	}
	if !domain.IsErrorNotFound(err) {
		return nil, err
	}
	commitID, parseErr := snow.ParseBase36(rev)
	if parseErr != nil {
		return nil, domain.NewErrorNotFound(fmt.Sprintf("revision %q not found", rev))
	}
	commit, err := b.commitByIDInProject(ctx, projectID, commitID)
	if err != nil {
		return nil, err
	}
	return &commit.ID, nil
}

func (b *Branch) loadChunk(ctx context.Context, projectID snow.ID) func(domain.Hash) ([]byte, error) {
	if b.chunks == nil {
		return nil
	}
	return func(hash domain.Hash) ([]byte, error) {
		return b.chunks.Get(ctx, projectID, hash)
	}
}

func findLoadedTreeNode(root *domain.TreeNode, path string) *domain.TreeNode {
	if root == nil {
		return nil
	}
	node := root
	for _, segment := range strings.Split(strings.Trim(path, "/"), "/") {
		if segment == "" {
			continue
		}
		var next *domain.TreeNode
		for _, child := range node.TreeChildren {
			if child.Name == segment {
				next = child
				break
			}
		}
		if next == nil {
			return nil
		}
		node = next
	}
	return node
}

// TreeDiffBetween diffs a base commit against a head commit with both sides
// pruned by the caller's read filter.
func (b *Branch) TreeDiffBetween(ctx context.Context, projectID snow.ID, baseID *snow.ID, headID snow.ID) ([]diff.FileDiff, error) {
	if !b.permUc.HasProjectAccess(ctx, projectID, domain.PermissionRead) {
		return nil, domain.NewErrorNoPermission()
	}
	var baseRoot *domain.TreeNode
	if baseID != nil {
		baseCommit, err := b.commitByIDInProject(ctx, projectID, *baseID)
		if err != nil {
			return nil, err
		}
		baseRoot, err = b.branchRepo.GetTreeNode(ctx, baseCommit.TreeID)
		if err != nil {
			return nil, err
		}
	}
	headCommit, err := b.branchRepo.GetCommit(ctx, headID)
	if err != nil {
		return nil, err
	}
	headRoot, err := b.branchRepo.GetTreeNode(ctx, headCommit.TreeID)
	if err != nil {
		return nil, err
	}
	return b.diffRoots(ctx, projectID, baseRoot, headRoot)
}

// diffRoots diffs two commit roots with both sides pruned by the caller's read
// filter, loading only the directories that differ.
func (b *Branch) diffRoots(ctx context.Context, projectID snow.ID, baseRoot, headRoot *domain.TreeNode) ([]diff.FileDiff, error) {
	filter, err := b.permUc.CompileFilter(ctx, projectID, domain.PermissionRead)
	if err != nil {
		return nil, err
	}
	baseEntries, headEntries, err := b.changedTreeEntries(ctx, baseRoot, headRoot, filter)
	if err != nil {
		return nil, err
	}
	return b.diffChanges(ctx, projectID, baseEntries, headEntries)
}
