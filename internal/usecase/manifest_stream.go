package usecase

import (
	"context"
	"fmt"

	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/snow"
	"github.com/nipalab/nipa/internal/treehash"
)

// The streamed manifest (ManifestStream) reads a tree in bounded batches.
// They are variables so tests can shrink them.
var (
	// manifestBatchDirs bounds the directories of one read: the
	// repositories send one listing statement per 500 tree ids.
	manifestBatchDirs = 500
	// manifestPlanFiles is the number of files one planning read aims at:
	// a tree of wide directories is read in fewer directories per batch.
	manifestPlanFiles = 100000
	// manifestSendFiles bounds the files whose chunk lists are read and
	// held at once while sending (one ListChunksByFiles call).
	manifestSendFiles = 20000
	// manifestKeepFiles bounds the file metadata the plan keeps for sending,
	// so a small manifest is not read twice; the files of the directories
	// past it are read again while sending (usually from the tree cache).
	manifestKeepFiles = 100000
)

// ManifestSink receives a streamed manifest in the order the manifest stream
// of the RPC carries it: every directory (depth 0 is the start directory)
// followed by its own files, then its sub-directories, depth first. Dir gets
// the directory's hash as the manifest shows it (rehashed over what the view
// keeps, like rehashTree). File gets the file with its chunk list; the value
// is the sink's to keep but its chunk slice may be shared with another file
// of the same content.
type ManifestSink interface {
	Dir(depth int32, name string, hash domain.Hash) error
	File(file *domain.File) error
}

// ManifestStream is the manifest of one tree (GetTreeManifest's, for the same
// arguments) planned for sending in bounded memory. Planning walks the tree
// level by level like loadTreeManifest but reads file metadata without chunk
// lists and keeps only a skeleton of the kept directories with their
// manifest hashes; Send then reads each batch of directories' chunk lists
// (and, past manifestKeepFiles, their file metadata again) right before
// handing them to the sink. Trees rows are immutable, so the two reads see
// the same content without a transaction.
//
// Memory: the skeleton costs about 200 bytes per kept directory, the kept
// file metadata at most manifestKeepFiles files (plus the files of the few
// directories whose hash has to be recomputed: the ones on the boundary of a
// read filter or sparse prefix), and one batch at a time the files and chunk
// lists of at most manifestSendFiles files (one directory wider than that is
// sent in slices of it).
//
// Tree cache: a full manifest (recursive, no sparse prefix) reads every
// listing and chunk list of the commit once, so its reads carry a
// domain.BulkRead: they use what the cache holds but add only a bounded share
// of the listings they miss (the top levels) and none of the chunk lists,
// instead of evicting what everyday requests reuse. A folder or sparse
// manifest fills the cache as any read does.
//
// A stream is sent once.
type ManifestStream struct {
	b        *Branch
	root     *streamDir
	filter   *PathFilter
	sparse   domain.PrefixSet
	bulk     *domain.BulkRead
	kept     int
	planSeen int
	planDirs int
}

// streamDir is a kept directory of a planned manifest.
type streamDir struct {
	id     int64
	name   string
	path   string
	stored domain.Hash
	// hash is the manifest hash: stored when the subtree is clean.
	hash domain.Hash
	// files are the visible files, nil when there are none or when they
	// were dropped (reread set) to stay within manifestKeepFiles.
	files  []*domain.File
	nfiles int
	reread bool
	// children are the descended sub-directories, after planning only the
	// kept ones, in name order.
	children []*streamDir
	// local: nothing of the directory's own listing is hidden or skipped
	// and the listing hashes to its stored hash. clean: local, and so are
	// all descendants; the manifest hash then is the stored hash.
	local bool
	clean bool
}

// RootHash is the manifest hash of the start directory (rehashTree's).
func (s *ManifestStream) RootHash() domain.Hash { return s.root.manifestHash() }

// GetTreeManifestStream is GetTreeManifest planned for streaming (see
// ManifestStream); nil means no tree, as GetTreeManifest's nil does.
func (b *Branch) GetTreeManifestStream(ctx context.Context, projectID snow.ID, branchName string, paths []string, treeHash string, recursive bool) (*ManifestStream, error) {
	if !b.permUc.HasProjectAccess(ctx, projectID, domain.PermissionRead) {
		return nil, domain.NewErrorNoPermission()
	}
	sparse, err := domain.NewPrefixSet(paths)
	if err != nil {
		return nil, domain.NewErrorUser(err.Error())
	}
	branch, err := b.branchRepo.GetBranchByName(ctx, projectID, branchName)
	if domain.IsErrorNotFound(err) {
		return nil, domain.NewErrorNotFound(fmt.Sprintf("branch %q not found", branchName))
	}
	if err != nil {
		return nil, err
	}
	if branch.CommitID == nil {
		if !sparse.Empty() {
			return nil, domain.NewErrorNotFound(fmt.Sprintf("path %q not found in branch %q", sparse[0], branchName))
		}
		return nil, nil
	}
	commit, err := b.branchRepo.GetCommit(ctx, *branch.CommitID)
	if err != nil {
		return nil, err
	}
	return b.streamForCommit(ctx, projectID, commit, sparse, recursive, treeHash, fmt.Sprintf("branch %q", branchName))
}

// GetCommitTreeManifestStream is GetCommitTreeManifest planned for streaming.
func (b *Branch) GetCommitTreeManifestStream(ctx context.Context, projectID snow.ID, commitID snow.ID, paths []string, recursive bool) (*ManifestStream, error) {
	if !b.permUc.HasProjectAccess(ctx, projectID, domain.PermissionRead) {
		return nil, domain.NewErrorNoPermission()
	}
	sparse, err := domain.NewPrefixSet(paths)
	if err != nil {
		return nil, domain.NewErrorUser(err.Error())
	}
	commit, err := b.commitByIDInProject(ctx, projectID, commitID)
	if err != nil {
		return nil, err
	}
	return b.streamForCommit(ctx, projectID, commit, sparse, recursive, "", fmt.Sprintf("commit %s", commitID.Base36()))
}

// GetCommitStream is GetCommit with the tree planned for streaming: the
// commit and its whole recursive manifest in the caller's view.
func (b *Branch) GetCommitStream(ctx context.Context, projectID snow.ID, commitID snow.ID) (*domain.Commit, *ManifestStream, error) {
	if !b.permUc.HasProjectAccess(ctx, projectID, domain.PermissionRead) {
		return nil, nil, domain.NewErrorNoPermission()
	}
	commit, err := b.commitByIDInProject(ctx, projectID, commitID)
	if err != nil {
		return nil, nil, err
	}
	root, err := b.branchRepo.GetTreeNode(ctx, commit.TreeID)
	if err != nil {
		return nil, nil, err
	}
	filter, err := b.permUc.CompileFilter(ctx, projectID, domain.PermissionRead)
	if err != nil {
		return nil, nil, err
	}
	stream, err := b.planManifest(ctx, root, "", true, filter, nil)
	if err != nil {
		return nil, nil, err
	}
	return commit, stream, nil
}

// streamForCommit is manifestForCommit planned for streaming.
func (b *Branch) streamForCommit(ctx context.Context, projectID snow.ID, commit *domain.Commit, sparse domain.PrefixSet, recursive bool, treeHash, source string) (*ManifestStream, error) {
	root, filter, unchanged, err := b.manifestStart(ctx, projectID, commit, sparse, treeHash, source)
	if err != nil || unchanged {
		return nil, err
	}
	stream, err := b.planManifest(ctx, root, "", recursive, filter, sparse)
	if err != nil {
		return nil, err
	}
	if treeHash != "" && equalHashHex(treeHash, stream.RootHash()) {
		return nil, nil
	}
	return stream, nil
}

// planManifest plans the manifest of node (at path) for streaming. Like
// loadTreeManifest it walks level by level, filters directories before they
// join the next level and skips nodes with the empty-tree hash; a level is
// read in batches of manifestBatchDirs directories (fewer for wide ones), each
// one ListFileMetaByTrees, or when recursive one ListFileMetaAndChildrenByTrees.
func (b *Branch) planManifest(ctx context.Context, node *domain.TreeNode, path string, recursive bool, filter *PathFilter, sparse domain.PrefixSet) (*ManifestStream, error) {
	s := &ManifestStream{b: b, filter: filter, sparse: sparse}
	if recursive && sparse.Empty() {
		s.bulk = &domain.BulkRead{}
		ctx = domain.ContextWithBulkRead(ctx, s.bulk)
	}
	s.root = &streamDir{id: node.ID, name: node.Name, path: path, stored: node.Hash}
	if node.Hash == emptyTreeHash {
		s.root.local, s.root.clean, s.root.hash = true, true, emptyTreeHash
		return s, nil
	}
	levels := [][]*streamDir{{s.root}}
	for level := levels[0]; len(level) > 0; {
		var next []*streamDir
		for start := 0; start < len(level); {
			end := min(start+s.planBatch(), len(level))
			children, err := s.planBatchRead(ctx, level[start:end], recursive)
			if err != nil {
				return nil, err
			}
			next = append(next, children...)
			start = end
		}
		if len(next) > 0 {
			levels = append(levels, next)
		}
		level = next
	}
	// Bottom-up: drop directories left without files and sub-directories,
	// and find the subtrees whose manifest hash is the stored one.
	var rehash []*streamDir
	for i := len(levels) - 1; i >= 0; i-- {
		for _, d := range levels[i] {
			d.clean = d.local
			kept := d.children[:0]
			for _, c := range d.children {
				if c.nfiles == 0 && len(c.children) == 0 {
					d.clean = false
					continue
				}
				d.clean = d.clean && c.clean
				kept = append(kept, c)
			}
			clear(d.children[len(kept):])
			d.children = kept
			if !d.clean {
				rehash = append(rehash, d)
			}
		}
	}
	if err := s.loadDropped(ctx, rehash); err != nil {
		return nil, err
	}
	// rehash is deepest first, so children are settled before parents.
	for _, d := range rehash {
		files := make([]treehash.FileEntry, 0, len(d.files))
		for _, f := range d.files {
			files = append(files, treehash.FileEntry{Name: f.Name, Hash: f.Hash, Mode: f.Mode})
		}
		trees := make([]treehash.TreeEntry, 0, len(d.children))
		for _, c := range d.children {
			trees = append(trees, treehash.TreeEntry{Name: c.name, Hash: c.manifestHash()})
		}
		d.hash = treehash.TreeHash(files, trees)
	}
	return s, nil
}

func (d *streamDir) manifestHash() domain.Hash {
	if d.clean {
		return d.stored
	}
	return d.hash
}

// planBatch is the number of directories the next planning read takes:
// manifestBatchDirs, or fewer once the directories read so far average more
// than manifestPlanFiles / manifestBatchDirs files.
func (s *ManifestStream) planBatch() int {
	if s.planDirs == 0 || s.planSeen == 0 {
		return manifestBatchDirs
	}
	avg := max(s.planSeen/s.planDirs, 1)
	return min(max(manifestPlanFiles/avg, 1), manifestBatchDirs)
}

// planBatchRead reads one batch of a level and returns its descended
// sub-directories.
func (s *ManifestStream) planBatchRead(ctx context.Context, batch []*streamDir, recursive bool) ([]*streamDir, error) {
	ids := distinctDirIDs(batch)
	var files map[int64][]*domain.File
	var children map[int64][]*domain.TreeNode
	var err error
	if recursive {
		// One read of the listings: a bulk read does not cache them, so
		// two calls would read each listing twice.
		files, children, err = s.b.branchRepo.ListFileMetaAndChildrenByTrees(ctx, ids)
	} else {
		files, err = s.b.branchRepo.ListFileMetaByTrees(ctx, ids)
	}
	if err != nil {
		return nil, err
	}
	var next []*streamDir
	for _, d := range batch {
		all := files[d.id]
		s.planSeen += len(all)
		s.planDirs++
		visible := s.visibleFiles(d.path, all)
		d.local = len(visible) == len(all) && recursive
		for _, child := range children[d.id] {
			childPath := joinTreePath(d.path, child.Name)
			if !s.filter.CanDescend(childPath) || !s.sparse.CanDescend(childPath) || child.Hash == emptyTreeHash {
				d.local = false
				continue
			}
			c := &streamDir{id: child.ID, name: child.Name, path: childPath, stored: child.Hash}
			d.children = append(d.children, c)
			next = append(next, c)
		}
		if d.local {
			d.local = listingHash(all, children[d.id]) == d.stored
		}
		d.nfiles = len(visible)
		switch {
		case len(visible) == 0:
		case !d.local || s.kept+len(visible) <= manifestKeepFiles:
			// A directory whose hash may have to be recomputed keeps its
			// files: they are its hash input.
			d.files = visible
			s.kept += len(visible)
		default:
			d.reread = true
		}
	}
	return next, nil
}

// visibleFiles returns the files of the directory at dir that the view
// keeps; all itself when it keeps every one.
func (s *ManifestStream) visibleFiles(dir string, all []*domain.File) []*domain.File {
	if s.filter != nil && s.filter.all && s.sparse.Empty() {
		return all
	}
	var visible []*domain.File
	hidden := false
	for i, file := range all {
		filePath := joinTreePath(dir, file.Name)
		keep := s.filter.Allow(filePath) && (s.sparse.Covers(filePath) || keepRootTeamFile(dir, file.Name, s.sparse))
		switch {
		case !keep && !hidden:
			hidden = true
			visible = append(make([]*domain.File, 0, len(all)), all[:i]...)
		case keep && hidden:
			visible = append(visible, file)
		}
	}
	if !hidden {
		return all
	}
	return visible
}

// listingHash is the tree hash of a directory's full listing.
func listingHash(files []*domain.File, dirs []*domain.TreeNode) domain.Hash {
	fileEntries := make([]treehash.FileEntry, 0, len(files))
	for _, f := range files {
		fileEntries = append(fileEntries, treehash.FileEntry{Name: f.Name, Hash: f.Hash, Mode: f.Mode})
	}
	treeEntries := make([]treehash.TreeEntry, 0, len(dirs))
	for _, d := range dirs {
		treeEntries = append(treeEntries, treehash.TreeEntry{Name: d.Name, Hash: d.Hash})
	}
	return treehash.TreeHash(fileEntries, treeEntries)
}

func distinctDirIDs(dirs []*streamDir) []int64 {
	ids := make([]int64, 0, len(dirs))
	seen := make(map[int64]struct{}, len(dirs))
	for _, d := range dirs {
		if _, ok := seen[d.id]; ok {
			continue
		}
		seen[d.id] = struct{}{}
		ids = append(ids, d.id)
	}
	return ids
}

// loadDropped reads the file metadata of the directories among dirs whose
// files were dropped, in batches of manifestBatchDirs. Such a directory is
// local (a directory with hidden entries keeps its files), so every file of
// its listing is visible.
func (s *ManifestStream) loadDropped(ctx context.Context, dirs []*streamDir) error {
	var dropped []*streamDir
	for _, d := range dirs {
		if d.reread {
			dropped = append(dropped, d)
		}
	}
	for start := 0; start < len(dropped); start += manifestBatchDirs {
		batch := dropped[start:min(start+manifestBatchDirs, len(dropped))]
		files, err := s.b.branchRepo.ListFileMetaByTrees(ctx, distinctDirIDs(batch))
		if err != nil {
			return err
		}
		for _, d := range batch {
			d.files = s.visibleFiles(d.path, files[d.id])
			d.nfiles, d.reread = len(d.files), false
		}
	}
	return nil
}

// streamItem is one directory of the send order.
type streamItem struct {
	dir   *streamDir
	depth int32
}

// Send hands the manifest to sink, depth first. Directories are taken in
// windows of at most manifestBatchDirs directories and manifestSendFiles
// files (a wider directory is a window of its own, its chunk lists read in
// slices of manifestSendFiles files): each window costs at most one
// ListFileMetaByTrees (only for directories past manifestKeepFiles) and one
// ListChunksByFiles, and its files are released once sent.
func (s *ManifestStream) Send(ctx context.Context, sink ManifestSink) error {
	ctx = domain.ContextWithBulkRead(ctx, s.bulk)
	order := s.order()
	for start := 0; start < len(order); {
		end, files := start, 0
		for end < len(order) && end-start < manifestBatchDirs {
			n := order[end].dir.nfiles
			if end > start && files+n > manifestSendFiles {
				break
			}
			files += n
			end++
		}
		if err := s.sendWindow(ctx, sink, order[start:end]); err != nil {
			return err
		}
		start = end
	}
	return nil
}

// order lists the kept directories depth first, a directory before its
// sub-directories.
func (s *ManifestStream) order() []streamItem {
	var order []streamItem
	stack := []streamItem{{dir: s.root}}
	for len(stack) > 0 {
		it := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		order = append(order, it)
		for i := len(it.dir.children) - 1; i >= 0; i-- {
			stack = append(stack, streamItem{dir: it.dir.children[i], depth: it.depth + 1})
		}
	}
	return order
}

func (s *ManifestStream) sendWindow(ctx context.Context, sink ManifestSink, window []streamItem) error {
	var dropped []*streamDir
	for _, it := range window {
		if it.dir.reread {
			dropped = append(dropped, it.dir)
		}
	}
	if err := s.loadDropped(ctx, dropped); err != nil {
		return err
	}
	if len(window) == 1 {
		// Possibly wider than manifestSendFiles: its chunks in slices.
		d := window[0].dir
		if err := sink.Dir(window[0].depth, d.name, d.manifestHash()); err != nil {
			return err
		}
		for start := 0; start < len(d.files); start += manifestSendFiles {
			part := d.files[start:min(start+manifestSendFiles, len(d.files))]
			chunks, err := s.chunksOf(ctx, part)
			if err != nil {
				return err
			}
			if err := sendFiles(sink, part, chunks); err != nil {
				return err
			}
		}
		d.files = nil
		return nil
	}
	var all []*domain.File
	for _, it := range window {
		all = append(all, it.dir.files...)
	}
	chunks, err := s.chunksOf(ctx, all)
	if err != nil {
		return err
	}
	for _, it := range window {
		if err := sink.Dir(it.depth, it.dir.name, it.dir.manifestHash()); err != nil {
			return err
		}
		if err := sendFiles(sink, it.dir.files, chunks); err != nil {
			return err
		}
		it.dir.files = nil
	}
	return nil
}

// chunksOf reads the chunk lists of the files' contents in one call.
func (s *ManifestStream) chunksOf(ctx context.Context, files []*domain.File) (map[int64][]domain.Chunk, error) {
	if len(files) == 0 {
		return nil, nil
	}
	ids := make([]int64, 0, len(files))
	seen := make(map[int64]struct{}, len(files))
	for _, f := range files {
		if _, ok := seen[f.ID]; ok {
			continue
		}
		seen[f.ID] = struct{}{}
		ids = append(ids, f.ID)
	}
	return s.b.branchRepo.ListChunksByFiles(ctx, ids)
}

func sendFiles(sink ManifestSink, files []*domain.File, chunks map[int64][]domain.Chunk) error {
	for _, f := range files {
		out := *f
		out.Chunks = chunks[f.ID]
		if err := sink.File(&out); err != nil {
			return err
		}
	}
	return nil
}
