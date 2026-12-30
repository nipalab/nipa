package usecase

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/nipalab/nipa/internal/chunker"
	"github.com/nipalab/nipa/internal/client/domain"
	serverDomain "github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/merge"
	"github.com/nipalab/nipa/internal/treedelta"
)

type mergeClient interface {
	Connect(ctx context.Context, host string) error
	GetBranchByName(ctx context.Context, org, project, name string) (*serverDomain.Branch, error)
	GetTreeNodeManifest(ctx context.Context, org, project, branch string, paths []string) (*serverDomain.TreeNode, error)
	DownloadChunks(ctx context.Context, scope domain.ChunkScope, hashes []serverDomain.Hash, onChunk func(h serverDomain.Hash, data []byte) error) error
	GetMergeBase(ctx context.Context, org, project string, target, source domain.MergeRef) (*domain.MergeBaseInfo, error)
	MergeFastForward(ctx context.Context, org, project, target, source, sourceCommitID string) (*serverDomain.Branch, error)
}

type mergeLocalRepo interface {
	Init(target string) error
	LoadConfig() (*domain.Config, error)
	Snapshot() (*domain.Snapshot, error)
	ListStaged() ([]string, error)
	SaveTree(root *serverDomain.TreeNode) error
	SaveCommit(commitID, commitHash string) error
	SaveMergeState(state *domain.MergeState) error
	LoadMergeState() (*domain.MergeState, error)
	ClearMergeState() error
	ClearStaged() error
	StageAdd(path string) error
	MissingChunks(hashes []serverDomain.Hash) ([]serverDomain.Hash, error)
	StoreChunks(chunks []*serverDomain.ChunkData) error
	OpenChunk(hash serverDomain.Hash) (io.ReadCloser, error)
	LoadChunk(hash serverDomain.Hash) ([]byte, error)
	SaveStatEntries(entries map[string]domain.StatEntry) error
}

type MergeOptions struct {
	Abort   bool
	FFOnly  bool
	NoFF    bool
	DryRun  bool
	Message string
}

type Outcome struct {
	UpToDate       bool
	FastForwarded  bool
	MergeCommitted bool
	Conflicts      []string
	Plan           *domain.Plan
}

type Merge struct {
	auth      *Auth
	client    mergeClient
	localRepo mergeLocalRepo
	push      *Push
}

func NewMerge(auth *Auth, client mergeClient, localRepo mergeLocalRepo, push *Push) *Merge {
	return &Merge{
		auth:      auth,
		client:    client,
		localRepo: localRepo,
		push:      push,
	}
}

func (m *Merge) Run(ctx context.Context, root, sourceBranch string, opts MergeOptions, progress ...DownloadProgress) (*Outcome, error) {
	if err := m.localRepo.Init(root); err != nil {
		return nil, err
	}
	unlock, err := lockShared(m.localRepo)
	if err != nil {
		return nil, err
	}
	defer unlock()
	cfg, err := m.localRepo.LoadConfig()
	if err != nil {
		return nil, err
	}
	if cfg.Head != nil {
		return nil, domain.NewUserError("cannot merge while HEAD is detached at "+cfg.Head.Describe()).
			WithHint("switch to a branch first", "nipa switch <branch>")
	}
	nipaUrl, err := domain.ParseNipaUrl(cfg.Url)
	if err != nil {
		return nil, err
	}
	if err := refusePartialCheckout(cfg, nipaUrl, "merging"); err != nil {
		return nil, err
	}
	if opts.DryRun && opts.Abort {
		return nil, domain.NewUserError("--dry-run cannot be combined with --abort")
	}

	if opts.Abort {
		return m.abort(ctx, root, nipaUrl, cfg.Branch, progress...)
	}
	if strings.TrimSpace(sourceBranch) == "" {
		return nil, domain.NewUserError("a source branch is required to merge")
	}
	if opts.FFOnly && opts.NoFF {
		return nil, domain.NewUserError("--ff-only and --no-ff are mutually exclusive")
	}

	if err := m.client.Connect(ctx, nipaUrl.Origin); err != nil {
		return nil, err
	}
	if err := m.auth.MakeSureLoggedIn(ctx, nipaUrl.Host); err != nil {
		return nil, err
	}

	if err := refuseShelfPending(m.localRepo); err != nil {
		return nil, err
	}
	pending, err := m.localRepo.LoadMergeState()
	if err != nil {
		return nil, err
	}
	if pending != nil {
		return nil, domain.NewUserError("a merge is already in progress; resolve the conflicts and push, or run nipa merge --abort").
			WithHint("resolve the conflicts and push to complete the merge, or abort it", "nipa merge --abort")
	}

	staged, err := m.localRepo.ListStaged()
	if err != nil {
		return nil, err
	}
	if len(staged) > 0 {
		return nil, domain.NewUserError("cannot merge with staged changes; push or reset them first")
	}

	info, err := m.client.GetMergeBase(ctx, nipaUrl.Org, nipaUrl.Project,
		domain.MergeRef{Branch: cfg.Branch}, domain.MergeRef{Branch: sourceBranch})
	if err != nil {
		return nil, err
	}
	if info.SourceCommitID == "" {
		return nil, domain.NewUserError(fmt.Sprintf("branch %q has no commits to merge", sourceBranch))
	}
	if info.MergeBaseCommitID == info.SourceCommitID {
		outcome := &Outcome{UpToDate: true}
		if opts.DryRun {
			outcome.Plan = &domain.Plan{Kind: "merge", UpToDate: true}
		}
		return outcome, nil
	}

	ffPossible := info.MergeBaseCommitID == info.TargetCommitID
	if opts.FFOnly && !ffPossible {
		return nil, domain.NewUserError("cannot fast-forward; the target branch has moved since the branches diverged")
	}
	if ffPossible && !opts.NoFF {
		if opts.DryRun {
			return m.planFastForward(ctx, nipaUrl, cfg.Branch, sourceBranch)
		}
		return m.fastForward(ctx, root, nipaUrl, cfg.Branch, sourceBranch, info, progress...)
	}

	return m.trueMerge(ctx, root, nipaUrl, cfg.Branch, sourceBranch, info, opts)
}

func (m *Merge) planFastForward(ctx context.Context, url *domain.NipaUrl, targetBranch, sourceBranch string) (*Outcome, error) {
	targetTree, err := m.client.GetTreeNodeManifest(ctx, url.Org, url.Project, targetBranch, nil)
	if err != nil {
		return nil, err
	}
	sourceTree, err := m.client.GetTreeNodeManifest(ctx, url.Org, url.Project, sourceBranch, nil)
	if err != nil {
		return nil, err
	}
	plan := &domain.Plan{
		Kind:         "merge",
		FastForward:  true,
		SourceBranch: sourceBranch,
		Changes:      planChanges(merge.Flatten(targetTree), merge.Flatten(sourceTree)),
	}
	return &Outcome{Plan: plan}, nil
}

func (m *Merge) fastForward(ctx context.Context, root string, url *domain.NipaUrl, targetBranch, sourceBranch string, info *domain.MergeBaseInfo, progress ...DownloadProgress) (*Outcome, error) {
	// Local changes in the way are found before the branch moves on the
	// server, which nothing here could take back.
	targetTree, view, err := m.headManifest(ctx, url, info.SourceCommitID, sourceBranch)
	if err != nil {
		return nil, err
	}
	scope := domain.ChunkScope{Org: url.Org, Project: url.Project, CommitIDs: commitIDs(info.SourceCommitID)}
	opts := syncOptions{keepLocalChanges: true, noForce: true, checkOnly: true}
	if err := syncWorkingCopyOpts(ctx, m.client, m.localRepo, root, targetTree, scope, opts, progress...); err != nil {
		return nil, err
	}
	branch, err := m.client.MergeFastForward(ctx, url.Org, url.Project, targetBranch, sourceBranch, info.SourceCommitID)
	if err != nil {
		return nil, err
	}
	commitID, commitHash := commitIDString(branch), info.SourceCommitHash
	if commitID != info.SourceCommitID {
		// An older server moved the branch to a source head pushed since the
		// merge base was read, whose hash is not known here.
		commitHash = ""
		if targetTree, view, err = m.headManifest(ctx, url, commitID, targetBranch); err != nil {
			return nil, err
		}
		scope.CommitIDs = commitIDs(commitID)
	}
	opts.checkOnly = false
	if err := syncWorkingCopyOpts(ctx, m.client, m.localRepo, root, targetTree, scope, opts, progress...); err != nil {
		return nil, err
	}
	if err := m.saveFastForwardTree(targetTree, commitID, view); err != nil {
		return nil, err
	}
	if err := m.localRepo.SaveCommit(commitID, commitHash); err != nil {
		return nil, err
	}
	return &Outcome{FastForwarded: true}, nil
}

// headManifest fetches the manifest of a branch head, asked by its commit like
// a clone: the tree is then recorded as that commit's full manifest with its
// view token, so the next update or switch can ask for a delta against it.
func (m *Merge) headManifest(ctx context.Context, url *domain.NipaUrl, commitID, branch string) (*serverDomain.TreeNode, []byte, error) {
	target := treedelta.Target{CommitID: commitID}
	if commitID == "" {
		target.Branch = branch
	}
	return fetchManifest(ctx, m.client, url.Org, url.Project, target, nil, func() (*serverDomain.TreeNode, error) {
		return m.client.GetTreeNodeManifest(ctx, url.Org, url.Project, branch, nil)
	})
}

// saveFastForwardTree saves the fast-forwarded head's manifest, recorded as
// that commit's tree (fetched without a sparse set) when the repository keeps
// the record.
func (m *Merge) saveFastForwardTree(tree *serverDomain.TreeNode, commitID string, view []byte) error {
	if saver, ok := m.localRepo.(syncedTreeSaver); ok {
		return saveSyncedTree(saver, tree, commitID, nil, view)
	}
	return m.localRepo.SaveTree(tree)
}

func (m *Merge) trueMerge(ctx context.Context, root string, url *domain.NipaUrl, targetBranch, sourceBranch string, info *domain.MergeBaseInfo, opts MergeOptions) (*Outcome, error) {
	base := merge.Flatten(info.MergeBaseTree)
	targetTree, err := m.client.GetTreeNodeManifest(ctx, url.Org, url.Project, targetBranch, nil)
	if err != nil {
		return nil, err
	}
	sourceTree, err := m.client.GetTreeNodeManifest(ctx, url.Org, url.Project, sourceBranch, nil)
	if err != nil {
		return nil, err
	}
	ours := merge.Flatten(targetTree)
	theirs := merge.Flatten(sourceTree)
	res := merge.ThreeWay(base, ours, theirs)

	snapshot, err := m.localRepo.Snapshot()
	if err != nil {
		return nil, err
	}
	baseByPath := make(map[string]domain.SnapshotFile, len(snapshot.Files))
	for _, f := range snapshot.Files {
		baseByPath[f.Path] = f
	}

	scope := domain.ChunkScope{
		Org:       url.Org,
		Project:   url.Project,
		CommitIDs: commitIDs(info.TargetCommitID, info.SourceCommitID, info.MergeBaseCommitID),
	}
	if opts.DryRun {
		applied, err := applyThreeWay(ctx, m.client, m.localRepo, root, ours, baseByPath, res, scope, false)
		if err != nil {
			return nil, err
		}
		plan := &domain.Plan{
			Kind:         "merge",
			SourceBranch: sourceBranch,
			Conflicts:    applied.Conflicted,
			Changes:      planChanges(ours, applied.Files),
		}
		return &Outcome{Conflicts: applied.Conflicted, Plan: plan}, nil
	}
	guard := newThreeWayGuard(root, baseByPath)
	guard.add(res)
	if err := guard.check(ctx, m.localRepo, nil); err != nil {
		return nil, err
	}
	applied, err := applyThreeWay(ctx, m.client, m.localRepo, root, ours, baseByPath, res, scope, true)
	if err != nil {
		return nil, err
	}

	outcome := &Outcome{Conflicts: applied.Conflicted}
	state := &domain.MergeState{
		SourceBranch:     sourceBranch,
		SourceCommitID:   info.SourceCommitID,
		SourceCommitHash: info.SourceCommitHash,
		BaseCommitID:     info.MergeBaseCommitID,
		BaseTreeHash:     baseTreeHash(info),
		TargetTreeHash:   targetTree.Hash.String(),
		TargetCommitID:   info.TargetCommitID,
		Conflicts:        applied.Conflicted,
	}
	if len(applied.Conflicted) > 0 {
		state.ConflictKinds = applied.Kinds
		state.ConflictBinary = applied.Binary
		if err := m.localRepo.SaveTree(treeFromFiles(applied.Files)); err != nil {
			return nil, err
		}
		if err := m.localRepo.SaveMergeState(state); err != nil {
			return nil, err
		}
		return outcome, nil
	}
	if len(applied.Staged) == 0 {
		// Both sides made the same change: the merge result is already the
		// current branch's tree. Do not save merge state or push an empty commit.
		outcome.UpToDate = true
		return outcome, nil
	}

	if err := m.localRepo.SaveMergeState(state); err != nil {
		return nil, err
	}
	msg := opts.Message
	if strings.TrimSpace(msg) == "" {
		msg = fmt.Sprintf("Merge branch '%s' into '%s'", sourceBranch, targetBranch)
	}
	if err := m.push.Run(ctx, root, msg); err != nil {
		return nil, err
	}
	outcome.MergeCommitted = true
	return outcome, nil
}

func (m *Merge) abort(ctx context.Context, root string, url *domain.NipaUrl, branch string, progress ...DownloadProgress) (*Outcome, error) {
	pending, err := m.localRepo.LoadMergeState()
	if err != nil {
		return nil, err
	}
	if pending == nil {
		return nil, domain.NewUserError("no merge in progress to abort")
	}
	if err := m.client.Connect(ctx, url.Origin); err != nil {
		return nil, err
	}
	if err := m.auth.MakeSureLoggedIn(ctx, url.Host); err != nil {
		return nil, err
	}
	head, err := m.client.GetBranchByName(ctx, url.Org, url.Project, branch)
	if err != nil {
		return nil, err
	}
	scope := domain.ChunkScope{
		Org:       url.Org,
		Project:   url.Project,
		CommitIDs: commitIDs(commitIDString(head)),
	}
	targetTree, err := m.client.GetTreeNodeManifest(ctx, url.Org, url.Project, branch, nil)
	if err != nil {
		return nil, err
	}
	if err := syncWorkingCopy(ctx, m.client, m.localRepo, root, targetTree, scope, progress...); err != nil {
		return nil, err
	}
	if err := m.localRepo.SaveTree(targetTree); err != nil {
		return nil, err
	}
	if err := m.localRepo.SaveCommit("", ""); err != nil {
		return nil, err
	}
	if err := m.localRepo.ClearStaged(); err != nil {
		return nil, err
	}
	if err := m.localRepo.ClearMergeState(); err != nil {
		return nil, err
	}
	return &Outcome{}, nil
}

func commitIDString(b *serverDomain.Branch) string {
	if b == nil || b.CommitID == nil {
		return ""
	}
	return b.CommitID.Base36()
}

// planChanges returns the file-level delta between two tree states.
func planChanges(oldFiles, newFiles map[string]merge.File) []domain.PlanChange {
	out := make([]domain.PlanChange, 0, len(newFiles))
	for path, file := range newFiles {
		old, ok := oldFiles[path]
		switch {
		case !ok:
			out = append(out, domain.PlanChange{Path: path, Status: "A", Binary: file.IsBinary, SizeBytes: file.SizeBytes})
		case old.Hash != file.Hash || old.Mode != file.Mode:
			out = append(out, domain.PlanChange{Path: path, Status: "M", Binary: file.IsBinary, SizeBytes: file.SizeBytes})
		}
	}
	for path, file := range oldFiles {
		if _, ok := newFiles[path]; !ok {
			out = append(out, domain.PlanChange{Path: path, Status: "D", Binary: file.IsBinary, SizeBytes: file.SizeBytes})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

func baseTreeHash(info *domain.MergeBaseInfo) string {
	if info.MergeBaseTree == nil {
		return ""
	}
	return info.MergeBaseTree.Hash.String()
}

func sortedPaths(files map[string]merge.File) []string {
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	return paths
}

func sortedEntryPaths(entries map[string]merge.Entry) []string {
	paths := make([]string, 0, len(entries))
	for p := range entries {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	return paths
}

func sortedStrings(in []string) []string {
	out := append([]string(nil), in...)
	sort.Strings(out)
	return out
}

// treeFromFiles builds the tree to store for the working copy that holds
// files.
func treeFromFiles(files map[string]merge.File) *serverDomain.TreeNode {
	root := &serverDomain.TreeNode{Name: "", Mode: 0o040000}
	cache := map[string]*nodeRef{"": {node: root}}
	for _, p := range sortedPaths(files) {
		parts := strings.Split(p, "/")
		cur := cache[""]
		prefix := ""
		for _, part := range parts[:len(parts)-1] {
			key := prefix + "/" + part
			if prefix == "" {
				key = part
			}
			next, ok := cache[key]
			if !ok {
				t := &serverDomain.TreeNode{Name: part, Mode: 0o040000}
				next = &nodeRef{node: t}
				cache[key] = next
				cur.node.TreeChildren = append(cur.node.TreeChildren, t)
			}
			cur = next
			prefix = key
		}
		f := files[p]
		cur.node.FileChildren = append(cur.node.FileChildren, &serverDomain.File{
			Hash:      f.Hash,
			Name:      f.Path[strings.LastIndex(f.Path, "/")+1:],
			Mode:      f.Mode,
			SizeBytes: f.SizeBytes,
			IsBinary:  f.IsBinary,
			Encoding:  f.Encoding,
			Chunks:    chunksOf(f),
		})
	}
	dropUnstorable(root)
	return root
}

type nodeRef struct {
	node *serverDomain.TreeNode
}

func chunksOf(f merge.File) []serverDomain.Chunk {
	chunks := make([]serverDomain.Chunk, len(f.ChunkHashes))
	for i, h := range f.ChunkHashes {
		size := int64(0)
		if i < len(f.ChunkSizes) {
			size = f.ChunkSizes[i]
		}
		chunks[i] = serverDomain.Chunk{Hash: h, SizeBytes: size}
	}
	return chunks
}

func loadFileContent(loadChunk func(serverDomain.Hash) ([]byte, error), f merge.File) ([]byte, error) {
	var out []byte
	for _, h := range f.ChunkHashes {
		data, err := loadChunk(h)
		if err != nil {
			return nil, fmt.Errorf("load chunk %s: %w", h, err)
		}
		decoded, err := chunker.Decode(f.Encoding, data)
		if err != nil {
			return nil, fmt.Errorf("decode chunk %s: %w", h, err)
		}
		out = append(out, decoded...)
	}
	return out, nil
}

func toMaterialized(f merge.File) materializedFile {
	return materializedFile{
		Path:        f.Path,
		Mode:        f.Mode,
		SizeBytes:   f.SizeBytes,
		Encoding:    f.Encoding,
		FileHash:    f.Hash,
		ChunkHashes: f.ChunkHashes,
		ChunkSizes:  f.ChunkSizes,
	}
}

func estimatedBytes(files []merge.File, missing []serverDomain.Hash) int64 {
	set := make(map[serverDomain.Hash]struct{}, len(missing))
	for _, h := range missing {
		set[h] = struct{}{}
	}
	var total int64
	for _, f := range files {
		for _, h := range f.ChunkHashes {
			if _, ok := set[h]; ok {
				total += f.SizeBytes
				break
			}
		}
	}
	return total
}
