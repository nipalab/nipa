package usecase

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	clientDomain "github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/externals"
	"github.com/nipalab/nipa/internal/snow"
)

// Externals modes for clone, update, switch and `nipa externals sync`
// (docs/EXTERNALS.md 4.5): none skips the externals step, default syncs every
// entry but the optional ones not checked out yet, all includes those too.
const (
	ExternalsNone    = "none"
	ExternalsDefault = "default"
	ExternalsAll     = "all"
)

// maxExternalsDepth is how deep externals may nest (an external's own
// .nipaexternals counts one level down).
const maxExternalsDepth = 8

// ParseExternalsMode validates an --externals value; "" is the default mode.
func ParseExternalsMode(mode string) (string, error) {
	switch strings.TrimSpace(mode) {
	case "", ExternalsDefault:
		return ExternalsDefault, nil
	case ExternalsNone:
		return ExternalsNone, nil
	case ExternalsAll:
		return ExternalsAll, nil
	default:
		return "", clientDomain.NewUserError(fmt.Sprintf("invalid --externals value %q: expected none, default or all", mode))
	}
}

// ExternalsClient is the server API the externals usecase uses on one host:
// what Repo (clone, branch heads) and Update (switch, update, tags) need.
type ExternalsClient interface {
	repoInterface
	updateClient
}

// ExternalsLocalRepo is the local repository the externals usecase opens for
// the parent and for every nested working copy (one per opened folder).
type ExternalsLocalRepo interface {
	localRepo
	updateLocalRepo
	WorkingCopyRepo
	Close() error
	SnapshotFile(p string) (clientDomain.SnapshotFile, bool, error)
	TracksUnder(dir string) (bool, error)
	ListShelves() ([]clientDomain.Shelf, error)
	LoadExternalsState() (*clientDomain.ExternalsState, error)
	SaveExternalsState(state *clientDomain.ExternalsState) error
}

// ExternalsConn is one connection to the server of an external: its client
// and the Auth that logs in over it.
type ExternalsConn struct {
	Client ExternalsClient
	Auth   *Auth
	Close  func() error
}

// ExternalsConnector opens a connection to origin (scheme://host[:port]).
type ExternalsConnector func(ctx context.Context, origin string) (*ExternalsConn, error)

// Externals syncs and edits the externals of a working copy
// (docs/EXTERNALS.md): every external is an ordinary nested working copy,
// brought to its declared pin by the Repo and Update usecases run on its
// folder, with a connection per server.
type Externals struct {
	newLocal func() ExternalsLocalRepo
	connect  ExternalsConnector
	now      func() time.Time
	// newOps builds the per-run operations on nested copies (a test seam;
	// nil uses the connector).
	newOps func(progress []DownloadProgress) externalOps
}

// NewExternals returns the externals usecase. newLocal opens a fresh local
// repository; connect dials an external's server.
func NewExternals(newLocal func() ExternalsLocalRepo, connect ExternalsConnector) *Externals {
	return &Externals{newLocal: newLocal, connect: connect, now: time.Now}
}

// ExternalsSyncOptions controls an externals sync.
type ExternalsSyncOptions struct {
	// Mode is ExternalsDefault, ExternalsAll or ExternalsNone ("" is the
	// default).
	Mode string
	// Force overwrites local changes in the nested copies a sync switches or
	// updates, like `nipa update --force`.
	Force bool
	// Paths limits the sync to these mount paths of the parent (their own
	// externals are synced too); none means every entry.
	Paths []string
	// Progress receives the download progress of the nested operations.
	Progress DownloadProgress
	// Report is called once per external as it is done.
	Report func(ExternalResult)
	// Warn is called for non-fatal remarks (a locally modified
	// .nipaexternals, unknown options, a tag that moved).
	Warn func(string)
}

// External sync actions (ExternalResult.Action).
const (
	ExternalCloned         = "cloned"
	ExternalSwitched       = "switched"
	ExternalUpdated        = "updated"
	ExternalUpToDate       = "up to date"
	ExternalSkippedOpt     = "skipped (optional)"
	ExternalSkippedSparse  = "skipped (outside the sparse checkout)"
	ExternalMoved          = "moved"
	ExternalRemoved        = "removed"
	ExternalKept           = "kept"
	ExternalReplaced       = "replaced"
	ExternalPinned         = "pinned"
	ExternalAlreadyPinned  = "already pinned"
	ExternalFailed         = "failed"
	externalsFileErrorPath = externals.FileName
)

// ExternalResult is what the externals step did to one external.
type ExternalResult struct {
	// Path is the mount path from the top working copy
	// (third_party/engine, or third_party/engine/sub for a nested one).
	Path   string
	Action string
	// Commit is the commit the nested copy is at afterwards, when known.
	Commit string
	// Detail adds context to the action (why a copy was kept or moved).
	Detail string
	Err    error
}

// Message is the progress line text after "external <path>: ".
func (r ExternalResult) Message() string {
	if r.Err != nil {
		return "error: " + r.Err.Error()
	}
	msg := r.Action
	switch r.Action {
	case ExternalCloned:
		if r.Commit != "" {
			msg += " at " + r.Commit
		}
	case ExternalSwitched, ExternalUpdated, ExternalReplaced, ExternalPinned:
		if r.Commit != "" {
			msg += " to " + r.Commit
		}
	}
	if r.Detail != "" {
		msg += " (" + r.Detail + ")"
	}
	return msg
}

// ExternalsSyncError is returned after every external was tried when some
// could not be synced. The parent operation is not affected.
type ExternalsSyncError struct {
	Failed []ExternalResult
}

func (e *ExternalsSyncError) Error() string {
	noun := "externals"
	if len(e.Failed) == 1 {
		noun = "external"
	}
	parts := make([]string, 0, len(e.Failed))
	for _, f := range e.Failed {
		parts = append(parts, f.Path+": "+f.Err.Error())
	}
	return fmt.Sprintf("%d %s not synced: %s", len(e.Failed), noun, strings.Join(parts, "; "))
}

// externalClone asks a nested clone: of res at root (a working root) with
// sparse prefixes (relative to root), detached at commitID with head when
// commitID is set, else on branch.
type externalClone struct {
	res      externals.Resolved
	branch   string
	root     string
	commitID string
	head     clientDomain.HeadRef
	sparse   []string
	target   string
}

// externalOps are the operations a sync runs on nested working copies and
// on the external's server. One value serves one run.
type externalOps interface {
	clone(ctx context.Context, req externalClone) error
	switchCommit(ctx context.Context, res externals.Resolved, target, commit string, force bool) error
	switchTag(ctx context.Context, res externals.Resolved, target, tag string, force bool) error
	switchBranch(ctx context.Context, res externals.Resolved, target, branch string, force bool) error
	update(ctx context.Context, res externals.Resolved, target string, force bool) (UpdateResult, error)
	setSparse(target string, sparse []string) error
	// branchHead resolves branch ("" for the default branch) to its name
	// and head commit id.
	branchHead(ctx context.Context, res externals.Resolved, branch string) (string, string, error)
	tagCommit(ctx context.Context, res externals.Resolved, tag string) (string, error)
	close()
}

func (x *Externals) ops(progress DownloadProgress) externalOps {
	var p []DownloadProgress
	if progress != nil {
		p = []DownloadProgress{progress}
	}
	if x.newOps != nil {
		return x.newOps(p)
	}
	return &hostOps{x: x, progress: p, conns: map[string]hostConn{}}
}

// externalsRun is one sync: its options, operations and collected results.
type externalsRun struct {
	x       *Externals
	ops     externalOps
	opts    ExternalsSyncOptions
	results []ExternalResult
}

func (run *externalsRun) report(r ExternalResult) {
	run.results = append(run.results, r)
	if run.opts.Report != nil {
		run.opts.Report(r)
	}
}

func (run *externalsRun) warn(msg string) {
	if run.opts.Warn != nil {
		run.opts.Warn(msg)
	}
}

func (run *externalsRun) failure() error {
	var failed []ExternalResult
	for _, r := range run.results {
		if r.Err != nil {
			failed = append(failed, r)
		}
	}
	if len(failed) == 0 {
		return nil
	}
	return &ExternalsSyncError{Failed: failed}
}

// Sync brings the nested working copies of the working copy at root to its
// .nipaexternals (docs/EXTERNALS.md 4.5), recursing into each external's own
// file. It runs after the parent operation succeeded and never changes the
// parent's files. Each external is synced on its own: failures are reported
// and collected into an *ExternalsSyncError returned at the end.
func (x *Externals) Sync(ctx context.Context, root string, opts ExternalsSyncOptions) ([]ExternalResult, error) {
	mode, err := ParseExternalsMode(opts.Mode)
	if err != nil {
		return nil, err
	}
	if mode == ExternalsNone {
		return nil, nil
	}
	opts.Mode = mode
	run := &externalsRun{x: x, ops: x.ops(opts.Progress), opts: opts}
	defer run.ops.close()
	only, err := normalizeExternalPaths(opts.Paths)
	if err != nil {
		return nil, err
	}
	if err := run.level(ctx, root, "", nil, 0, only); err != nil {
		return run.results, err
	}
	return run.results, run.failure()
}

func normalizeExternalPaths(paths []string) (map[string]bool, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	out := make(map[string]bool, len(paths))
	for _, p := range paths {
		n, err := domain.NormalizePathPrefix(filepath.ToSlash(p))
		if err != nil {
			return nil, clientDomain.NewUserError(err.Error())
		}
		if n == "" {
			return nil, clientDomain.NewUserError(fmt.Sprintf("%q is not an external path", p))
		}
		out[n] = true
	}
	return out, nil
}

// parentLevel is an opened working copy whose externals a sync or an edit
// works on.
type parentLevel struct {
	lr     ExternalsLocalRepo
	root   string
	cfg    *clientDomain.Config
	unlock func()
}

func (p *parentLevel) close() {
	p.unlock()
	_ = p.lr.Close()
}

// openParent opens the working copy at root under its shared lock.
func (x *Externals) openParent(root string) (*parentLevel, error) {
	lr := x.newLocal()
	if err := lr.Init(root); err != nil {
		_ = lr.Close()
		return nil, err
	}
	unlock, err := lockShared(lr)
	if err != nil {
		_ = lr.Close()
		return nil, err
	}
	cfg, err := lr.LoadConfig()
	if err != nil {
		unlock()
		_ = lr.Close()
		return nil, err
	}
	return &parentLevel{lr: lr, root: root, cfg: cfg, unlock: unlock}, nil
}

// level syncs the externals declared by the working copy at root. prefix is
// root's path from the top working copy ("" or "a/b/"), chain the external
// keys from the top down to root (cycle detection), depth root's nesting.
func (run *externalsRun) level(ctx context.Context, root, prefix string, chain []string, depth int, only map[string]bool) error {
	p, err := run.x.openParent(root)
	if err != nil {
		if depth == 0 {
			return err
		}
		run.report(ExternalResult{Path: strings.TrimSuffix(prefix, "/"), Action: ExternalFailed, Err: err})
		return nil
	}
	defer p.close()
	if !workingRootOf(root).IsIdentity() {
		// A re-rooted copy holds no root .nipaexternals of its project.
		return nil
	}
	if depth == 0 {
		chain = []string{externalKeyOfURL(p.cfg.Url)}
	}
	file, ok := run.readFile(p, prefix)
	if !ok {
		return nil
	}
	state, err := p.lr.LoadExternalsState()
	if err != nil {
		return err
	}
	declared := map[string]bool{}
	for _, e := range file.Entries() {
		declared[e.Path] = true
	}
	for path := range only {
		if !declared[path] {
			if _, had := state.Entries[path]; !had {
				return clientDomain.NewUserError(fmt.Sprintf("%q is not an external of this working copy", path)).
					WithHint("list them", "nipa externals")
			}
		}
	}
	for _, e := range file.Entries() {
		if only != nil && !only[e.Path] {
			continue
		}
		nested := run.entry(ctx, p, prefix, chain, depth, e, state)
		if nested != "" {
			res, _ := e.Resolve(p.cfg.Url)
			if err := run.level(ctx, nested, prefix+e.Path+"/", append(slices.Clone(chain), externalKey(res)), depth+1, nil); err != nil {
				run.report(ExternalResult{Path: prefix + e.Path, Action: ExternalFailed, Err: err})
			}
		}
	}
	gone := make([]string, 0, len(state.Entries))
	for path := range state.Entries {
		if !declared[path] && (only == nil || only[path]) {
			gone = append(gone, path)
		}
	}
	sort.Strings(gone)
	for _, path := range gone {
		run.removed(ctx, p, prefix, path, state)
	}
	return p.lr.SaveExternalsState(state)
}

// readFile parses root's .nipaexternals as the sync's source of truth: the
// working file (after the parent sync it holds the synced commit's version).
// A file with local changes is still used, with a warning; a tracked file
// missing from disk stops the level (nothing is removed); a malformed one is
// reported as a failure. No file declares nothing.
func (run *externalsRun) readFile(p *parentLevel, prefix string) (*externals.File, bool) {
	file, warnings, err := readExternalsFile(p.root, p.lr)
	for _, w := range warnings {
		run.warn(prefix + w)
	}
	if err != nil {
		run.report(ExternalResult{Path: prefix + externalsFileErrorPath, Action: ExternalFailed, Err: err})
		return nil, false
	}
	return file, true
}

// readExternalsFile reads and parses root's .nipaexternals. The warnings are
// relative to root ("<file>: ..."): a working file that differs from the
// tracked one, unknown options.
func readExternalsFile(root string, lr ExternalsLocalRepo) (*externals.File, []string, error) {
	var warnings []string
	tracked, isTracked, err := lr.SnapshotFile(externals.FileName)
	if err != nil {
		return nil, nil, err
	}
	data, err := os.ReadFile(filepath.Join(root, externals.FileName))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if isTracked {
			return nil, nil, clientDomain.NewUserError(externals.FileName+" is tracked but missing from the working copy; externals not synced").
				WithHint("restore it", "nipa restore "+externals.FileName)
		}
		file, _ := externals.Parse(nil)
		return file, nil, nil
	case err != nil:
		return nil, nil, err
	}
	if isTracked {
		hash, herr := hashWorkingPath(root, externals.FileName, storedEncoding(tracked.Encoding))
		if herr == nil && hash != tracked.Hash {
			warnings = append(warnings, externals.FileName+" has local changes; the externals follow the working file")
		}
	}
	file, err := externals.Parse(data)
	if err != nil {
		return nil, warnings, externalsParseError(err)
	}
	for _, w := range file.Warnings() {
		warnings = append(warnings, w.String())
	}
	return file, warnings, nil
}

func externalsParseError(err error) error {
	var pe *externals.ParseError
	if errors.As(err, &pe) {
		return clientDomain.NewUserError(pe.Error()).
			WithHint("fix the file", "nipa externals")
	}
	return err
}

// wantState is the state an entry asks for once applied.
func wantState(e externals.Entry, res externals.Resolved, now time.Time) clientDomain.ExternalState {
	return clientDomain.ExternalState{
		URL:       res.URL,
		Commit:    e.Commit,
		Tag:       e.Tag,
		Branch:    e.Branch,
		Float:     e.Float,
		Root:      e.Root,
		Sparse:    slices.Clone(e.Sparse),
		Optional:  e.Optional,
		AppliedAt: now.Unix(),
	}
}

// entry syncs one external and returns its folder when its own externals
// are to be synced next ("" otherwise). It records the outcome in state.
func (run *externalsRun) entry(ctx context.Context, p *parentLevel, prefix string, chain []string, depth int, e externals.Entry, state *clientDomain.ExternalsState) string {
	full := prefix + e.Path
	fail := func(err error) string {
		run.report(ExternalResult{Path: full, Action: ExternalFailed, Err: err})
		return ""
	}
	res, err := e.Resolve(p.cfg.Url)
	if err != nil {
		return fail(clientDomain.NewUserError(err.Error()))
	}
	if !inSparseSet(p.cfg.Sparse, e.Path) {
		run.report(ExternalResult{Path: full, Action: ExternalSkippedSparse})
		return ""
	}
	if err := checkParentTracks(p.lr, e.Path); err != nil {
		return fail(err)
	}
	// A mount point that is itself a link (to a folder outside or inside the
	// working copy, or dangling) is refused before anything is read through
	// it: opening the copy behind it would write there, and a sync never
	// clones, switches, updates, replaces or recurses through it.
	link, err := guardNestedTarget(p.root, e.Path, "sync")
	if err == nil && link != "" {
		err = refusedLinkError("sync", e.Path, e.Path, link)
	}
	if err != nil {
		return fail(err)
	}
	if depth+1 > maxExternalsDepth {
		return fail(clientDomain.NewUserError(fmt.Sprintf("externals nest deeper than %d levels", maxExternalsDepth)))
	}
	key := externalKey(res)
	if slices.Contains(chain, key) {
		return fail(clientDomain.NewUserError(fmt.Sprintf("external cycle: %s includes itself (%s)", res.URL, strings.Join(append(slices.Clone(chain), key), " -> "))))
	}
	target := filepath.Join(p.root, filepath.FromSlash(e.Path))
	want := wantState(e, res, run.x.now())
	prev, had := state.Entries[e.Path]
	nested, err := inspectNested(run.x.newLocal, target)
	if err != nil {
		return fail(err)
	}

	if nested == nil {
		if e.Optional && run.opts.Mode != ExternalsAll {
			// Deleting a checked-out optional external drops it again.
			delete(state.Entries, e.Path)
			run.report(ExternalResult{Path: full, Action: ExternalSkippedOpt})
			return ""
		}
		return run.cloneEntry(ctx, full, target, e, res, want, state, ExternalCloned, "")
	}
	if !sameProject(nested.cfg.Url, res) || nested.cfg.Root != e.Root {
		if had && !prev.SameSource(want) {
			if reason, err := nestedRemovable(ctx, run.x.newLocal, p.root, e.Path); err != nil || reason != "" {
				if err == nil {
					err = clientDomain.NewUserError(fmt.Sprintf("its URL or root changed, but the checked-out copy has %s; kept", reason)).
						WithHint("push or discard them, then sync again", "nipa externals sync "+e.Path)
				}
				return fail(err)
			}
			if err := deleteNestedCopy(p.root, e.Path); err != nil {
				return fail(err)
			}
			return run.cloneEntry(ctx, full, target, e, res, want, state, ExternalReplaced, "")
		}
		return fail(clientDomain.NewUserError(fmt.Sprintf("%s holds a working copy of %s, not %s", e.Path, describeNested(nested.cfg), describeWant(res, e.Root))).
			WithHint("move that folder away, then sync again", "nipa externals sync "+e.Path))
	}
	pinChanged := !had || !prev.SamePin(want)
	sparseChanged := (had && !prev.SameSparse(want)) || (!had && len(want.Sparse) > 0)
	moved := !pinChanged && movedFrom(nested, e, prev)
	if moved {
		want.CheckedOut = prev.CheckedOut
		want.AppliedAt = prev.AppliedAt
		// Nothing is applied to a moved copy: keep the sparse set last
		// applied, so a sparse= change is still applied by a later sync.
		want.Sparse = prev.Sparse
		state.Entries[e.Path] = want
		run.report(ExternalResult{Path: full, Action: ExternalMoved, Commit: nested.commitID(), Detail: "checked out by you; left alone, nipa externals pin records it"})
		return target
	}
	if sparseChanged {
		if err := run.ops.setSparse(target, nestedSparse(e, res)); err != nil {
			return fail(err)
		}
	}
	action, detail, err := run.apply(ctx, target, e, res, nested, pinChanged, sparseChanged)
	if err != nil {
		run.recordError(state, e.Path, want, prev, had, err)
		return fail(err)
	}
	after, err := inspectNested(run.x.newLocal, target)
	if err != nil {
		return fail(err)
	}
	if after != nil {
		want.CheckedOut = after.commitID()
	}
	state.Entries[e.Path] = want
	run.report(ExternalResult{Path: full, Action: action, Commit: want.CheckedOut, Detail: detail})
	return target
}

// apply brings an existing nested copy of the right project to e's pin.
func (run *externalsRun) apply(ctx context.Context, target string, e externals.Entry, res externals.Resolved, nested *nestedCopy, pinChanged, sparseChanged bool) (string, string, error) {
	force := run.opts.Force
	switch {
	case e.Pinned():
		if !nested.atCommit(e.Commit) {
			return ExternalSwitched, "", run.ops.switchCommit(ctx, res, target, e.Commit, force)
		}
		if sparseChanged {
			_, err := run.ops.update(ctx, res, target, force)
			return ExternalUpdated, "sparse set changed", err
		}
		return ExternalUpToDate, "", nil
	case e.Float:
		if !nested.onBranch(e.Branch) {
			return ExternalSwitched, "branch " + e.Branch, run.ops.switchBranch(ctx, res, target, e.Branch, force)
		}
		result, err := run.ops.update(ctx, res, target, force)
		if err != nil {
			return "", "", err
		}
		if result.UpToDate && !sparseChanged {
			return ExternalUpToDate, "", nil
		}
		return ExternalUpdated, "branch " + e.Branch, nil
	default: // tag-only
		if pinChanged || !nested.atTag(e.Tag) {
			return ExternalSwitched, "tag " + e.Tag, run.ops.switchTag(ctx, res, target, e.Tag, force)
		}
		commit, err := run.ops.tagCommit(ctx, res, e.Tag)
		if err != nil {
			return "", "", err
		}
		if !nested.atCommit(commit) {
			return ExternalSwitched, "tag " + e.Tag + " moved", run.ops.switchTag(ctx, res, target, e.Tag, force)
		}
		if sparseChanged {
			_, err := run.ops.update(ctx, res, target, force)
			return ExternalUpdated, "sparse set changed", err
		}
		return ExternalUpToDate, "", nil
	}
}

// recordError keeps the failure in the state so a cheap list can name it.
// The previously applied pin is kept when there was one: the next sync then
// still sees the file's change.
func (run *externalsRun) recordError(state *clientDomain.ExternalsState, path string, want, prev clientDomain.ExternalState, had bool, err error) {
	rec := want
	if had {
		rec = prev
	} else {
		rec.Commit, rec.Tag, rec.Branch, rec.Float = "", "", "", false
		rec.Sparse = nil
	}
	rec.Error = err.Error()
	rec.NoAccess = isNoAccess(err)
	state.Entries[path] = rec
}

// cloneEntry checks e out at target (missing or empty) and records it.
func (run *externalsRun) cloneEntry(ctx context.Context, full, target string, e externals.Entry, res externals.Resolved, want clientDomain.ExternalState, state *clientDomain.ExternalsState, action, detail string) string {
	if err := run.cloneNested(ctx, target, e, res); err != nil {
		prev, had := state.Entries[e.Path]
		run.recordError(state, e.Path, want, prev, had && prev.SameSource(want), err)
		run.report(ExternalResult{Path: full, Action: ExternalFailed, Err: err})
		return ""
	}
	after, err := inspectNested(run.x.newLocal, target)
	if err != nil {
		run.report(ExternalResult{Path: full, Action: ExternalFailed, Err: err})
		return ""
	}
	if after != nil {
		want.CheckedOut = after.commitID()
	}
	state.Entries[e.Path] = want
	run.report(ExternalResult{Path: full, Action: action, Commit: want.CheckedOut, Detail: detail})
	if e.Root != "" {
		// A re-rooted copy has no externals of its own.
		return ""
	}
	return target
}

// cloneNested clones the nested copy of e: detached at the pin (a base36
// commit id, or the commit the tag names), floating on its branch, or on the
// branch then switched to a hex pin.
func (run *externalsRun) cloneNested(ctx context.Context, target string, e externals.Entry, res externals.Resolved) error {
	req := externalClone{res: res, branch: e.Branch, root: e.Root, sparse: nestedSparse(e, res), target: target}
	switch {
	case e.Pinned() && isBase36Commit(e.Commit):
		id, _ := snow.ParseBase36(e.Commit)
		req.commitID = id.Base36()
		req.head = clientDomain.HeadRef{Kind: clientDomain.HeadKindCommit, Name: req.commitID}
		if e.Tag != "" {
			run.warnTagDrift(ctx, res, e, req.commitID)
		}
	case e.Pinned():
		branch, err := run.hexPinBranch(ctx, res, e.Branch)
		if err != nil {
			return err
		}
		req.branch = branch
		if err := run.ops.clone(ctx, req); err != nil {
			return err
		}
		return run.ops.switchCommit(ctx, res, target, e.Commit, run.opts.Force)
	case !e.Float:
		commit, err := run.ops.tagCommit(ctx, res, e.Tag)
		if err != nil {
			return err
		}
		req.commitID = commit
		req.head = clientDomain.HeadRef{Kind: clientDomain.HeadKindTag, Name: e.Tag}
	}
	return run.ops.clone(ctx, req)
}

// hexPinBranch is the branch a hex pin is cloned on (and its hash searched
// in): branch= while it has a commit; the default branch ("") when it is
// empty, gone (404) or not given, since next to a pin it is informational.
func (run *externalsRun) hexPinBranch(ctx context.Context, res externals.Resolved, branch string) (string, error) {
	if branch == "" {
		return "", nil
	}
	_, head, err := run.ops.branchHead(ctx, res, branch)
	switch {
	case err != nil && !isNotFound(err):
		return "", err
	case err != nil || head == "":
		return "", nil
	}
	return branch, nil
}

// warnTagDrift warns when a pinned entry's informational tag now names
// another commit (only when the entry is applied, so a sync with nothing to
// do costs no lookup).
func (run *externalsRun) warnTagDrift(ctx context.Context, res externals.Resolved, e externals.Entry, commit string) {
	tagged, err := run.ops.tagCommit(ctx, res, e.Tag)
	if err == nil && tagged != "" && tagged != commit {
		run.warn(fmt.Sprintf("external %s: tag %q now names commit %s, the pin is %s", e.Path, e.Tag, tagged, commit))
	}
}

// removed handles an entry that left the file: its nested copy is deleted
// when clean, kept and reported otherwise. The state forgets the entry once
// it is deleted or knowingly kept; a failure keeps it, so the next sync
// retries the removal.
func (run *externalsRun) removed(ctx context.Context, p *parentLevel, prefix, path string, state *clientDomain.ExternalsState) {
	full := prefix + path
	result, err := run.removeGone(ctx, p.root, path)
	if err != nil {
		run.report(ExternalResult{Path: full, Action: ExternalFailed, Err: err})
		return
	}
	delete(state.Entries, path)
	result.Path = full
	run.report(result)
}

func (run *externalsRun) removeGone(ctx context.Context, root, path string) (ExternalResult, error) {
	removed := ExternalResult{Action: ExternalRemoved, Detail: "no longer declared"}
	link, err := guardNestedTarget(root, path, "remove")
	if err != nil {
		return removed, err
	}
	if link == "" && !hasNestedConfig(filepath.Join(root, filepath.FromSlash(path))) {
		return removed, nil
	}
	reason, err := nestedRemovable(ctx, run.x.newLocal, root, path)
	if err != nil {
		return removed, err
	}
	if reason != "" {
		return ExternalResult{Action: ExternalKept, Detail: "no longer declared, but it has " + reason + "; delete the folder when done"}, nil
	}
	return removed, deleteNestedCopy(root, path)
}

// guardNestedTarget applies the working-copy write guard to the mount path
// below root: no folder between root and the mount point may be a symbolic
// link or junction (wherever it points), so nothing outside the working
// copy is synced into or deleted. It returns the kind of link the mount
// point itself is ("" for none): a sync refuses it, a deletion unlinks it and
// never follows it.
func guardNestedTarget(root, path, verb string) (string, error) {
	if err := newDirGuard(root).check(verb, path); err != nil {
		return "", err
	}
	info, err := os.Lstat(filepath.Join(root, filepath.FromSlash(path)))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return clientDomain.LinkKind(info.Mode()), nil
}

// nestedRemovable says what deleting the nested copy at path would lose ("":
// nothing). A mount point that is a link loses nothing: only the link goes.
func nestedRemovable(ctx context.Context, newLocal func() ExternalsLocalRepo, root, path string) (string, error) {
	link, err := guardNestedTarget(root, path, "remove")
	if err != nil || link != "" {
		return "", err
	}
	return nestedDirty(ctx, newLocal, filepath.Join(root, filepath.FromSlash(path)))
}

// deleteNestedCopy deletes the nested working copy mounted at path below
// root, through the write guard and an os.Root opened on root (so no link can
// lead the deletion out of the working copy): a mount point that is a link
// is unlinked, its target left alone; a folder is removed with everything in
// it (links inside are unlinked, never followed).
func deleteNestedCopy(root, path string) error {
	link, err := guardNestedTarget(root, path, "remove")
	if err != nil {
		return err
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	name := filepath.FromSlash(path)
	if link != "" {
		return r.Remove(name)
	}
	return r.RemoveAll(name)
}

// nestedCopy is what a sync reads of a nested working copy without hashing
// or network: its config and checked-out commit.
type nestedCopy struct {
	cfg    *clientDomain.Config
	commit *clientDomain.LocalCommit
}

func (n *nestedCopy) commitID() string {
	if n == nil || n.commit == nil {
		return ""
	}
	return n.commit.CommitID
}

// atCommit reports whether the checked-out commit is ref (a base36 id or a
// hex hash).
func (n *nestedCopy) atCommit(ref string) bool {
	if n.commit == nil || ref == "" {
		return false
	}
	if n.commit.CommitID == ref {
		return true
	}
	if id, err := snow.ParseBase36(ref); err == nil && n.commit.CommitID == id.Base36() {
		return true
	}
	return n.commit.CommitHash != "" && strings.EqualFold(n.commit.CommitHash, ref)
}

func (n *nestedCopy) atTag(tag string) bool {
	return n.cfg.Head != nil && n.cfg.Head.Kind == clientDomain.HeadKindTag && n.cfg.Head.Name == tag
}

func (n *nestedCopy) onBranch(branch string) bool {
	return n.cfg.Head == nil && n.cfg.Branch == branch
}

// movedFrom reports whether the user moved the nested copy away from what
// the last sync applied (prev) while the file kept the same pin.
func movedFrom(n *nestedCopy, e externals.Entry, prev clientDomain.ExternalState) bool {
	switch {
	case e.Pinned():
		return prev.CheckedOut != "" && n.commitID() != prev.CheckedOut
	case e.Float:
		return !n.onBranch(e.Branch)
	default:
		return !n.atTag(e.Tag)
	}
}

func hasNestedConfig(target string) bool {
	info, err := os.Stat(filepath.Join(target, nipaDir, "config"))
	return err == nil && info.Mode().IsRegular()
}

// inspectNested reads the nested working copy at target, nil when there is
// none (no .nipa/config: opening one would create it).
func inspectNested(newLocal func() ExternalsLocalRepo, target string) (*nestedCopy, error) {
	if !hasNestedConfig(target) {
		return nil, nil
	}
	lr := newLocal()
	defer func() { _ = lr.Close() }()
	if err := lr.Init(target); err != nil {
		return nil, err
	}
	cfg, err := lr.LoadConfig()
	if err != nil {
		return nil, err
	}
	commit, err := lr.LoadCommit()
	if err != nil {
		return nil, err
	}
	return &nestedCopy{cfg: cfg, commit: commit}, nil
}

// nestedDirty says what would be lost by deleting the nested copy at target
// (and every working copy below it): "" when nothing.
func nestedDirty(ctx context.Context, newLocal func() ExternalsLocalRepo, target string) (string, error) {
	var copies []string
	err := filepath.WalkDir(target, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			return nil
		}
		if d.Name() == nipaDir {
			return filepath.SkipDir
		}
		if hasNestedConfig(path) {
			copies = append(copies, path)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	for _, dir := range copies {
		reason, err := copyDirty(ctx, newLocal, dir)
		if err != nil || reason != "" {
			if reason != "" && dir != target {
				rel, _ := filepath.Rel(target, dir)
				reason += " in " + filepath.ToSlash(rel)
			}
			return reason, err
		}
	}
	return "", nil
}

func copyDirty(ctx context.Context, newLocal func() ExternalsLocalRepo, dir string) (string, error) {
	lr := newLocal()
	defer func() { _ = lr.Close() }()
	wc, err := NewWorkingCopy(lr, dir)
	if err != nil {
		return "", err
	}
	st, err := wc.status(ctx)
	if err != nil {
		return "", err
	}
	if st.Pending != "" {
		return "a pending " + st.Pending, nil
	}
	if statusDirty(st) {
		return "local changes", nil
	}
	shelves, err := lr.ListShelves()
	if err != nil {
		return "", err
	}
	if len(shelves) > 0 {
		return "shelves", nil
	}
	return "", nil
}

// checkParentTracks refuses an external path the parent tracks files at or
// under: they would be written into the nested copy's folder.
func checkParentTracks(lr ExternalsLocalRepo, path string) error {
	_, isFile, err := lr.SnapshotFile(path)
	if err != nil {
		return err
	}
	under, err := lr.TracksUnder(path)
	if err != nil {
		return err
	}
	if isFile || under {
		return clientDomain.NewUserError(fmt.Sprintf("the parent tracks files under %s; an external cannot be mounted there", path)).
			WithHint("stop tracking them in the parent first", "nipa add "+path+" && nipa push")
	}
	return nil
}

// inSparseSet reports whether the parent's sparse set reaches path: a prefix
// covers it or lies inside it. No sparse set reaches everything.
func inSparseSet(sparse []string, path string) bool {
	if len(sparse) == 0 {
		return true
	}
	for _, p := range sparse {
		if domain.PrefixCovers(p, path) || domain.PrefixCanDescend(p, path) {
			return true
		}
	}
	return false
}

// nestedSparse is the sparse set of an external's clone: sparse= (relative
// to root= when set), plus the URL path.
func nestedSparse(e externals.Entry, res externals.Resolved) []string {
	out := slices.Clone(e.Sparse)
	if res.Path != "" && !slices.Contains(out, res.Path) {
		out = append(out, res.Path)
	}
	return out
}

// externalKey identifies an external's target for cycle detection: host
// (lower case, no scheme), org, project and URL path.
func externalKey(res externals.Resolved) string {
	return strings.ToLower(res.Host) + "/" + res.Org + "/" + res.Project + "/" + res.Path
}

func externalKeyOfURL(raw string) string {
	nu, err := clientDomain.ParseNipaUrl(raw)
	if err != nil {
		return raw
	}
	return strings.ToLower(nu.Host) + "/" + nu.Org + "/" + nu.Project + "/" + nu.Path
}

// sameProject reports whether a nested copy cloned from nestedURL is of the
// resolved external (same host, org, project and URL path).
func sameProject(nestedURL string, res externals.Resolved) bool {
	return externalKeyOfURL(nestedURL) == externalKey(res)
}

func describeNested(cfg *clientDomain.Config) string {
	if cfg.Root != "" {
		return cfg.Url + " (root " + cfg.Root + ")"
	}
	return cfg.Url
}

func describeWant(res externals.Resolved, root string) string {
	if root != "" {
		return res.URL + " (root " + root + ")"
	}
	return res.URL
}

// isBase36Commit reports whether ref is a base36 commit id rather than a hex
// commit hash.
func isBase36Commit(ref string) bool {
	if _, err := domain.ParseHashHex(ref); err == nil {
		return false
	}
	id, err := snow.ParseBase36(ref)
	return err == nil && id > 0
}

// isNoAccess reports whether err is the external's server refusing the user:
// not logged in, no permission, or a project they cannot see.
func isNotFound(err error) bool {
	var de *clientDomain.Error
	if errors.As(err, &de) {
		return de.Code == 404
	}
	return domain.IsErrorNotFound(err)
}

func isNoAccess(err error) bool {
	var de *clientDomain.Error
	if errors.As(err, &de) {
		return de.Code == 401 || de.Code == 403 || de.Code == 404
	}
	return domain.IsErrorNoPermission(err) || domain.IsErrorNotFound(err)
}
