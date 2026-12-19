package usecase

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"go.opentelemetry.io/otel/attribute"

	"github.com/nipalab/nipa/internal/client/domain"
	serverDomain "github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/obs"
	"github.com/nipalab/nipa/internal/snow"
	"github.com/nipalab/nipa/internal/treedelta"
)

type repoInterface interface {
	GetDefaultBranch(ctx context.Context, org, project string) (*serverDomain.Branch, error)
	GetBranchByName(ctx context.Context, org, project, name string) (*serverDomain.Branch, error)
	GetTreeNodeManifest(ctx context.Context, org, project, branch string, paths []string) (*serverDomain.TreeNode, error)
	ListBranches(ctx context.Context, org, project string) ([]*serverDomain.Branch, error)
	CreateBranch(ctx context.Context, org, project, name, fromBranch, fromCommitID, fromCommitHash string) (*serverDomain.Branch, error)
	DeleteBranch(ctx context.Context, org, project, name string) error
	DownloadChunks(ctx context.Context, scope domain.ChunkScope, hashes []serverDomain.Hash, onChunk func(h serverDomain.Hash, data []byte) error) error
	GetCommitLog(ctx context.Context, org, project, branch string, startCommitID *snow.ID, limit int) ([]*serverDomain.CommitLogEntry, error)
}

type localRepo interface {
	Init(target string) error
	SaveConfig(cfg domain.Config) error
	LoadConfig() (*domain.Config, error)
	SaveSyncedTree(root *serverDomain.TreeNode, commitID string, sparse []string) error
	Snapshot() (*domain.Snapshot, error)
	ListStaged() ([]string, error)
	StageAdd(path string) error
	StageRemove(paths []string) error
	MissingChunks(hashes []serverDomain.Hash) ([]serverDomain.Hash, error)
	StoreChunks(chunks []*serverDomain.ChunkData) error
	OpenChunk(hash serverDomain.Hash) (io.ReadCloser, error)
	LoadChunk(hash serverDomain.Hash) ([]byte, error)
	SaveStatEntries(entries map[string]domain.StatEntry) error
	SaveCommit(commitID, commitHash string) error
	LoadCommit() (*domain.LocalCommit, error)
}

type Repo struct {
	auth          *Auth
	repoInterface repoInterface
	localRepo     localRepo
}

func NewRepo(auth *Auth, repoInterface repoInterface, localRepo localRepo) *Repo {
	return &Repo{
		auth:          auth,
		repoInterface: repoInterface,
		localRepo:     localRepo,
	}
}

func (r *Repo) Clone(ctx context.Context, url, host, org, project, branch string, sparse []string, target string, progress ...DownloadProgress) (err error) {
	return r.CloneRooted(ctx, url, host, org, project, branch, "", sparse, target, progress...)
}

// workingRootSetter is a local repository that records the working root of a
// re-rooted clone (localrepo format version 2).
type workingRootSetter interface {
	SetWorkingRoot(root domain.WorkingRoot) error
}

// CloneRooted is Clone with a working root (nipa clone --root,
// docs/EXTERNALS.md 4.2.1): the project folder root is the working copy's
// root, so server "root/a.txt" is "<target>/a.txt". To the server the clone is
// a sparse checkout of root: sparse prefixes are relative to root and become
// "root/<prefix>" (just "root" without any). The root is fixed for the life of
// the clone. An empty root is Clone.
func (r *Repo) CloneRooted(ctx context.Context, url, host, org, project, branch, workingRoot string, sparse []string, target string, progress ...DownloadProgress) (err error) {
	return r.cloneRooted(ctx, url, host, org, project, branch, workingRoot, nil, sparse, target, progress...)
}

// CloneDetached is CloneRooted checked out detached at commitID, with head as
// the detached marker (HeadKindCommit or HeadKindTag): the manifest of that
// commit is fetched once, and the config keeps branch (the project's default
// branch when empty) so `nipa switch <branch>` inside starts editing. The
// externals sync clones pinned and tag entries with it. commitID must be a
// base36 commit id.
func (r *Repo) CloneDetached(ctx context.Context, url, host, org, project, branch, workingRoot, commitID string, head domain.HeadRef, sparse []string, target string, progress ...DownloadProgress) error {
	if strings.TrimSpace(commitID) == "" {
		return domain.NewUserError("commit is required")
	}
	at := &detachedTarget{commitID: commitID, head: head}
	return r.cloneRooted(ctx, url, host, org, project, branch, workingRoot, at, sparse, target, progress...)
}

func (r *Repo) cloneRooted(ctx context.Context, url, host, org, project, branch, workingRoot string, at *detachedTarget, sparse []string, target string, progress ...DownloadProgress) (err error) {
	wr, err := domain.NewWorkingRoot(workingRoot)
	if err != nil {
		return err
	}
	if !wr.IsIdentity() {
		if parsed, perr := domain.ParseNipaUrl(url); perr == nil && parsed.Path != "" {
			return domain.NewUserError("--root cannot be combined with a path in the URL").
				WithHint("a URL path is a sparse prefix; --root mounts a folder as the working copy root", "use --root <path> with the project URL, and --sparse for prefixes below the root")
		}
		if _, ok := r.localRepo.(workingRootSetter); !ok {
			return domain.NewUserError("this local repository cannot hold a working root")
		}
	}
	ctx, span := obs.StartSpan(ctx, "nipa.clone",
		attribute.String(obs.AttrOrg, org),
		attribute.String(obs.AttrProject, project),
		attribute.String(obs.AttrBranch, branch))
	defer func() { obs.FinishSpan(span, err) }()
	// A streamed clone fills a new object cache with only what its tree
	// keeps, so there is nothing to prune after it.
	prune := true
	defer func() {
		if prune {
			pruneAfterSuccess(r.localRepo, err)
		}
	}()

	if err := ensureEmptyTarget(target); err != nil {
		return err
	}
	err = r.auth.MakeSureLoggedIn(ctx, host)
	if err != nil {
		return err
	}
	var headCommitID string
	var head *domain.HeadRef
	if at != nil {
		// Detached at a known commit: a given branch is only recorded (it
		// may no longer exist); only an empty one asks for the default.
		if branch == "" {
			if branch, _, err = r.resolveBranchHead(ctx, org, project, ""); err != nil {
				return err
			}
		}
		headCommitID = at.commitID
		h := at.head
		head = &h
	} else if branch, headCommitID, err = r.resolveBranchHead(ctx, org, project, branch); err != nil {
		return err
	}
	span.SetAttributes(attribute.String(obs.AttrBranch, branch))
	paths, err := normalizeSparsePaths(sparse)
	if err != nil {
		return err
	}
	paths = wr.SparseToServer(paths)
	if !wr.IsIdentity() {
		span.SetAttributes(attribute.String("nipa.clone.root", wr.Prefix()))
	}
	if streamer, ok := r.repoInterface.(manifestStreamer); ok {
		if saver, ok := r.localRepo.(streamedTreeSaver); ok {
			prune = false
			span.SetAttributes(attribute.Bool("nipa.clone.streamed", true))
			return r.cloneStreamed(ctx, streamer, saver, url, org, project, branch, headCommitID, head, wr, paths, target, progress...)
		}
	}
	// Asked by commit when the head is known, so the tree saved under that
	// commit id is its tree even when the branch moves meanwhile; the view
	// token that comes with it makes the clone a base for delta manifests.
	manifestTarget := treedelta.Target{CommitID: headCommitID}
	if headCommitID == "" {
		manifestTarget.Branch = branch
	}
	root, view, err := fetchManifest(ctx, r.repoInterface, org, project, manifestTarget, paths, func() (*serverDomain.TreeNode, error) {
		return r.repoInterface.GetTreeNodeManifest(ctx, org, project, branch, paths)
	})
	if err != nil {
		return err
	}
	if err := r.initClone(target, wr); err != nil {
		return err
	}
	unlock, err := lockShared(r.localRepo)
	if err != nil {
		return err
	}
	defer unlock()
	if err := r.localRepo.SaveConfig(domain.Config{Url: url, Branch: branch, Sparse: paths, Head: head}); err != nil {
		return err
	}
	scope := domain.ChunkScope{
		Org:       org,
		Project:   project,
		CommitIDs: commitIDs(headCommitID),
		Paths:     paths,
	}
	if err := syncWorkingCopy(ctx, r.repoInterface, r.localRepo, target, root, scope, progress...); err != nil {
		return err
	}
	if err := saveSyncedTree(r.localRepo, root, headCommitID, paths, view); err != nil {
		return err
	}
	if headCommitID != "" {
		return r.localRepo.SaveCommit(headCommitID, "")
	}
	return nil
}

// initClone opens the new clone's local repository and records its working
// root before anything is written, so every write of the clone maps through
// it.
func (r *Repo) initClone(target string, wr domain.WorkingRoot) error {
	if err := r.localRepo.Init(target); err != nil {
		return err
	}
	if wr.IsIdentity() {
		return nil
	}
	return r.localRepo.(workingRootSetter).SetWorkingRoot(wr)
}

func (r *Repo) ListBranches(ctx context.Context, host, org, project string) ([]*serverDomain.Branch, error) {
	if err := r.auth.MakeSureLoggedIn(ctx, host); err != nil {
		return nil, err
	}
	return r.repoInterface.ListBranches(ctx, org, project)
}

func (r *Repo) CreateBranch(ctx context.Context, root, host, org, project, name string) (*serverDomain.Branch, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, domain.NewUserError("branch name is required")
	}
	if err := r.auth.MakeSureLoggedIn(ctx, host); err != nil {
		return nil, err
	}
	if err := r.localRepo.Init(root); err != nil {
		return nil, err
	}
	cfg, err := r.localRepo.LoadConfig()
	if err != nil {
		return nil, err
	}
	localCommit, err := r.localRepo.LoadCommit()
	if err != nil {
		return nil, err
	}
	created, err := r.repoInterface.CreateBranch(ctx, org, project, name, cfg.Branch, localCommit.CommitID, localCommit.CommitHash)
	if err != nil {
		return nil, err
	}
	if err := r.localRepo.SaveConfig(domain.Config{Url: cfg.Url, Branch: name, Sparse: cfg.Sparse}); err != nil {
		return nil, err
	}
	return created, nil
}

func (r *Repo) DeleteBranch(ctx context.Context, root, host, org, project, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return domain.NewUserError("branch name is required")
	}
	if err := r.auth.MakeSureLoggedIn(ctx, host); err != nil {
		return err
	}
	if err := r.localRepo.Init(root); err != nil {
		return err
	}
	cfg, err := r.localRepo.LoadConfig()
	if err != nil {
		return err
	}
	if cfg.Branch == name {
		return domain.NewUserError(fmt.Sprintf("cannot delete the current branch %q; switch to another branch first", name))
	}
	return r.repoInterface.DeleteBranch(ctx, org, project, name)
}

func ensureEmptyTarget(target string) error {
	info, err := os.Stat(target)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("target %q is not a directory", target)
	}
	entries, err := os.ReadDir(target)
	if err != nil {
		return err
	}
	if len(entries) > 0 {
		return fmt.Errorf("target directory %q is not empty", target)
	}
	return nil
}

const commitLogPageSize = 500

// Log returns the history of branch, newest first, walking the first-parent
// chain page by page. Without WithCommitLogMax it reads the whole history;
// callers that only show part of it should cap it or use OpenLog.
func (r *Repo) Log(ctx context.Context, host, org, project, branch string, opts ...CommitLogOption) ([]*serverDomain.CommitLogEntry, error) {
	pager, err := r.OpenLog(ctx, host, org, project, branch, opts...)
	if err != nil {
		return nil, err
	}
	var all []*serverDomain.CommitLogEntry
	for {
		page, err := pager.Next(ctx)
		if err != nil {
			return nil, err
		}
		if len(page) == 0 {
			return all, nil
		}
		all = append(all, page...)
	}
}

// OpenLog logs in and returns a pager over the history of branch. Nothing is
// fetched until Next is called, and each Next asks the server for one page of
// at most min(page size, commits still wanted) commits.
func (r *Repo) OpenLog(ctx context.Context, host, org, project, branch string, opts ...CommitLogOption) (*CommitLogPager, error) {
	if err := r.auth.MakeSureLoggedIn(ctx, host); err != nil {
		return nil, err
	}
	cfg := &commitLogConfig{pageSize: commitLogPageSize}
	for _, o := range opts {
		o(cfg)
	}
	if cfg.pageSize <= 0 {
		cfg.pageSize = commitLogPageSize
	}
	p := &CommitLogPager{pageSize: cfg.pageSize, max: cfg.max}
	if cfg.start != nil {
		id := *cfg.start
		p.cursor = &id
	}
	p.fetch = func(ctx context.Context, start *snow.ID, limit int) ([]*serverDomain.CommitLogEntry, error) {
		return r.repoInterface.GetCommitLog(ctx, org, project, branch, start, limit)
	}
	return p, nil
}

// CommitLogPager reads a first-parent history one page at a time. The next
// page starts at the first parent of the last commit read, so pages never
// overlap, and a commit without a first parent ends the history.
type CommitLogPager struct {
	fetch    func(ctx context.Context, start *snow.ID, limit int) ([]*serverDomain.CommitLogEntry, error)
	pageSize int
	max      int
	cursor   *snow.ID
	read     int
	done     bool
	more     bool
}

// Next returns the next page, or an empty page once the history (or the
// requested maximum) is exhausted.
func (p *CommitLogPager) Next(ctx context.Context) ([]*serverDomain.CommitLogEntry, error) {
	if p.done {
		return nil, nil
	}
	size := p.pageSize
	if p.max > 0 {
		size = min(size, p.max-p.read)
	}
	page, err := p.fetch(ctx, p.cursor, size)
	if err != nil {
		return nil, err
	}
	if len(page) > size {
		page = page[:size]
	}
	if len(page) == 0 {
		p.done = true
		return nil, nil
	}
	p.read += len(page)
	next := page[len(page)-1].Parent1ID
	switch {
	case next == nil:
		p.done = true
	case p.cursor != nil && *next == *p.cursor:
		// A server that ignored the cursor would repeat the same page forever.
		p.done = true
	case p.max > 0 && p.read >= p.max:
		p.done = true
		p.more = true
	default:
		id := *next
		p.cursor = &id
	}
	return page, nil
}

// Done reports whether Next has nothing more to return.
func (p *CommitLogPager) Done() bool { return p.done }

// More reports whether the history goes on past the requested maximum: true
// only once the pager stopped because it reached WithCommitLogMax while the
// last commit read still has a parent. It costs no extra request.
func (p *CommitLogPager) More() bool { return p.more }

type commitLogConfig struct {
	pageSize int
	max      int
	start    *snow.ID
}

type CommitLogOption func(*commitLogConfig)

// WithCommitLogPageSize sets how many commits are fetched per request.
func WithCommitLogPageSize(n int) CommitLogOption {
	return func(c *commitLogConfig) { c.pageSize = n }
}

// WithCommitLogMax caps the total number of commits returned (the -n flag).
func WithCommitLogMax(n int) CommitLogOption {
	return func(c *commitLogConfig) { c.max = n }
}

// WithCommitLogStart walks history from this commit instead of the branch head.
func WithCommitLogStart(id snow.ID) CommitLogOption {
	return func(c *commitLogConfig) { c.start = &id }
}
