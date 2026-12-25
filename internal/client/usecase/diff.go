package usecase

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync/atomic"

	"github.com/nipalab/nipa/internal/chunker"
	"github.com/nipalab/nipa/internal/client/boundary"
	clientDomain "github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/diff"
	serverDomain "github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/snow"
)

type diffClient interface {
	Connect(ctx context.Context, host string) error
	GetBranchByName(ctx context.Context, org, project, name string) (*serverDomain.Branch, error)
	GetTagByName(ctx context.Context, org, project, name string) (*clientDomain.Tag, error)
	GetCommit(ctx context.Context, org, project, commitID string) (*clientDomain.CommitDetail, error)
	GetMergeBase(ctx context.Context, org, project string, target, source clientDomain.MergeRef) (*clientDomain.MergeBaseInfo, error)
	DownloadChunks(ctx context.Context, scope clientDomain.ChunkScope, hashes []serverDomain.Hash, onChunk func(h serverDomain.Hash, data []byte) error) error
}

type diffLocalRepo interface {
	Init(target string) error
	LoadConfig() (*clientDomain.Config, error)
	LoadCommit() (*clientDomain.LocalCommit, error)
	Snapshot() (*clientDomain.Snapshot, error)
	ListStaged() ([]string, error)
	MissingChunks(hashes []serverDomain.Hash) ([]serverDomain.Hash, error)
	StoreChunks(chunks []*serverDomain.ChunkData) error
	OpenChunk(hash serverDomain.Hash) (io.ReadCloser, error)
	LoadChunk(hash serverDomain.Hash) ([]byte, error)
	LoadStatCache() (map[string]clientDomain.StatEntry, error)
}

// DiffOptions controls which paths and states are compared.
type DiffOptions struct {
	// Staged only compares paths staged for the next push.
	Staged bool
	// Paths limits the diff to these repo-relative paths (prefix match).
	Paths []string
	// MergeBase compares the merge base of two revisions against the second.
	MergeBase bool
	// Binary loads binary content too (external diff tools).
	Binary bool
	// NoCache reads every working file instead of trusting fingerprints.
	NoCache bool
	// Show compares the single revision against its first parent, or an
	// empty tree for a root commit.
	Show bool
	// MaxTextBytes caps how much of each text side is loaded for rendering;
	// 0 loads everything. A side above it holds only its first
	// MaxTextBytes+1 bytes and the FileDiff is marked Truncated, so its
	// hunks are omitted. Callers that render under diff.DefaultBudget pass
	// its MaxBytes: nothing larger could be diffed anyway.
	MaxTextBytes int64
}

type Diff struct {
	auth      *Auth
	client    diffClient
	localRepo diffLocalRepo
	opened    atomic.Bool
	// hashFile replaces hashWorkingFile in tests.
	hashFile func(abs, rel string, size int64, encoding string) (hashedFile, error)
}

func NewDiff(auth *Auth, client diffClient, localRepo diffLocalRepo) *Diff {
	return &Diff{auth: auth, client: client, localRepo: localRepo}
}

// PruneCache drops what Run and ReadBlob downloaded into the object cache. Call
// it once the whole command or tool is done reading, never between reads; it
// is a no-op when no clone was opened. The daemon prunes after a quiet period
// instead.
func (d *Diff) PruneCache() {
	if !d.opened.Load() {
		return
	}
	pruneAfterSuccess(d.localRepo, nil)
}

type revision struct {
	token    string
	commitID string
	parentID string
	entries  map[string]diff.Entry
}

// Run compares the working tree against the last synced snapshot (no
// revisions, offline), a revision against the working tree (one revision), or
// two revisions against each other.
func (d *Diff) Run(ctx context.Context, root string, revs []string, opts DiffOptions) (files []diff.FileDiff, err error) {
	if err := d.localRepo.Init(root); err != nil {
		return nil, err
	}
	d.opened.Store(true)
	unlock, err := lockShared(d.localRepo)
	if err != nil {
		return nil, err
	}
	defer unlock()
	cfg, err := d.localRepo.LoadConfig()
	if err != nil {
		return nil, err
	}
	// Filters and the paths of the result are the user's, relative to the
	// working-copy folder; the comparison runs on server paths.
	opts.Paths = rootFilters(root, opts.Paths)
	files, err = d.dispatch(ctx, root, revs, cfg, opts)
	return displayDiffs(root, files), err
}

func (d *Diff) dispatch(ctx context.Context, root string, revs []string, cfg *clientDomain.Config, opts DiffOptions) ([]diff.FileDiff, error) {
	if opts.Show && (len(revs) != 1 || opts.MergeBase || opts.Staged) {
		return nil, clientDomain.NewUserError("show compares exactly one revision with its parent")
	}
	if len(revs) == 0 {
		if opts.MergeBase {
			return nil, clientDomain.NewUserError("--merge-base requires two revisions")
		}
		return d.workingDiff(ctx, root, opts)
	}
	if len(revs) > 2 {
		return nil, clientDomain.NewUserError("too many revisions (expected at most two)")
	}
	nu, err := clientDomain.ParseNipaUrl(cfg.Url)
	if err != nil {
		return nil, err
	}
	if err := d.client.Connect(ctx, nu.Origin); err != nil {
		return nil, err
	}
	if err := d.auth.MakeSureLoggedIn(ctx, nu.Host); err != nil {
		return nil, err
	}
	if len(revs) == 1 {
		if opts.MergeBase {
			return nil, clientDomain.NewUserError("--merge-base requires two revisions")
		}
		if opts.Show {
			return d.showDiff(ctx, nu, cfg, revs[0], opts)
		}
		return d.workingVsRevision(ctx, nu, root, cfg, revs[0], opts)
	}
	return d.revisionDiff(ctx, nu, cfg, revs[0], revs[1], opts)
}

func (d *Diff) workingDiff(ctx context.Context, root string, opts DiffOptions) ([]diff.FileDiff, error) {
	snapshot, err := d.workingSnapshot(opts.Paths)
	if err != nil {
		return nil, err
	}
	staged, err := d.stagedSet()
	if err != nil {
		return nil, err
	}
	oldMap := snapshotEntries(snapshot, opts, staged)
	newMap, contents, err := d.scanWorking(root, oldMap, staged, opts)
	if err != nil {
		return nil, err
	}
	changes := diff.Compare(oldMap, newMap)
	oldSide := oldSideFiles(snapshot, changes, opts.Binary)
	p := d.pristine(root)
	if len(oldSide) > 0 && isScoped(opts.Paths) {
		// Recapture only needs the fingerprints of these files.
		if getter, ok := d.localRepo.(statEntryGetter); ok {
			paths := make([]string, len(oldSide))
			for i, f := range oldSide {
				paths[i] = f.Path
			}
			if p.statCache, err = getter.StatEntries(paths); err != nil {
				return nil, err
			}
		}
	}
	if err := p.ensureSnapshotContent(ctx, oldSide); err != nil {
		return nil, err
	}
	changes = diff.DetectRenames(changes, d.similarityLoader(root, contents, opts.MaxTextBytes))
	return d.attach(changes, root, contents, opts), nil
}

// workingSnapshot returns the synced snapshot a working diff compares
// against. With path filters and a repository that reads by path, only the
// rows the filters can match are read (each filter as a file and as a
// directory, through trackedScope); the root as a filter, or no filter at
// all, loads everything. The result may hold more rows than the filters
// match: callers still apply pathMatches.
func (d *Diff) workingSnapshot(filters []string) (*clientDomain.Snapshot, error) {
	if !isScoped(filters) {
		return d.localRepo.Snapshot()
	}
	scope, err := newTrackedScope(d.localRepo)
	if err != nil {
		return nil, err
	}
	// Parents sort before their children, so a directory filter loaded first
	// covers the filters below it.
	normalized := make([]string, len(filters))
	for i, f := range filters {
		normalized[i] = normalizeFilter(f)
	}
	slices.Sort(normalized)
	normalized = slices.Compact(normalized)
	// One batched read answers every filter that names a tracked file; only
	// the others are read as directories.
	if err := scope.prefetch(normalized); err != nil {
		return nil, err
	}
	for _, f := range normalized {
		if _, tracked := scope.files[f]; tracked || scope.covers(f) {
			continue
		}
		if _, err := scope.under(f); err != nil {
			return nil, err
		}
	}
	files := make([]clientDomain.SnapshotFile, 0, len(scope.files))
	for _, f := range scope.files {
		files = append(files, f)
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	return &clientDomain.Snapshot{Files: files}, nil
}

func (d *Diff) pristine(root string) pristine {
	return pristine{root: root, repo: d.localRepo, auth: d.auth, client: d.client}
}

// oldSideFiles lists the snapshot files whose cached content the working diff
// will read: the old side of deletions and modifications, binaries only when
// their content is loaded.
func oldSideFiles(snapshot *clientDomain.Snapshot, changes []diff.Change, loadBinary bool) []clientDomain.SnapshotFile {
	byPath := make(map[string]clientDomain.SnapshotFile, len(snapshot.Files))
	for _, f := range snapshot.Files {
		byPath[f.Path] = f
	}
	var out []clientDomain.SnapshotFile
	for _, c := range changes {
		if c.Status != diff.Deleted && c.Status != diff.Modified {
			continue
		}
		if c.Old.IsBinary && !loadBinary {
			continue
		}
		if f, ok := byPath[c.Old.Path]; ok {
			out = append(out, f)
		}
	}
	return out
}

func (d *Diff) workingVsRevision(ctx context.Context, nu *clientDomain.NipaUrl, root string, cfg *clientDomain.Config, token string, opts DiffOptions) ([]diff.FileDiff, error) {
	base, err := d.resolveRevision(ctx, nu, cfg, token)
	if err != nil {
		return nil, err
	}
	staged, err := d.stagedSet()
	if err != nil {
		return nil, err
	}
	newMap, contents, err := d.scanWorking(root, base.entries, staged, opts)
	if err != nil {
		return nil, err
	}
	changes := diff.Compare(base.entries, newMap)
	scope := clientDomain.ChunkScope{Org: nu.Org, Project: nu.Project, CommitIDs: commitIDs(base.commitID)}
	if err := d.ensureContent(ctx, changes, true, false, opts.Binary, scope); err != nil {
		return nil, err
	}
	changes = diff.DetectRenames(changes, d.similarityLoader(root, contents, opts.MaxTextBytes))
	return d.attach(changes, root, contents, opts), nil
}

func (d *Diff) revisionDiff(ctx context.Context, nu *clientDomain.NipaUrl, cfg *clientDomain.Config, revA, revB string, opts DiffOptions) ([]diff.FileDiff, error) {
	base, err := d.resolveRevision(ctx, nu, cfg, revA)
	if err != nil {
		return nil, err
	}
	head, err := d.resolveRevision(ctx, nu, cfg, revB)
	if err != nil {
		return nil, err
	}
	return d.compareRevisions(ctx, nu, base, head, opts)
}

func (d *Diff) showDiff(ctx context.Context, nu *clientDomain.NipaUrl, cfg *clientDomain.Config, token string, opts DiffOptions) ([]diff.FileDiff, error) {
	head, err := d.resolveRevision(ctx, nu, cfg, token)
	if err != nil {
		return nil, err
	}
	base := &revision{entries: map[string]diff.Entry{}}
	if head.parentID != "" {
		if base, err = d.revisionByCommit(ctx, nu, head.parentID); err != nil {
			return nil, err
		}
	}
	return d.compareRevisions(ctx, nu, base, head, opts)
}

func (d *Diff) compareRevisions(ctx context.Context, nu *clientDomain.NipaUrl, base, head *revision, opts DiffOptions) ([]diff.FileDiff, error) {
	var err error
	baseEntries := base.entries
	baseCommitID := base.commitID
	if opts.MergeBase {
		baseEntries, baseCommitID, err = d.mergeBaseEntries(ctx, nu, base, head)
		if err != nil {
			return nil, err
		}
	}
	changes := diff.Compare(filterEntries(baseEntries, opts.Paths), filterEntries(head.entries, opts.Paths))
	scope := clientDomain.ChunkScope{Org: nu.Org, Project: nu.Project, CommitIDs: commitIDs(baseCommitID, head.commitID), Paths: opts.Paths}
	if err := d.ensureContent(ctx, changes, true, true, opts.Binary, scope); err != nil {
		return nil, err
	}
	changes = diff.DetectRenames(changes, d.similarityLoader("", nil, opts.MaxTextBytes))
	return d.attach(changes, "", nil, opts), nil
}

// attach loads the content of each change and marks the FileDiffs whose text
// exceeded opts.MaxTextBytes as truncated.
func (d *Diff) attach(changes []diff.Change, root string, contents map[string][]byte, opts DiffOptions) []diff.FileDiff {
	files := diff.AttachContents(changes, d.attachLoader(root, contents, opts.Binary, opts.MaxTextBytes))
	if opts.MaxTextBytes > 0 {
		for i := range files {
			f := &files[i]
			if int64(len(f.Old)) > opts.MaxTextBytes || int64(len(f.New)) > opts.MaxTextBytes {
				f.Truncated = true
			}
		}
	}
	return files
}

// similarityLoader loads text content for rename detection, preferring the
// working-tree contents map over the local object cache. Binary files never
// load content, nor, with maxText above zero, does a text larger than
// maxText (the cap attach applies to rendered sides); similarity falls back
// to chunk overlap for them.
func (d *Diff) similarityLoader(root string, contents map[string][]byte, maxText int64) func(diff.Entry) ([]byte, bool) {
	return func(e diff.Entry) ([]byte, bool) {
		if e.IsBinary || (maxText > 0 && e.SizeBytes > maxText) {
			return nil, false
		}
		if contents != nil {
			if content, ok := contents[e.Path]; ok {
				return content, true
			}
		}
		if root != "" && e.SizeBytes > inlineContentMax {
			return nil, false
		}
		content, err := diff.LoadContent(d.localRepo.LoadChunk, e)
		if err != nil {
			return nil, false
		}
		return content, true
	}
}

// attachLoader loads content for rendering. The working-tree contents map is
// only used for the new side; the old side always comes from the object cache.
// Binary content is skipped unless loadBinary is set; skipped binaries stay
// available as metadata. With maxText above zero a text side is read up to
// maxText+1 bytes, enough to tell it is too large to diff (see attach).
func (d *Diff) attachLoader(root string, contents map[string][]byte, loadBinary bool, maxText int64) func(diff.Entry, bool) ([]byte, bool) {
	limit := int64(-1)
	if maxText > 0 {
		limit = maxText
	}
	return func(e diff.Entry, isNew bool) ([]byte, bool) {
		textLimit := limit
		if e.IsBinary {
			textLimit = -1
		}
		if isNew && root != "" {
			if content, ok := contents[e.Path]; ok {
				return clipText(content, textLimit), true
			}
			if e.IsBinary && !loadBinary {
				return nil, true
			}
			content, err := readFileLimit(diskPath(root, e.Path), textLimit)
			if err != nil {
				return nil, false
			}
			return content, true
		}
		if e.IsBinary && !loadBinary {
			return nil, true
		}
		content, err := diff.LoadContentLimit(d.localRepo.LoadChunk, e, textLimit)
		if err != nil {
			return nil, false
		}
		return content, true
	}
}

// clipText returns content whole, or with limit at least zero and content
// longer than limit+1 bytes, a copy of its first limit+1 bytes so the caller
// does not keep the full inline buffer alive.
func clipText(content []byte, limit int64) []byte {
	if limit < 0 || int64(len(content)) <= limit+1 {
		return content
	}
	return append([]byte(nil), content[:limit+1]...)
}

// readFileLimit reads a file whole, or with limit at least zero, at most its
// first limit+1 bytes.
func readFileLimit(path string, limit int64) ([]byte, error) {
	if limit < 0 {
		return os.ReadFile(path)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return io.ReadAll(io.LimitReader(f, limit+1))
}

// resolveRevision maps a branch name, a base36 commit ID, or HEAD/@ (the
// locally pinned commit, falling back to the configured branch) to its tree.
func (d *Diff) resolveRevision(ctx context.Context, nu *clientDomain.NipaUrl, cfg *clientDomain.Config, token string) (*revision, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, clientDomain.NewUserError("a revision is required")
	}
	if token == "HEAD" || token == "@" {
		pin, err := d.localRepo.LoadCommit()
		if err != nil {
			return nil, err
		}
		if pin != nil && pin.CommitID != "" {
			return d.revisionByCommit(ctx, nu, pin.CommitID)
		}
		token = cfg.Branch
	}

	branch, err := d.client.GetBranchByName(ctx, nu.Org, nu.Project, token)
	if err == nil {
		if branch == nil || branch.CommitID == nil {
			return &revision{token: token, entries: map[string]diff.Entry{}}, nil
		}
		return d.revisionByCommit(ctx, nu, branch.CommitID.Base36())
	}
	if !isNotFoundError(err) {
		return nil, err
	}
	tag, terr := d.client.GetTagByName(ctx, nu.Org, nu.Project, token)
	if terr == nil {
		return d.revisionByCommit(ctx, nu, tag.CommitID)
	}
	if !isNotFoundError(terr) {
		return nil, terr
	}
	if _, perr := snow.ParseBase36(token); perr != nil {
		return nil, clientDomain.NewUserError(fmt.Sprintf("revision %q not found", token))
	}
	rev, err := d.revisionByCommit(ctx, nu, token)
	if err != nil {
		if isNotFoundError(err) {
			return nil, clientDomain.NewUserError(fmt.Sprintf("revision %q not found", token))
		}
		return nil, err
	}
	return rev, nil
}

func (d *Diff) revisionByCommit(ctx context.Context, nu *clientDomain.NipaUrl, commitID string) (*revision, error) {
	detail, err := d.client.GetCommit(ctx, nu.Org, nu.Project, commitID)
	if err != nil {
		return nil, err
	}
	if detail == nil {
		return nil, clientDomain.NewUserError(fmt.Sprintf("revision %q not found", commitID))
	}
	return &revision{token: commitID, commitID: detail.ID, parentID: detail.Parent1ID, entries: diff.FromTree(detail.Tree)}, nil
}

// MergeBaseCommit resolves the merge base commit id of two revisions, the
// old side of a merge-base diff. It is empty when they share no history.
func (d *Diff) MergeBaseCommit(ctx context.Context, root, revA, revB string) (string, error) {
	if err := d.localRepo.Init(root); err != nil {
		return "", err
	}
	cfg, err := d.localRepo.LoadConfig()
	if err != nil {
		return "", err
	}
	nu, err := clientDomain.ParseNipaUrl(cfg.Url)
	if err != nil {
		return "", err
	}
	if err := d.client.Connect(ctx, nu.Origin); err != nil {
		return "", err
	}
	if err := d.auth.MakeSureLoggedIn(ctx, nu.Host); err != nil {
		return "", err
	}
	base, err := d.resolveRevision(ctx, nu, cfg, revA)
	if err != nil {
		return "", err
	}
	head, err := d.resolveRevision(ctx, nu, cfg, revB)
	if err != nil {
		return "", err
	}
	_, id, err := d.mergeBaseEntries(ctx, nu, base, head)
	return id, err
}

func (d *Diff) mergeBaseEntries(ctx context.Context, nu *clientDomain.NipaUrl, base, head *revision) (map[string]diff.Entry, string, error) {
	if base.commitID == "" || head.commitID == "" {
		return map[string]diff.Entry{}, "", nil
	}
	info, err := d.client.GetMergeBase(ctx, nu.Org, nu.Project,
		clientDomain.MergeRef{CommitID: base.commitID},
		clientDomain.MergeRef{CommitID: head.commitID})
	if err != nil {
		return nil, "", err
	}
	if info == nil || info.MergeBaseTree == nil {
		return map[string]diff.Entry{}, "", nil
	}
	return diff.FromTree(info.MergeBaseTree), info.MergeBaseCommitID, nil
}

// ensureContent downloads the chunks needed to render the given changes.
// Binary content is skipped unless loadBinary is set.
func (d *Diff) ensureContent(ctx context.Context, changes []diff.Change, needOld, needNew, loadBinary bool, scope clientDomain.ChunkScope) error {
	set := make(map[serverDomain.Hash]struct{})
	var estimated int64
	for _, c := range changes {
		if !loadBinary && (c.Old.IsBinary || c.New.IsBinary) {
			continue
		}
		if needOld && (c.Status == diff.Deleted || c.Status == diff.Modified || c.Status == diff.Renamed) {
			for _, h := range c.Old.ChunkHashes {
				set[h] = struct{}{}
			}
			estimated += c.Old.SizeBytes
		}
		if needNew && (c.Status == diff.Added || c.Status == diff.Modified || c.Status == diff.Renamed) {
			for _, h := range c.New.ChunkHashes {
				set[h] = struct{}{}
			}
			estimated += c.New.SizeBytes
		}
	}
	if len(set) == 0 {
		return nil
	}
	hashes := make([]serverDomain.Hash, 0, len(set))
	for h := range set {
		hashes = append(hashes, h)
	}
	missing, err := d.localRepo.MissingChunks(hashes)
	if err != nil {
		return err
	}
	return downloadMissing(ctx, d.client, d.localRepo, scope, missing, estimated)
}

func (d *Diff) stagedSet() (map[string]bool, error) {
	staged, err := d.localRepo.ListStaged()
	if err != nil {
		return nil, err
	}
	set := make(map[string]bool, len(staged))
	for _, p := range staged {
		set[p] = true
	}
	return set, nil
}

func isNotFoundError(err error) bool {
	var domErr *clientDomain.Error
	return errors.As(err, &domErr) && domErr.Code == 404
}

func (d *Diff) scanWorking(root string, oldMap map[string]diff.Entry, staged map[string]bool, opts DiffOptions) (map[string]diff.Entry, map[string][]byte, error) {
	paths, err := d.workingCandidates(root, oldMap, staged, opts)
	if err != nil {
		return nil, nil, err
	}
	statCache, err := d.workingStatCache(paths, opts)
	if err != nil {
		return nil, nil, err
	}
	newMap := make(map[string]diff.Entry, len(paths))
	contents := make(map[string][]byte, len(paths))
	for _, p := range paths {
		if !pathMatches(p, opts.Paths) {
			continue
		}
		if opts.Staged && !staged[p] {
			continue
		}
		old, tracked := oldMap[p]
		if !tracked && !staged[p] {
			continue
		}
		entry, inline, ok, err := d.scanFile(root, p, old, tracked, statCache, opts.NoCache)
		if err != nil {
			return nil, nil, err
		}
		if !ok {
			continue
		}
		newMap[p] = entry
		if inline != nil {
			contents[p] = inline
		}
	}
	return newMap, contents, nil
}

// workingCandidates lists the working files a scan visits. Only tracked and
// staged files ever enter the new side, and tracking exempts them (and their
// folders) from the ignore rules, so with path filters it checks just the
// tracked and staged paths the filters match instead of walking the tree:
// the walk would visit each of them and skip nothing else of interest. Each
// candidate must be what the walk would have found, a regular file reached
// through real folders outside .nipa. Without filters it walks as before.
func (d *Diff) workingCandidates(root string, oldMap map[string]diff.Entry, staged map[string]bool, opts DiffOptions) ([]string, error) {
	if isScoped(opts.Paths) {
		return scopedWorkingFiles(root, oldMap, staged, opts)
	}
	protected := make([]string, 0, len(oldMap)+len(staged))
	for p := range oldMap {
		protected = append(protected, p)
	}
	for p := range staged {
		protected = append(protected, p)
	}
	ignores, err := newIgnoreState(root, protected)
	if err != nil {
		return nil, err
	}
	return walkWorkingFiles(root, ignores)
}

func scopedWorkingFiles(root string, oldMap map[string]diff.Entry, staged map[string]bool, opts DiffOptions) ([]string, error) {
	seen := make(map[string]bool)
	var paths []string
	consider := func(p string) {
		if seen[p] || !pathMatches(p, opts.Paths) || (opts.Staged && !staged[p]) {
			return
		}
		seen[p] = true
		paths = append(paths, p)
	}
	for p := range oldMap {
		consider(p)
	}
	for p := range staged {
		consider(p)
	}
	sort.Strings(paths)
	dirs := make(map[string]bool)
	bounds := boundary.Load(root)
	names := newDiskNames(root)
	out := paths[:0]
	for _, p := range paths {
		ok, err := walkReaches(root, p, bounds, dirs)
		if err != nil {
			return nil, err
		}
		// The walk lists a file by its name on disk; after a rename that only
		// changed case the old name is gone.
		if ok && names.has(p) {
			out = append(out, p)
		}
	}
	return out, nil
}

// walkReaches reports whether walkWorkingFiles would list rel: no segment is
// the metadata folder, every parent is a real folder (the walk does not
// follow linked ones) that is not a parent boundary of bounds (a declared
// external or a nested working copy, which the walk never enters) and rel
// itself is a regular file. dirs remembers the parents already checked.
func walkReaches(root, rel string, bounds *boundary.Set, dirs map[string]bool) (bool, error) {
	// The walk sees disk paths: rel (a server path) is asked as its disk
	// path, and one outside the working root is never reached.
	rel, inside := diskRel(root, rel)
	if !inside || rel == "" {
		return false, nil
	}
	segs := strings.Split(rel, "/")
	for _, seg := range segs {
		if seg == nipaDir || seg == "" {
			return false, nil
		}
	}
	for i := 1; i < len(segs); i++ {
		dir := strings.Join(segs[:i], "/")
		ok, known := dirs[dir]
		if !known {
			info, err := os.Lstat(filepath.Join(root, filepath.FromSlash(dir)))
			switch {
			case err == nil:
				ok = info.IsDir() && !bounds.SkipDir(dir)
			case isMissing(err):
				ok = false
			default:
				return false, err
			}
			dirs[dir] = ok
		}
		if !ok {
			return false, nil
		}
	}
	info, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		if isMissing(err) {
			return false, nil
		}
		return false, err
	}
	return info.Mode().IsRegular(), nil
}

// workingStatCache loads the fingerprints a scan may trust: none with
// NoCache, the rows of the visited paths when the repository reads by path
// and the scan is filtered, the whole cache otherwise.
func (d *Diff) workingStatCache(paths []string, opts DiffOptions) (map[string]clientDomain.StatEntry, error) {
	if opts.NoCache {
		return nil, nil
	}
	if getter, ok := d.localRepo.(statEntryGetter); ok && isScoped(opts.Paths) {
		return getter.StatEntries(paths)
	}
	return d.localRepo.LoadStatCache()
}

// scanFile builds the new-side entry of one working file. ok is false when
// the file vanished. inline is its text content when the hash read it.
//
// A fingerprint that still matches its cache entry is trusted: an equal hash
// means the file is unchanged and the old entry is reused; a different hash
// on a file that is still binary (one probe of its head) is a modified
// binary, which a diff renders from size, hash and the binary flag alone, so
// the cached hash is used and the file is not read. Such an entry has no
// chunk list; it is always a Modified change at its own path, which rename
// detection (Added/Deleted pairs only) never compares. A modified text file
// is hashed, as its content is needed for the hunks anyway.
func (d *Diff) scanFile(root, p string, old diff.Entry, tracked bool, statCache map[string]clientDomain.StatEntry, noCache bool) (diff.Entry, []byte, bool, error) {
	fp := diskPath(root, p)
	info, err := os.Stat(fp)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return diff.Entry{}, nil, false, nil
		}
		return diff.Entry{}, nil, false, fmt.Errorf("stat %s: %w", displayPath(root, p), err)
	}
	if tracked && !noCache {
		if entry, cached := statCache[p]; cached && statMatches(entry, info) {
			mode := trackedModeFromPerm(info.Mode(), old.Mode)
			if entry.Hash == old.Hash {
				old.Mode = mode
				return old, nil, true, nil
			}
			binary, err := probeBinaryFile(fp)
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return diff.Entry{}, nil, false, fmt.Errorf("read %s: %w", displayPath(root, p), err)
			}
			if err == nil && binary {
				return diff.Entry{
					Path:      p,
					Mode:      mode,
					SizeBytes: info.Size(),
					IsBinary:  true,
					Encoding:  chunker.EncodingRaw,
					Hash:      entry.Hash,
				}, nil, true, nil
			}
		}
	}
	encoding := ""
	if tracked {
		encoding = storedEncoding(old.Encoding)
	}
	hash := d.hashFile
	if hash == nil {
		hash = hashWorkingFile
	}
	hf, err := hash(fp, p, info.Size(), encoding)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return diff.Entry{}, nil, false, nil
		}
		return diff.Entry{}, nil, false, fmt.Errorf("read %s: %w", displayPath(root, p), err)
	}
	hashes, sizes := chunkHashesAndSizes(hf.chunks)
	mode := serverModeFromPerm(info.Mode())
	if tracked {
		mode = trackedModeFromPerm(info.Mode(), old.Mode)
	}
	return diff.Entry{
		Path:        p,
		Mode:        mode,
		SizeBytes:   hf.size,
		IsBinary:    hf.isBinary,
		Encoding:    hf.encoding,
		Hash:        hf.hash,
		ChunkHashes: hashes,
		ChunkSizes:  sizes,
	}, hf.inline, true, nil
}

// probeBinaryFile classifies a working file from its head, the way the stat
// cache's hash was classified (hashWorkingLayout).
func probeBinaryFile(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer func() { _ = f.Close() }()
	return chunker.ProbeBinary(f)
}

func snapshotEntries(snapshot *clientDomain.Snapshot, opts DiffOptions, staged map[string]bool) map[string]diff.Entry {
	out := make(map[string]diff.Entry, len(snapshot.Files))
	for _, f := range snapshot.Files {
		if opts.Staged && !staged[f.Path] {
			continue
		}
		if !pathMatches(f.Path, opts.Paths) {
			continue
		}
		mode := f.Mode
		if mode == 0 {
			mode = 2
		}
		out[f.Path] = diff.Entry{
			Path:        f.Path,
			Mode:        mode,
			SizeBytes:   f.SizeBytes,
			IsBinary:    f.IsBinary,
			Encoding:    f.Encoding,
			Hash:        f.Hash,
			ChunkHashes: f.Chunks,
		}
	}
	return out
}

func filterEntries(entries map[string]diff.Entry, filters []string) map[string]diff.Entry {
	if len(filters) == 0 {
		return entries
	}
	out := make(map[string]diff.Entry)
	for p, e := range entries {
		if pathMatches(p, filters) {
			out[p] = e
		}
	}
	return out
}

// normalizeFilter is the form pathMatches compares a path filter in; ""
// matches everything.
func normalizeFilter(f string) string {
	return strings.Trim(strings.TrimPrefix(filepath.ToSlash(f), "./"), "/")
}

// isScoped reports whether path filters narrow a diff: there is at least one
// and none of them is the root.
func isScoped(filters []string) bool {
	for _, f := range filters {
		if normalizeFilter(f) == "" {
			return false
		}
	}
	return len(filters) > 0
}

func pathMatches(path string, filters []string) bool {
	if len(filters) == 0 {
		return true
	}
	for _, f := range filters {
		f = normalizeFilter(f)
		if f == "" || path == f || strings.HasPrefix(path, f+"/") {
			return true
		}
	}
	return false
}

// serverModeFromPerm classifies a working-copy permission with the shared bit
// rule the push transport also uses, so status and push cannot drift apart.
func serverModeFromPerm(perm os.FileMode) int {
	return serverDomain.ClassifyPerm(perm)
}

// diskHasExecBit is whether a working file's permission carries an executable
// bit. Windows has none: Go reports every file there as 0666 or 0444 and a
// Chmod to 0755 drops the bit.
const diskHasExecBit = runtime.GOOS != "windows"

// trackedModeFromPerm classifies a tracked file's permission, ignoring what is
// not a change the user made: a removed write bit on a file tracked as
// writable (an engine plugin's read-only lock guard), and a missing executable
// bit where the disk cannot hold one.
func trackedModeFromPerm(perm os.FileMode, tracked int) int {
	return trackedMode(perm, tracked, diskHasExecBit)
}

func trackedMode(perm os.FileMode, tracked int, hasExecBit bool) int {
	if tracked == serverDomain.FileModeClassExecutable && !hasExecBit {
		return tracked
	}
	mode := serverModeFromPerm(perm)
	if mode == serverDomain.FileModeClassReadOnly && normalizedMode(tracked) != serverDomain.FileModeClassReadOnly {
		return serverDomain.FileModeClassReadWrite
	}
	return mode
}

// pushPerm restores the bits trackedModeFromPerm ignores, so a push records
// the tracked mode: the owner write bit of a file tracked as writable, and the
// executable bits where the disk cannot hold them.
func pushPerm(perm os.FileMode, tracked int) os.FileMode {
	return pushedPerm(perm, tracked, diskHasExecBit)
}

func pushedPerm(perm os.FileMode, tracked int, hasExecBit bool) os.FileMode {
	if tracked == serverDomain.FileModeClassExecutable && !hasExecBit {
		perm |= 0o111
	}
	if tracked != 0 && tracked != serverDomain.FileModeClassReadOnly && perm&0o222 == 0 {
		return perm | 0o200
	}
	return perm
}
