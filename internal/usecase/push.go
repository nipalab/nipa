package usecase

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"

	"github.com/nipalab/nipa/internal/chunker"
	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/obs"
	"github.com/nipalab/nipa/internal/snow"
	"github.com/nipalab/nipa/internal/treehash"
)

//go:generate go run go.uber.org/mock/mockgen -source=$GOFILE -destination=push_mock_test.go -package=usecase
type pushRepository interface {
	ApplyPush(ctx context.Context, req ApplyPushRequest) error
	ApplyImport(ctx context.Context, req ApplyPushRequest) (*domain.Commit, error)
}

// ApplyPushRequest is one commit for the push repository to write: the
// commit row and the directories it rebuilds, each as a change against the
// listing it had in the base tree.
type ApplyPushRequest struct {
	ProjectID  snow.ID
	BranchID   snow.ID
	CommitID   snow.ID
	CommitHash domain.Hash
	ParentID   *snow.ID
	ParentID2  *snow.ID
	UserID     snow.ID
	Message    string
	// Dirs are the directories the commit rebuilds, every parent before its
	// children; Dirs[0] is the root. Every other directory of the commit's
	// tree is an unchanged entry of a rebuilt directory's base listing.
	Dirs []PushDir

	Origin      string
	AuthorName  string
	AuthorEmail string
	CreatedAt   *time.Time

	// PathChanges are the commit's path change index rows (what it changes
	// against its first parent; none for a root commit), written with the
	// commit when IndexPaths is set. A request without IndexPaths leaves the
	// commit unindexed, and the first per-path history read over it indexes
	// it from the stored trees.
	PathChanges []PathChange
	IndexPaths  bool
}

// PushDir is one rebuilt directory, described as a change against its base
// listing (the stored tree BaseTreeID): the files written into it (Files),
// the rebuilt sub-directories (the Dirs whose ParentID is ID) and the base
// entries it drops (Removed). Every other base entry, file or sub-directory,
// is carried over as stored, so the request and the repository's work follow
// the size of the change, not the width of the directory.
type PushDir struct {
	// ID is logical and unique within the request; ParentID is the logical id
	// of the parent directory, nil for the root.
	ID       int64
	ParentID *int64
	Name     string
	Mode     int
	// Hash is the directory's tree hash after the change. The repository
	// stores the listing it builds only under the hash that listing has, and
	// refuses the push when the two differ.
	Hash domain.Hash
	// BaseTreeID is the project's stored tree the directory changes, zero for
	// a directory the base tree does not hold (or a root commit's root).
	BaseTreeID int64
	// Files are written into the directory: each adds its name or replaces
	// the base entry of that name, file or directory.
	Files []PushFileRow
	// Removed are base entry names the directory drops: removed files and
	// sub-directories that are empty or emptied. Never a name of Files or of
	// a rebuilt sub-directory, which replace the base entry instead.
	Removed []string
}

// PushFileRow is a file written into a rebuilt directory.
type PushFileRow struct {
	Name        string
	Mode        int
	SizeBytes   int64
	IsBinary    bool
	Encoding    string
	Hash        domain.Hash
	ChunkHashes []domain.Hash
}

type Push struct {
	permUc     permissionUsecase
	branchRepo branchRepository
	pushRepo   pushRepository
	snowNode   snow.Node
	fileLocks  fileLockGate
	reviews    reviewPushGate
	hooks      hookPushGate
	metrics    *obs.Metrics
	maxFiles   int
	storage    storageWriteGate
	// chunkGrants and visible bound the chunks a path-restricted caller may
	// reference (WithChunkAccess).
	chunkGrants chunkGrantLookup
	visible     visibleChunkSource
	// content reads pushed and stored chunk content (the root
	// .nipaexternals check, WithContentReader).
	content chunkReader
}

// WithContentReader lets the push read a pushed or stored root
// .nipaexternals to check it (docs/EXTERNALS.md 4.9). Without one, a push
// whose tree holds the file fails with an internal error.
func (p *Push) WithContentReader(chunks chunkReader) *Push {
	p.content = chunks
	return p
}

// WithStorageGate refuses pushes to projects whose store is read-only.
func (p *Push) WithStorageGate(gate storageWriteGate) *Push {
	p.storage = gate
	return p
}

func (p *Push) requireWritableStorage(ctx context.Context, projectID snow.ID) error {
	if p.storage == nil {
		return nil
	}
	return p.storage.RequireWritable(ctx, projectID)
}

// DefaultPushMaxFiles bounds the files plus removed paths one push may carry.
const DefaultPushMaxFiles = 2_000_000

// reviewPushGate is the subset of the review usecase used by the push flow to
// mark reviews stale and log the push on the merge request timeline.
type reviewPushGate interface {
	NoteBranchPush(ctx context.Context, projectID, branchID, newHead, actor snow.ID, commitHash string) error
}

// hookPushGate is the subset of the webhook emitter used by the push flow.
type hookPushGate interface {
	EmitPush(ctx context.Context, event PushEvent) error
}

func NewPush(permUc permissionUsecase, branchRepo branchRepository, pushRepo pushRepository, snowNode snow.Node) *Push {
	return &Push{
		permUc:     permUc,
		branchRepo: branchRepo,
		pushRepo:   pushRepo,
		snowNode:   snowNode,
	}
}

// WithFileLocks enables the mandatory binary lock gate on this usecase.
func (p *Push) WithFileLocks(locks fileLockGate) *Push {
	p.fileLocks = locks
	return p
}

// WithMaxFiles overrides DefaultPushMaxFiles; zero or less keeps the default.
func (p *Push) WithMaxFiles(n int) *Push {
	p.maxFiles = n
	return p
}

func (p *Push) MaxFiles() int {
	if p.maxFiles > 0 {
		return p.maxFiles
	}
	return DefaultPushMaxFiles
}

// CheckTarget runs the checks that only need the push header, so a streamed
// push is refused before its file list is received. Push repeats them.
func (p *Push) CheckTarget(ctx context.Context, projectID snow.ID, branchName, message, baseCommitID string) error {
	if !p.permUc.HasProjectAccess(ctx, projectID, domain.PermissionWrite) {
		return domain.NewErrorNoPermission()
	}
	if err := p.requireWritableStorage(ctx, projectID); err != nil {
		return err
	}
	if strings.TrimSpace(message) == "" {
		return domain.NewErrorUser("commit message is required")
	}
	branch, err := p.pushBranch(ctx, projectID, branchName)
	if err != nil {
		return err
	}
	if baseCommitID != "" {
		return checkBaseCommit(branch, baseCommitID)
	}
	return nil
}

func (p *Push) pushBranch(ctx context.Context, projectID snow.ID, branchName string) (*domain.Branch, error) {
	branch, err := p.branchRepo.GetBranchByName(ctx, projectID, branchName)
	if domain.IsErrorNotFound(err) {
		return nil, domain.NewErrorNotFound(fmt.Sprintf("branch %q not found", branchName))
	}
	if err != nil {
		return nil, err
	}
	if branch.IsProtected {
		return nil, domain.NewErrorForbidden(fmt.Sprintf("branch %q is protected; push through a merge request", branchName))
	}
	return branch, nil
}

func checkBaseCommit(branch *domain.Branch, baseCommitID string) error {
	baseID, err := snow.ParseBase36(baseCommitID)
	if err != nil {
		return domain.NewErrorUser("invalid base commit id")
	}
	if branch.CommitID == nil || *branch.CommitID != baseID {
		current := ""
		if branch.CommitID != nil {
			current = branch.CommitID.Base36()
		}
		return domain.NewErrorConflict(fmt.Sprintf("branch %q has moved: expected base commit %s, current head is %s", branch.Name, baseCommitID, current))
	}
	return nil
}

// WithReviews enables the review staleness gate on this usecase.
func (p *Push) WithReviews(reviews reviewPushGate) *Push {
	p.reviews = reviews
	return p
}

// WithHooks enables webhook events on this usecase.
func (p *Push) WithHooks(hooks hookPushGate) *Push {
	p.hooks = hooks
	return p
}

// WithMetrics attaches observability metrics. Without one (the default), push
// results are not counted.
func (p *Push) WithMetrics(metrics *obs.Metrics) *Push {
	p.metrics = metrics
	return p
}

func (p *Push) Push(ctx context.Context, projectID snow.ID, branchName, baseTreeHash, message string, files []*domain.PushFile, removed []string, parent2CommitHash, baseCommitID string) (result *domain.PushResult, err error) {
	markLockableBinaries(files)
	ctx, span := obs.StartSpan(ctx, "push.apply",
		attribute.String(obs.AttrProjectID, projectID.Base36()),
		attribute.String(obs.AttrBranch, branchName),
		attribute.Int(obs.AttrPushFiles, len(files)),
		attribute.Int(obs.AttrPushRemoved, len(removed)),
		attribute.String("nipa.push.base_tree", baseTreeHash))
	defer func() {
		if result != nil {
			span.SetAttributes(
				attribute.String("nipa.push.commit", result.CommitID.Base36()),
				attribute.String("nipa.push.commit_hash", result.CommitHash.String()),
			)
		}
		obs.FinishSpan(span, err)
	}()
	defer func() {
		if err != nil {
			p.metrics.ObservePush("error")
			return
		}
		p.metrics.ObservePush("ok")
	}()
	if !p.permUc.HasProjectAccess(ctx, projectID, domain.PermissionWrite) {
		return nil, domain.NewErrorNoPermission()
	}
	if err := p.requireWritableStorage(ctx, projectID); err != nil {
		return nil, err
	}
	if strings.TrimSpace(message) == "" {
		return nil, domain.NewErrorUser("commit message is required")
	}
	if err := checkPushContent(ctx, p.permUc, projectID, files, removed, p.MaxFiles()); err != nil {
		return nil, err
	}

	branch, err := p.pushBranch(ctx, projectID, branchName)
	if err != nil {
		return nil, err
	}

	claim, ok := domain.ClaimFromContext(ctx)
	if !ok {
		return nil, domain.NewErrorNoPermission()
	}

	var headCommit *domain.Commit
	if branch.CommitID != nil {
		if headCommit, err = p.branchRepo.GetCommit(ctx, *branch.CommitID); err != nil {
			return nil, err
		}
	}

	var headFlags map[string]bool
	if headCommit != nil && (p.fileLocks != nil || p.hooks != nil) {
		flags, err := p.headBinaryPaths(ctx, headCommit, touchedPushPaths(files, removed))
		if err != nil {
			if p.fileLocks != nil {
				return nil, err
			}
			slog.Warn("scanning the head tree for the webhook payload failed", "project", projectID, "error", err)
		} else {
			headFlags = flags
		}
	}

	var lockPlan pushLockPlan
	if p.fileLocks != nil {
		lockPlan = planPushLocks(files, removed, headFlags)
		if err := p.fileLocks.EnsureLocks(ctx, projectID, branch, lockPlan.required, lockPlan.checked, claim.UserID); err != nil {
			return nil, err
		}
	}

	var parent2Commit *domain.Commit
	if parent2CommitHash != "" {
		hash, err := domain.ParseHashHex(parent2CommitHash)
		if err != nil {
			return nil, domain.NewErrorUser(fmt.Sprintf("invalid parent_2 commit hash %q", parent2CommitHash))
		}
		if parent2Commit, err = p.branchRepo.GetCommitByHash(ctx, projectID, hash); err != nil {
			if domain.IsErrorNotFound(err) {
				return nil, domain.NewErrorNotFound(fmt.Sprintf("parent_2 commit %s not found", parent2CommitHash))
			}
			return nil, err
		}
	}

	if baseCommitID != "" {
		if err := checkBaseCommit(branch, baseCommitID); err != nil {
			return nil, err
		}
	} else {
		headTreeHash, err := p.headTreeHash(ctx, headCommit)
		if err != nil {
			return nil, err
		}
		if baseTreeHash == "" {
			baseTreeHash = treehash.TreeHash(nil, nil).String()
		}
		if !strings.EqualFold(baseTreeHash, headTreeHash.String()) {
			return nil, domain.NewErrorConflict(fmt.Sprintf("branch %q has moved: expected base tree hash %s, current head is %s", branchName, baseTreeHash, headTreeHash))
		}
	}

	if err := p.checkChunkAccess(ctx, projectID, claim.UserID, files, headCommit, parent2Commit); err != nil {
		return nil, err
	}
	view, err := p.pushView(ctx, projectID, files)
	if err != nil {
		return nil, err
	}
	root, err := buildNewTree(ctx, p.branchRepo, headCommit, files, removed)
	if err != nil {
		return nil, err
	}
	if err := refuseUnportableNames(root.unportable); err != nil {
		return nil, err
	}
	content := chunkExternalsContent{chunks: p.content, branchRepo: p.branchRepo, projectID: projectID}
	externalsFile, err := checkExternals(ctx, root, files, content)
	if err != nil {
		return nil, err
	}
	req := p.toApplyRequest(ctx, projectID, branch, headCommit, parent2Commit, message, root)
	req.UserID = claim.UserID

	if err := p.pushRepo.ApplyPush(ctx, req); err != nil {
		return nil, err
	}
	if p.fileLocks != nil {
		if err := p.fileLocks.ReleaseLanded(ctx, projectID, branch, lockPlan.landed(), claim.UserID); err != nil {
			return nil, err
		}
	}
	if p.reviews != nil {
		// The commit is already stored, so a bookkeeping failure must not be
		// reported to the client as a failed push.
		if err := p.reviews.NoteBranchPush(ctx, projectID, branch.ID, req.CommitID, claim.UserID, req.CommitHash.String()); err != nil {
			slog.Warn("recording merge request push failed", "project", projectID, "branch", branchName, "error", err)
		}
	}
	if p.hooks != nil {
		// Delivery is post-commit and best effort, same as the review gate.
		if err := p.hooks.EmitPush(ctx, PushEvent{
			ProjectID:  projectID,
			Actor:      claim.UserID,
			Branch:     branch,
			Before:     headCommit,
			AfterID:    req.CommitID,
			Message:    message,
			Files:      files,
			Removed:    removed,
			HeadBinary: headFlags,
			Externals:  externalsChanges(ctx, root.externals, externalsFile, content),
		}); err != nil {
			slog.Warn("emitting webhook push event failed", "project", projectID, "branch", branchName, "error", err)
		}
	}
	return &domain.PushResult{
		CommitID:   req.CommitID,
		CommitHash: req.CommitHash,
		TreeHash:   root.Hash,
		View:       view,
	}, nil
}

// pushView describes the pusher's full, recursive, unsparse manifest view:
// its token, computed exactly as ManifestView computes it for a request
// without paths, whether it hides anything at all, and whether it hides a
// pushed path. A client that applies the push to its stored tree records the
// token with the result when that tree is provably this view of the new
// commit (localrepo.ApplyPush), so its next update or switch can ask for a
// delta without having fetched a manifest first.
//
// The read filter comes from the rule set the write check just loaded (the
// permission usecase caches it per project and user), so this costs the
// fingerprint, one SHA-256 and, for a path-restricted reader, one Allow per
// pushed file: nothing proportional to the repository.
func (p *Push) pushView(ctx context.Context, projectID snow.ID, files []*domain.PushFile) (domain.PushView, error) {
	filter, err := p.permUc.CompileFilter(ctx, projectID, domain.PermissionRead)
	if err != nil {
		return domain.PushView{}, err
	}
	view := domain.PushView{
		Token:        manifestView(filter, nil, true),
		Unrestricted: filter.Unrestricted(),
	}
	if !view.Unrestricted {
		for _, file := range files {
			if !filter.Allow(file.Path) {
				view.HidesPushed = true
				break
			}
		}
	}
	return view, nil
}

func touchedPushPaths(files []*domain.PushFile, removed []string) []string {
	seen := map[string]struct{}{}
	paths := make([]string, 0, len(files)+len(removed))
	for _, file := range files {
		if _, ok := seen[file.Path]; ok {
			continue
		}
		seen[file.Path] = struct{}{}
		paths = append(paths, file.Path)
	}
	for _, path := range removed {
		if _, ok := seen[path]; ok {
			continue
		}
		seen[path] = struct{}{}
		paths = append(paths, path)
	}
	return paths
}

// markLockableBinaries forces the binary flag on known binary asset
// extensions: the client's flag may only add, never clear, so a hostile client
// cannot dodge the lock requirement by declaring such a file as text.
func markLockableBinaries(files []*domain.PushFile) {
	for _, file := range files {
		if file != nil && chunker.IsLockablePath(file.Path) {
			file.IsBinary = true
		}
	}
}

// pushLockPlan splits the touched binary paths into paths that must be covered
// by the pusher's lock (tracked binaries being changed) and paths that only
// conflict with someone else's lock (new binary files).
type pushLockPlan struct {
	required []string
	checked  []string
}

func (p pushLockPlan) landed() []string {
	paths := make([]string, 0, len(p.required)+len(p.checked))
	paths = append(paths, p.required...)
	paths = append(paths, p.checked...)
	return paths
}

func planPushLocks(files []*domain.PushFile, removed []string, headBinary map[string]bool) pushLockPlan {
	var plan pushLockPlan
	seenRequired := map[string]struct{}{}
	seenChecked := map[string]struct{}{}
	addRequired := func(path string) {
		if _, ok := seenRequired[path]; ok {
			return
		}
		seenRequired[path] = struct{}{}
		plan.required = append(plan.required, path)
	}
	addChecked := func(path string) {
		if _, ok := seenChecked[path]; ok {
			return
		}
		seenChecked[path] = struct{}{}
		plan.checked = append(plan.checked, path)
	}
	for _, file := range files {
		oldBinary, tracked := headBinary[file.Path]
		switch {
		case !tracked:
			if file.IsBinary {
				addChecked(file.Path)
			}
		case oldBinary || file.IsBinary:
			addRequired(file.Path)
		}
	}
	for _, path := range removed {
		if oldBinary, tracked := headBinary[path]; tracked && oldBinary {
			addRequired(path)
		}
	}
	return plan
}

// headBinaryPaths reports the head-tree binary flag of the touched paths that
// are tracked there, so a tracked binary overwritten with text content (or a
// removed binary with an unknown extension) still requires a lock.
func (p *Push) headBinaryPaths(ctx context.Context, headCommit *domain.Commit, paths []string) (map[string]bool, error) {
	result := map[string]bool{}
	if headCommit == nil || len(paths) == 0 {
		return result, nil
	}
	root, err := p.branchRepo.GetTreeNode(ctx, headCommit.TreeID)
	if err != nil {
		return nil, err
	}
	pending := map[string]map[string]struct{}{}
	dirs := map[string]bool{"": true}
	for _, path := range paths {
		dir := dirOf(path)
		if pending[dir] == nil {
			pending[dir] = map[string]struct{}{}
		}
		pending[dir][baseOf(path)] = struct{}{}
		for d := dir; ; {
			dirs[d] = true
			i := strings.LastIndex(d, "/")
			if i < 0 {
				break
			}
			d = d[:i]
		}
	}
	subdirs := subdirIndex(dirs)
	type treeNodeRef struct {
		dir  string
		tree *domain.TreeNode
	}
	queue := []treeNodeRef{{dir: "", tree: root}}
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		files, err := p.branchRepo.ListFileMetaByTree(ctx, current.tree.ID)
		if err != nil {
			return nil, err
		}
		names := pending[current.dir]
		for _, file := range files {
			if _, ok := names[file.Name]; ok {
				result[joinPath(current.dir, file.Name)] = file.IsBinary
			}
		}
		for _, sub := range subdirs[current.dir] {
			child, err := p.branchRepo.GetTreeChildByName(ctx, current.tree.ID, sub)
			if domain.IsErrorNotFound(err) {
				continue
			}
			if err != nil {
				return nil, err
			}
			queue = append(queue, treeNodeRef{dir: joinPath(current.dir, sub), tree: child})
		}
	}
	return result, nil
}

func (p *Push) headTreeHash(ctx context.Context, headCommit *domain.Commit) (domain.Hash, error) {
	if headCommit == nil {
		return treehash.TreeHash(nil, nil), nil
	}
	root, err := p.branchRepo.GetTreeNode(ctx, headCommit.TreeID)
	if err != nil {
		return domain.Hash{}, err
	}
	return root.Hash, nil
}

func (p *Push) toApplyRequest(ctx context.Context, projectID snow.ID, branch *domain.Branch, headCommit, parent2Commit *domain.Commit, message string, root *pushTreeNode) ApplyPushRequest {
	var parentHashes []domain.Hash
	var parentID *snow.ID
	var parentID2 *snow.ID
	if headCommit != nil {
		parentHashes = []domain.Hash{headCommit.Hash}
		pid := branch.CommitID
		parentID = pid
		if parent2Commit != nil {
			parentHashes = append(parentHashes, parent2Commit.Hash)
			id := parent2Commit.ID
			parentID2 = &id
		}
	}
	return buildApplyRequest(p.snowNode, projectID, branch.ID, parentID, parentID2, parentHashes, message, "", root)
}

// buildApplyRequest turns a built tree into the request the push repository
// writes: one PushDir per rebuilt directory, parents first, carrying only
// what the change writes and drops. Parent hashes and the origin feed the
// commit hash; parent IDs feed the commit rows.
func buildApplyRequest(snowNode snow.Node, projectID, branchID snow.ID, parentID, parent2ID *snow.ID, parentHashes []domain.Hash, message, origin string, root *pushTreeNode) ApplyPushRequest {
	req := ApplyPushRequest{
		ProjectID:  projectID,
		BranchID:   branchID,
		CommitID:   snowNode.Generate(),
		CommitHash: treehash.CommitHashWithOrigin(root.Hash, parentHashes, message, origin),
		ParentID:   parentID,
		ParentID2:  parent2ID,
		Message:    message,
		Origin:     origin,
		IndexPaths: parentID == nil || root.changes != nil,
	}
	if parentID != nil && root.changes != nil {
		// The tree was built on the first parent's tree (push, import, a
		// merge or squash commit, a rebase's first commit), so what the build
		// changed is what the commit changes. A rebase replaces it for its
		// later commits (MergeForMergeRequest).
		req.PathChanges = root.changes.since(nil)
	}

	queue := []*pushTreeNode{root}
	for len(queue) > 0 {
		n := queue[0]
		queue = queue[1:]
		dir := PushDir{
			ID:         n.ID,
			Name:       n.Name,
			Mode:       n.Mode,
			Hash:       n.Hash,
			BaseTreeID: n.BaseTreeID,
			Removed:    n.Removed,
		}
		if n.Parent != nil {
			id := n.Parent.ID
			dir.ParentID = &id
		}
		// The built tree's rows are the request's: a push of a million files
		// holds them once.
		dir.Files = n.Files
		req.Dirs = append(req.Dirs, dir)
		queue = append(queue, n.Children...)
	}
	return req
}

// checkPushContent runs the file list checks a push and an import share.
func checkPushContent(ctx context.Context, perm permissionUsecase, projectID snow.ID, files []*domain.PushFile, removed []string, maxFiles int) error {
	if n := len(files) + len(removed); n > maxFiles {
		return tooManyPushFiles(n, maxFiles)
	}
	if err := validatePushFiles(files); err != nil {
		return err
	}
	if err := validateRemovedFiles(removed, files); err != nil {
		return err
	}
	for _, f := range files {
		if got := treehash.FileHash(f.ChunkHashes); got != f.FileHash {
			return domain.NewErrorUser(fmt.Sprintf("file hash mismatch for %q", f.Path))
		}
	}
	return ensurePathWrites(ctx, perm, projectID, files, removed)
}

func ensurePathWrites(ctx context.Context, perm permissionUsecase, projectID snow.ID, files []*domain.PushFile, removed []string) error {
	for _, file := range files {
		if !perm.HasPathAccess(ctx, projectID, file.Path, domain.PermissionWrite) {
			return domain.NewErrorNoPermission()
		}
	}
	for _, path := range removed {
		if !perm.HasPathAccess(ctx, projectID, path, domain.PermissionWrite) {
			return domain.NewErrorNoPermission()
		}
	}
	return nil
}

func tooManyPushFiles(n, limit int) error {
	return domain.NewErrorUser(fmt.Sprintf("push has %d files and removed paths, more than the server limit of %d; push in smaller parts", n, limit))
}

// TooManyFiles is the error a push over the limit gets, for callers that count
// while receiving.
func (p *Push) TooManyFiles(n int) error {
	return tooManyPushFiles(n, p.MaxFiles())
}

func validatePushFiles(files []*domain.PushFile) error {
	seen := map[string]struct{}{}
	for _, f := range files {
		if err := domain.ValidateRepoPath(f.Path); err != nil {
			return err
		}
		if _, ok := seen[f.Path]; ok {
			return domain.NewErrorUser(fmt.Sprintf("duplicate file path %q", f.Path))
		}
		seen[f.Path] = struct{}{}
		if f.SizeBytes < 0 {
			return domain.NewErrorUser(fmt.Sprintf("invalid size %d for %q", f.SizeBytes, f.Path))
		}
		if f.SizeBytes == 0 && len(f.ChunkHashes) > 0 {
			return domain.NewErrorUser(fmt.Sprintf("file %q has chunks but zero size", f.Path))
		}
		if f.SizeBytes > 0 && len(f.ChunkHashes) == 0 {
			return domain.NewErrorUser(fmt.Sprintf("file %q has no chunks", f.Path))
		}
		encoding, ok := chunker.NormalizeEncoding(f.Encoding)
		if !ok {
			return domain.NewErrorUser(fmt.Sprintf("invalid encoding %q for %q", f.Encoding, f.Path))
		}
		f.Encoding = encoding
	}
	return nil
}

func validateRemovedFiles(removed []string, files []*domain.PushFile) error {
	if len(removed) == 0 {
		return nil
	}
	changed := make(map[string]struct{}, len(files))
	for _, f := range files {
		changed[f.Path] = struct{}{}
	}
	seen := map[string]bool{}
	for _, r := range removed {
		if err := domain.ValidateRemovedRepoPath(r); err != nil {
			return err
		}
		if _, ok := changed[r]; ok {
			return domain.NewErrorUser(fmt.Sprintf("path %q is both pushed and removed", r))
		}
		if seen[r] {
			return domain.NewErrorUser(fmt.Sprintf("duplicate removed path %q", r))
		}
		seen[r] = true
	}
	return nil
}

// pushTreeNode is a directory the change rebuilds. Its entries are the base
// entries it carries over (keptFiles, keptDirs: the hash needs them, the
// request does not), the files the change writes (Files) and the rebuilt
// sub-directories that still hold something (Children); Removed are the base
// entries it drops.
type pushTreeNode struct {
	ID     int64
	Parent *pushTreeNode
	Hash   domain.Hash
	Name   string
	Mode   int
	// BaseTreeID is the stored tree the directory is rebuilt from, zero when
	// the base tree has no such directory.
	BaseTreeID int64
	// Files are in name order; buildApplyRequest hands the slice on as the
	// request's PushDir.Files.
	Files     []PushFileRow
	Children  []*pushTreeNode
	Removed   []string
	keptFiles []treehash.FileEntry
	keptDirs  []treehash.TreeEntry
	// changes is what the build changed against its base tree; only the root
	// carries it.
	changes *treeChanges
	// externals is what the build saw of the root .nipaexternals; only the
	// root carries it.
	externals externalsRoot
	// unportable are the new names Windows cannot store; only the root
	// carries it.
	unportable []string
}

// empty reports whether the directory ends up without entries (a push does
// not store such a directory below the root).
func (n *pushTreeNode) empty() bool {
	return len(n.Files) == 0 && len(n.Children) == 0 && len(n.keptFiles) == 0 && len(n.keptDirs) == 0
}

func buildNewTree(ctx context.Context, branchRepo branchRepository, headCommit *domain.Commit, files []*domain.PushFile, removed []string) (*pushTreeNode, error) {
	b := &treeBuilder{
		branchRepo:  branchRepo,
		changed:     map[string][]*domain.PushFile{},
		removed:     map[string]map[string]bool{},
		rebuildDirs: map[string]bool{},
	}
	if headCommit != nil {
		// A tree without a base is a root commit's, which has no path change
		// rows: nothing is recorded for its files.
		b.changes = newTreeChanges()
		root, err := branchRepo.GetTreeNode(ctx, headCommit.TreeID)
		if err != nil {
			return nil, err
		}
		b.baseRoot = root
	}

	addAncestors := func(dirPath string) {
		for d := dirPath; ; {
			b.rebuildDirs[d] = true
			i := strings.LastIndex(d, "/")
			if i < 0 {
				break
			}
			d = d[:i]
		}
	}
	for _, f := range files {
		d := dirOf(f.Path)
		b.changed[d] = append(b.changed[d], f)
		addAncestors(d)
	}
	for _, r := range removed {
		d := dirOf(r)
		if b.removed[d] == nil {
			b.removed[d] = map[string]bool{}
		}
		b.removed[d][baseOf(r)] = true
		addAncestors(d)
	}
	b.rebuildDirs[""] = true
	b.subdirs = subdirIndex(b.rebuildDirs)

	root, err := b.build(ctx, "", b.baseRoot)
	if err != nil {
		return nil, err
	}
	if len(b.clashes) > 0 {
		return nil, newTreeClashError(b.clashes)
	}
	if len(b.collisions) > 0 {
		return nil, newNameCollisionError(b.collisions)
	}
	b.finalize(ctx, root)
	root.changes = b.changes
	root.externals = b.externals
	root.unportable = b.unportable
	return root, nil
}

// treeClash is a name a built directory would hold twice: as a file and as a
// subdirectory. No working copy can hold such a tree, so a clone or update of
// the commit fails for everyone.
type treeClash struct {
	// path is the clashing name with its directory.
	path string
	// filePushed is set when the file comes from the change being applied,
	// not from the base tree.
	filePushed bool
	// dirInBase is set when the directory exists in the base tree and the
	// change leaves content in it.
	dirInBase bool
}

func (c treeClash) describe() string {
	switch {
	case c.filePushed && c.dirInBase:
		return fmt.Sprintf("%q is written as a file, but the folder %q still holds files that are not deleted", c.path, c.path)
	case c.filePushed:
		return fmt.Sprintf("%q is written as a file and files are written below it", c.path)
	case c.dirInBase:
		return fmt.Sprintf("%q already is a file and a folder in the base commit", c.path)
	default:
		return fmt.Sprintf("files are written below %q, but %q is a file that is not deleted", c.path, c.path)
	}
}

// treeClashLimit caps the clashes an error message spells out.
const treeClashLimit = 20

// treeClashError is the cause of the user error buildNewTree returns for a
// change that would store a name as a file and as a directory; callers that
// did not get the change from a user's push (a merge) reword it.
type treeClashError struct {
	clashes []treeClash
}

func (e *treeClashError) Error() string {
	shown := e.clashes
	suffix := ""
	if len(shown) > treeClashLimit {
		shown = shown[:treeClashLimit]
		suffix = fmt.Sprintf(" (+%d more)", len(e.clashes)-treeClashLimit)
	}
	parts := make([]string, 0, len(shown))
	for _, c := range shown {
		parts = append(parts, c.describe())
	}
	return strings.Join(parts, "; ") + suffix
}

func (e *treeClashError) paths() []string {
	paths := make([]string, 0, len(e.clashes))
	for _, c := range e.clashes {
		paths = append(paths, c.path)
	}
	return paths
}

// newTreeClashError is the refusal of a change that would make a path both a
// file and a folder. The change is refused as a whole rather than repaired:
// dropping the folder's content would delete files nobody asked to delete,
// and dropping the file would lose what was pushed.
func newTreeClashError(clashes []treeClash) error {
	sort.Slice(clashes, func(i, j int) bool { return clashes[i].path < clashes[j].path })
	cause := &treeClashError{clashes: clashes}
	err := domain.NewErrorUser("a path cannot be both a file and a folder: " + cause.Error() +
		". Delete what the path was in the same push: stage the deletions too (nipa add <path>, or nipa add . for everything) and push again")
	err.Cause = cause
	return err
}

// mergeTreeClash rewords a tree clash for a server-side merge, where the two
// branches disagree on what a path is: a conflict the user resolves in a
// working copy. A name collision (two names that differ only by letter case
// or Unicode composition) becomes a plain user error. Other errors pass
// through.
func mergeTreeClash(err error, prefix string) error {
	if prefix != "" {
		prefix += ": "
	}
	var collision *nameCollisionError
	if errors.As(err, &collision) {
		return domain.NewErrorUser(fmt.Sprintf("%scannot merge: %s: %s. The merged folder would hold both names; rename or delete one of them on its branch and merge again", prefix, domain.NameCollisionMessage, collision.Error()))
	}
	var clash *treeClashError
	if !errors.As(err, &clash) {
		return err
	}
	paths := clash.paths()
	suffix := ""
	if len(paths) > mergeConflictLimit {
		suffix = fmt.Sprintf(" (+%d more)", len(paths)-mergeConflictLimit)
		paths = paths[:mergeConflictLimit]
	}
	return domain.NewErrorConflict(fmt.Sprintf("%smerge conflicts in %s%s: one branch has the path as a file, the other as a folder; merge the target into the source branch in a working copy, keep one of the two and push", prefix, strings.Join(paths, ", "), suffix))
}

type treeBuilder struct {
	branchRepo  branchRepository
	baseRoot    *domain.TreeNode
	changed     map[string][]*domain.PushFile
	removed     map[string]map[string]bool
	rebuildDirs map[string]bool
	subdirs     map[string][]string
	nextID      int64
	// clashes collects the names that would be a file and a directory at
	// once; a tree with any is never returned.
	clashes []treeClash
	// collisions collects the paths of each group of names in one directory
	// that differ only by letter case or Unicode composition, one of them
	// new; a tree with any is never returned.
	collisions [][]string
	// unportable collects the paths of the new names Windows cannot store.
	// Only a push refuses them: a merge or a git import brings names that
	// are stored already.
	unportable []string
	// changes records the base and built state of every file the change
	// touches and every directory it rebuilds: the path change index rows
	// come from it without another tree read. It is nil without a base tree.
	changes *treeChanges
	// externals records the root .nipaexternals of the base listing and of
	// the change, noted while the root is rebuilt (every build rebuilds it).
	externals externalsRoot
}

// build rebuilds one directory from its base listing (one read of the
// stored listing, no chunk lists): the base entries the change does not touch
// are carried over without being copied into the request, so the work per
// directory is one pass over the listing plus the change itself.
func (b *treeBuilder) build(ctx context.Context, dirPath string, baseNode *domain.TreeNode) (*pushTreeNode, error) {
	node := b.alloc(nodeName(dirPath))

	var base []domain.TreeEntry
	if baseNode != nil {
		node.BaseTreeID = baseNode.ID
		var err error
		if base, err = b.branchRepo.ListTreeEntries(ctx, baseNode.ID); err != nil {
			return nil, err
		}
	}
	find := func(name string) *domain.TreeEntry {
		i, ok := sort.Find(len(base), func(i int) int { return strings.Compare(name, base[i].Name) })
		if !ok {
			return nil
		}
		return &base[i]
	}

	// A name pushed twice (validated pushes never do) keeps the last file.
	changed := b.changed[dirPath]
	index := make(map[string]int, len(changed))
	for _, pf := range changed {
		name := baseOf(pf.Path)
		row := PushFileRow{
			Name:        name,
			Mode:        pf.Mode,
			SizeBytes:   pf.SizeBytes,
			IsBinary:    pf.IsBinary,
			Encoding:    pf.Encoding,
			Hash:        pf.FileHash,
			ChunkHashes: pf.ChunkHashes,
		}
		if i, ok := index[name]; ok {
			node.Files[i] = row
			continue
		}
		index[name] = len(node.Files)
		node.Files = append(node.Files, row)
	}
	sort.Slice(node.Files, func(i, j int) bool { return node.Files[i].Name < node.Files[j].Name })
	pushed := make(map[string]*PushFileRow, len(node.Files))
	for i := range node.Files {
		pushed[node.Files[i].Name] = &node.Files[i]
	}
	removedSet := b.removed[dirPath]
	b.recordFileChanges(dirPath, find, pushed, removedSet)
	if dirPath == "" {
		b.externals = noteRootExternals(find, pushed, removedSet)
	}

	// The rebuilt sub-directories first: whether one still holds something
	// decides what happens to a base entry of its name.
	var children map[string]bool
	for i, sub := range b.subdirs[dirPath] {
		// The names are sorted. Validated paths never name a directory
		// twice; a caller that skips validation must not get such a tree
		// either.
		if i > 0 && b.subdirs[dirPath][i-1] == sub {
			return nil, domain.NewErrorInternalServer(fmt.Sprintf("directory %q is built twice", joinPath(dirPath, sub)))
		}
		var childBase *domain.TreeNode
		if e := find(sub); e != nil && e.IsDir {
			childBase = &domain.TreeNode{ID: e.ID, Hash: e.Hash, Name: e.Name, Mode: e.Mode}
		}
		child, err := b.build(ctx, joinPath(dirPath, sub), childBase)
		if err != nil {
			return nil, err
		}
		kept := !child.empty()
		if b.changes != nil {
			b.changes.dirs[joinPath(dirPath, sub)] = [2]bool{childBase != nil && childBase.Hash != emptyTreeHash, kept}
		}
		if !kept {
			// An emptied directory is not stored: the base entry goes, unless
			// a pushed file takes the name.
			if childBase != nil && pushed[sub] == nil {
				node.Removed = append(node.Removed, sub)
			}
			continue
		}
		// The one place a directory's files and subdirectories meet: a name
		// in both is refused here, whichever write path asked for the tree.
		if _, clash := pushed[sub]; clash {
			b.noteClash(dirPath, sub, childBase != nil)
		}
		if children == nil {
			children = map[string]bool{}
		}
		children[sub] = true
		child.Parent = node
		node.Children = append(node.Children, child)
	}

	// Then the base entries: carried over unless the change writes, removes
	// or rebuilds their name. Only these are copied, as hash input.
	if len(base) > 0 {
		dirs := 0
		for i := range base {
			if base[i].IsDir {
				dirs++
			}
		}
		node.keptFiles = make([]treehash.FileEntry, 0, len(base)-dirs)
		node.keptDirs = make([]treehash.TreeEntry, 0, dirs)
	}
	var replaced map[string]bool
	for i := range base {
		e := &base[i]
		name := e.Name
		if e.IsDir {
			if b.rebuildDirs[joinPath(dirPath, name)] {
				continue // rebuilt above
			}
			if _, ok := pushed[name]; ok {
				// The pushed file replaces the entry; a directory with
				// content cannot be replaced by a file in passing.
				if e.Hash != emptyTreeHash {
					b.noteClash(dirPath, name, true)
				}
				continue
			}
			if e.Hash == emptyTreeHash {
				node.Removed = append(node.Removed, name)
				continue
			}
			node.keptDirs = append(node.keptDirs, treehash.TreeEntry{Name: name, Hash: e.Hash})
			continue
		}
		if _, ok := pushed[name]; ok {
			if replaced == nil {
				replaced = map[string]bool{}
			}
			replaced[name] = true
			continue
		}
		if removedSet[name] {
			if !children[name] {
				node.Removed = append(node.Removed, name)
			}
			continue
		}
		if children[name] {
			b.noteClash(dirPath, name, false)
			continue
		}
		node.keptFiles = append(node.keptFiles, treehash.FileEntry{Name: name, Hash: e.Hash, Mode: e.Mode})
	}
	b.noteDamagedBase(dirPath, node)
	sort.Strings(node.Removed)
	b.noteNameCollisions(dirPath, node, find, replaced)
	return node, nil
}

// noteDamagedBase records a name the rebuilt directory would carry over both
// as a file and as a sub-directory: a base tree stored before the clash
// check. The change is refused until it deletes one of them. Both lists are
// in name order, so this is one merge pass.
func (b *treeBuilder) noteDamagedBase(dirPath string, node *pushTreeNode) {
	files, dirs := node.keptFiles, node.keptDirs
	for len(files) > 0 && len(dirs) > 0 {
		switch {
		case files[0].Name < dirs[0].Name:
			files = files[1:]
		case files[0].Name > dirs[0].Name:
			dirs = dirs[1:]
		default:
			b.noteClash(dirPath, dirs[0].Name, true)
			files, dirs = files[1:], dirs[1:]
		}
	}
}

// noteNameCollisions records the entries of one rebuilt directory whose
// names differ only by letter case or Unicode composition
// (domain.NameFoldKey) when one of them is new: a name the base directory
// did not hold. A collision stored before the rule existed therefore does
// not block an unrelated change in its directory, and deleting one side
// repairs it, but nothing can add a colliding name. A directory that gains
// no new name costs nothing; one that does costs a key per entry, all of
// them already in memory. The new names Windows cannot store are recorded on
// the way.
func (b *treeBuilder) noteNameCollisions(dirPath string, node *pushTreeNode, find func(string) *domain.TreeEntry, replaced map[string]bool) {
	var fresh []string
	for _, f := range node.Files {
		if e := find(f.Name); (e != nil && e.IsDir) || replaced[f.Name] {
			continue
		}
		fresh = append(fresh, f.Name)
	}
	for _, child := range node.Children {
		if e := find(child.Name); e != nil && e.IsDir {
			continue
		}
		fresh = append(fresh, child.Name)
	}
	if len(fresh) == 0 {
		return
	}
	for _, name := range fresh {
		if domain.UnportableReason(name) != "" {
			b.unportable = append(b.unportable, joinPath(dirPath, name))
		}
	}
	byKey := make(map[string][]string, len(node.Files)+len(node.keptFiles)+len(node.Children)+len(node.keptDirs))
	seen := make(map[string]bool, len(node.Files)+len(node.keptFiles))
	add := func(name string) {
		if seen[name] {
			// A name that is a file and a folder is the clash above.
			return
		}
		seen[name] = true
		key := domain.NameFoldKey(name)
		byKey[key] = append(byKey[key], name)
	}
	for _, f := range node.Files {
		add(f.Name)
	}
	for _, f := range node.keptFiles {
		add(f.Name)
	}
	for _, child := range node.Children {
		add(child.Name)
	}
	for _, kept := range node.keptDirs {
		add(kept.Name)
	}
	reported := map[string]bool{}
	for _, name := range fresh {
		key := domain.NameFoldKey(name)
		group := byKey[key]
		if len(group) < 2 || reported[key] {
			continue
		}
		reported[key] = true
		paths := make([]string, 0, len(group))
		for _, n := range group {
			paths = append(paths, joinPath(dirPath, n))
		}
		sort.Strings(paths)
		b.collisions = append(b.collisions, paths)
	}
}

// nameCollisionError is the cause of the user error buildNewTree returns for
// a change that would put two names differing only by letter case or Unicode
// composition into one directory: each entry lists the colliding paths.
type nameCollisionError struct {
	collisions [][]string
}

func (e *nameCollisionError) Error() string {
	shown := e.collisions
	suffix := ""
	if len(shown) > treeClashLimit {
		shown = shown[:treeClashLimit]
		suffix = fmt.Sprintf(" (+%d more)", len(e.collisions)-treeClashLimit)
	}
	parts := make([]string, 0, len(shown))
	for _, paths := range shown {
		parts = append(parts, domain.DescribeNameCollision(paths))
	}
	return strings.Join(parts, "; ") + suffix
}

// newNameCollisionError is the refusal of a change that adds a name colliding
// with another entry of its directory.
func newNameCollisionError(collisions [][]string) error {
	sort.Slice(collisions, func(i, j int) bool { return collisions[i][0] < collisions[j][0] })
	cause := &nameCollisionError{collisions: collisions}
	err := domain.NewErrorUser(domain.NameCollisionMessage + ": " + cause.Error() +
		". Rename or delete one of them (a rename that only changes case deletes the old name in the same push) and push again")
	err.Cause = cause
	return err
}

// refuseUnportableNames is the refusal of a push that adds names Windows
// cannot store: one of them keeps the whole tree from being checked out there.
func refuseUnportableNames(paths []string) error {
	if len(paths) == 0 {
		return nil
	}
	sort.Strings(paths)
	suffix := ""
	if len(paths) > treeClashLimit {
		suffix = fmt.Sprintf(" (+%d more)", len(paths)-treeClashLimit)
		paths = paths[:treeClashLimit]
	}
	parts := make([]string, 0, len(paths))
	for _, p := range paths {
		parts = append(parts, domain.DescribeUnportableName(p))
	}
	return domain.NewErrorUser(domain.UnportableNameMessage + ": " + strings.Join(parts, "; ") + suffix + ". Rename them and push again")
}

// recordFileChanges records the base and built state of the files of one
// rebuilt directory that the change pushes or removes.
func (b *treeBuilder) recordFileChanges(dirPath string, find func(string) *domain.TreeEntry, pushed map[string]*PushFileRow, removed map[string]bool) {
	if b.changes == nil || (len(pushed) == 0 && len(removed) == 0) {
		return
	}
	baseState := func(name string) fileState {
		e := find(name)
		if e == nil || e.IsDir {
			return fileState{}
		}
		return fileState{present: true, hash: e.Hash, class: domain.ClassifyStoredMode(e.Mode)}
	}
	for name, pf := range pushed {
		built := fileState{present: true, hash: pf.Hash, class: domain.ClassifyStoredMode(pf.Mode)}
		b.changes.files[joinPath(dirPath, name)] = [2]fileState{baseState(name), built}
	}
	for name := range removed {
		if _, ok := pushed[name]; ok {
			continue
		}
		b.changes.files[joinPath(dirPath, name)] = [2]fileState{baseState(name), {}}
	}
}

func (b *treeBuilder) noteClash(dirPath, name string, dirInBase bool) {
	clash := treeClash{path: joinPath(dirPath, name), dirInBase: dirInBase}
	for _, pf := range b.changed[dirPath] {
		if baseOf(pf.Path) == name {
			clash.filePushed = true
			break
		}
	}
	b.clashes = append(b.clashes, clash)
}

// emptyTreeHash is the hash of a directory with no files and no
// subdirectories. Pushes do not store such directories.
var emptyTreeHash = treehash.TreeHash(nil, nil)

func (b *treeBuilder) alloc(name string) *pushTreeNode {
	b.nextID++
	return &pushTreeNode{
		ID:   b.nextID,
		Name: name,
		Mode: 0o444,
	}
}

func (b *treeBuilder) finalize(ctx context.Context, node *pushTreeNode) domain.Hash {
	// Both halves are in name order (the base listing's, the sorted pushed
	// files and children), so merging them keeps TreeHash from sorting a
	// copy of a wide directory.
	files := node.keptFiles
	if len(node.Files) > 0 {
		files = make([]treehash.FileEntry, 0, len(node.keptFiles)+len(node.Files))
		kept := node.keptFiles
		for _, f := range node.Files {
			for len(kept) > 0 && kept[0].Name < f.Name {
				files = append(files, kept[0])
				kept = kept[1:]
			}
			files = append(files, treehash.FileEntry{Name: f.Name, Mode: f.Mode, Hash: f.Hash})
		}
		files = append(files, kept...)
	}
	trees := node.keptDirs
	if len(node.Children) > 0 {
		trees = make([]treehash.TreeEntry, 0, len(node.keptDirs)+len(node.Children))
		kept := node.keptDirs
		for _, c := range node.Children {
			hash := b.finalize(ctx, c)
			for len(kept) > 0 && kept[0].Name < c.Name {
				trees = append(trees, kept[0])
				kept = kept[1:]
			}
			trees = append(trees, treehash.TreeEntry{Name: c.Name, Hash: hash})
		}
		trees = append(trees, kept...)
	}
	node.Hash = treehash.TreeHash(files, trees)
	return node.Hash
}

func dirOf(p string) string {
	i := strings.LastIndex(p, "/")
	if i < 0 {
		return ""
	}
	return p[:i]
}

func baseOf(p string) string {
	i := strings.LastIndex(p, "/")
	if i < 0 {
		return p
	}
	return p[i+1:]
}

func nodeName(dirPath string) string {
	if dirPath == "" {
		return "root"
	}
	return baseOf(dirPath)
}

func joinPath(dirPath, name string) string {
	if dirPath == "" {
		return name
	}
	return dirPath + "/" + name
}

// subdirIndex maps every directory to the sorted names of its immediate
// subdirectories in dirs.
func subdirIndex(dirs map[string]bool) map[string][]string {
	index := map[string][]string{}
	for d := range dirs {
		if d == "" {
			continue
		}
		parent := ""
		if i := strings.LastIndex(d, "/"); i >= 0 {
			parent = d[:i]
		}
		index[parent] = append(index[parent], baseOf(d))
	}
	for _, names := range index {
		sort.Strings(names)
	}
	return index
}
