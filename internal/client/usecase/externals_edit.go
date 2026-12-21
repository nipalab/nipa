package usecase

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/nipalab/nipa/internal/client/boundary"
	clientDomain "github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/externals"
)

// ExternalAddRequest is `nipa externals add`.
type ExternalAddRequest struct {
	Path     string
	URL      string
	Branch   string
	Tag      string
	Commit   string
	Float    bool
	Root     string
	Sparse   []string
	Optional bool
}

// editLevel is the parent opened for an edit of its .nipaexternals.
type editLevel struct {
	*parentLevel
	file *externals.File
}

// openEdit opens the working copy at root for an edit of its externals
// file. Edits are refused while HEAD is detached (the staged change could
// not be pushed) and in a re-rooted copy (its .nipaexternals is not the
// project's).
func (x *Externals) openEdit(root string) (*editLevel, error) {
	p, err := x.openParent(root)
	if err != nil {
		return nil, err
	}
	fail := func(err error) (*editLevel, error) {
		p.close()
		return nil, err
	}
	if p.cfg.Head != nil {
		return fail(clientDomain.NewUserError(fmt.Sprintf("HEAD is detached at %s; edit the externals on a branch", p.cfg.Head.Describe())).
			WithHint("switch to a branch first", "nipa switch "+p.cfg.Branch))
	}
	if !workingRootOf(root).IsIdentity() {
		return fail(clientDomain.NewUserError("externals cannot be edited in a re-rooted working copy (nipa clone --root)"))
	}
	file, _, err := readExternalsFile(root, p.lr)
	if err != nil {
		return fail(err)
	}
	return &editLevel{parentLevel: p, file: file}, nil
}

// save writes the file and stages it. Only the lines that changed differ
// (externals.File keeps the others byte for byte).
func (l *editLevel) save(ctx context.Context) error {
	path := filepath.Join(l.root, externals.FileName)
	mode := os.FileMode(0o644)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}
	tmp := path + ".nipa-tmp"
	if err := os.WriteFile(tmp, l.file.Bytes(), mode); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	wc := &WorkingCopy{localRepo: l.lr, root: l.root}
	return wc.Add(ctx, []string{externals.FileName})
}

// Add declares a new external (docs/EXTERNALS.md 4.4): it validates the
// entry, resolves the pin (the head commit of the branch, or of the default
// branch, unless --commit/--tag/--float say otherwise; a tag also records the
// commit it names), appends the line, stages .nipaexternals, then checks the
// external out (even an optional one: adding it is the opt-in).
func (x *Externals) Add(ctx context.Context, root string, req ExternalAddRequest, opts ExternalsSyncOptions) (externals.Entry, []ExternalResult, error) {
	if err := checkAddFlags(req); err != nil {
		return externals.Entry{}, nil, err
	}
	l, err := x.openEdit(root)
	if err != nil {
		return externals.Entry{}, nil, err
	}
	e, err := x.prepareAdd(ctx, l, req, opts.Progress)
	if err == nil {
		err = l.save(ctx)
	}
	l.close()
	if err != nil {
		return externals.Entry{}, nil, err
	}
	opts.Mode = ExternalsAll
	opts.Paths = []string{e.Path}
	results, err := x.Sync(ctx, root, opts)
	return e, results, err
}

func checkAddFlags(req ExternalAddRequest) error {
	switch {
	case req.Tag != "" && (req.Commit != "" || req.Branch != ""):
		return clientDomain.NewUserError("--tag cannot be combined with --commit or --branch")
	case req.Float && (req.Commit != "" || req.Tag != ""):
		return clientDomain.NewUserError("--float follows a branch head; it cannot be combined with --commit or --tag")
	}
	return nil
}

// prepareAdd validates the request against the parent and resolves the pin,
// then sets the entry in the file (not written yet).
func (x *Externals) prepareAdd(ctx context.Context, l *editLevel, req ExternalAddRequest, progress DownloadProgress) (externals.Entry, error) {
	if len(req.Sparse) == 0 {
		req.Sparse = nil
	}
	e := externals.Entry{
		Path: filepath.ToSlash(req.Path), URL: req.URL, Branch: req.Branch, Tag: req.Tag, Commit: req.Commit,
		Float: req.Float, Root: req.Root, Sparse: req.Sparse, Optional: req.Optional,
	}
	if _, ok := l.file.Lookup(e.Path); ok {
		return e, clientDomain.NewUserError(fmt.Sprintf("%s is already an external", e.Path)).
			WithHint("change its pin with pin or bump, or remove it first", "nipa externals remove "+e.Path)
	}
	if err := validateShape(e); err != nil {
		return e, err
	}
	normalized, err := domain.NormalizePathPrefix(e.Path)
	if err != nil {
		return e, clientDomain.NewUserError(err.Error())
	}
	e.Path = normalized
	if err := checkAddBoundary(l.root, e.Path); err != nil {
		return e, err
	}
	// The sync that follows refuses a linked mount point; refuse it before
	// the line is written.
	link, err := guardNestedTarget(l.root, e.Path, "sync")
	if err == nil && link != "" {
		err = refusedLinkError("sync", e.Path, e.Path, link)
	}
	if err != nil {
		return e, err
	}
	if err := checkParentTracks(l.lr, e.Path); err != nil {
		return e, err
	}
	return x.resolveAndSet(ctx, l, e, progress)
}

// validateShape validates an entry's path, URL and options with a
// placeholder pin, before any network call; the real pin replaces it.
func validateShape(e externals.Entry) error {
	probe := e
	if !probe.Pinned() && !probe.Float && probe.Tag == "" {
		probe.Commit = "1"
	}
	if probe.Float && probe.Branch == "" {
		probe.Branch = "main"
	}
	if err := probe.Validate(); err != nil {
		return externalsParseError(err)
	}
	return nil
}

// resolveAndSet resolves e's pin (a given commit is kept; a tag records the
// commit it names; otherwise the head of the branch, or of the default
// branch, which a floating entry follows instead of pinning) and sets the
// entry in the file (not written yet).
func (x *Externals) resolveAndSet(ctx context.Context, l *editLevel, e externals.Entry, progress DownloadProgress) (externals.Entry, error) {
	res, err := e.Resolve(l.cfg.Url)
	if err != nil {
		return e, clientDomain.NewUserError(err.Error())
	}
	ops := x.ops(progress)
	defer ops.close()
	switch {
	case e.Commit != "":
	case e.Tag != "":
		commit, err := ops.tagCommit(ctx, res, e.Tag)
		if err != nil {
			return e, err
		}
		e.Commit = commit
	default:
		name, commit, err := ops.branchHead(ctx, res, e.Branch)
		if err != nil {
			return e, err
		}
		e.Branch = name
		if !e.Float {
			if commit == "" {
				return e, clientDomain.NewUserError(fmt.Sprintf("branch %q of %s has no commit to pin", name, res.URL)).
					WithHint("push a first commit there, or follow the branch", "nipa externals add --float "+e.Path+" "+e.URL)
			}
			e.Commit = commit
		}
	}
	if err := l.file.Set(e); err != nil {
		return e, externalsParseError(err)
	}
	set, _ := l.file.Lookup(e.Path)
	return set, nil
}

// Edit rewrites the external mounted at req.Path in place: its URL, version
// (resolved like Add; a commit given with a tag keeps both, so an unchanged
// pin is written back as it was), root, sparse set and optional flag all come
// from req,
// options this version does not understand are kept. It stages
// .nipaexternals, then syncs that external in the default mode, so an
// optional entry that was not checked out stays so, and a copy whose URL or
// root changed is replaced when clean (docs/EXTERNALS.md 4.5.1).
func (x *Externals) Edit(ctx context.Context, root string, req ExternalAddRequest, opts ExternalsSyncOptions) (externals.Entry, []ExternalResult, error) {
	// Unlike add, a tag may stay next to its commit (an unchanged pin
	// written back as it was).
	if req.Float && (req.Commit != "" || req.Tag != "") {
		return externals.Entry{}, nil, clientDomain.NewUserError("--float follows a branch head; it cannot be combined with --commit or --tag")
	}
	l, err := x.openEdit(root)
	if err != nil {
		return externals.Entry{}, nil, err
	}
	e, err := x.prepareEdit(ctx, l, req, opts.Progress)
	if err == nil {
		err = l.save(ctx)
	}
	l.close()
	if err != nil {
		return externals.Entry{}, nil, err
	}
	opts.Mode = ExternalsDefault
	opts.Paths = []string{e.Path}
	results, err := x.Sync(ctx, root, opts)
	return e, results, err
}

func (x *Externals) prepareEdit(ctx context.Context, l *editLevel, req ExternalAddRequest, progress DownloadProgress) (externals.Entry, error) {
	old, ok := l.file.Lookup(filepath.ToSlash(req.Path))
	if !ok {
		return externals.Entry{}, clientDomain.NewUserError(fmt.Sprintf("%s is not an external of this working copy", req.Path)).
			WithHint("list them", "nipa externals")
	}
	if len(req.Sparse) == 0 {
		req.Sparse = nil
	}
	e := externals.Entry{
		Path: old.Path, URL: req.URL, Branch: req.Branch, Tag: req.Tag, Commit: req.Commit,
		Float: req.Float, Root: req.Root, Sparse: req.Sparse, Optional: req.Optional, Unknown: old.Unknown,
	}
	if err := validateShape(e); err != nil {
		return e, err
	}
	return x.resolveAndSet(ctx, l, e, progress)
}

// checkAddBoundary refuses a mount path inside an existing boundary (a
// declared external or a nested working copy). A nested copy exactly at the
// path is allowed: the sync adopts it when it is of the same project.
func checkAddBoundary(root, path string) error {
	set := boundary.Load(root)
	b, inside := set.Covering(path)
	if !inside || (b == path && hasNestedConfig(filepath.Join(root, filepath.FromSlash(path)))) {
		return nil
	}
	return set.Check(path)
}

// Remove drops the external mounted at path from the file and stages it. The
// nested copy is deleted when it is clean (no local changes, staged paths,
// shelves or pending merge/revert) unless keepFiles; otherwise it is kept and
// the result says why.
func (x *Externals) Remove(ctx context.Context, root, path string, keepFiles bool) (ExternalResult, error) {
	l, err := x.openEdit(root)
	if err != nil {
		return ExternalResult{}, err
	}
	defer l.close()
	norm, err := domain.NormalizePathPrefix(filepath.ToSlash(path))
	if err != nil || norm == "" {
		return ExternalResult{}, clientDomain.NewUserError(fmt.Sprintf("%q is not an external path", path))
	}
	if !l.file.Remove(norm) {
		return ExternalResult{}, clientDomain.NewUserError(fmt.Sprintf("%s is not an external of this working copy", norm)).
			WithHint("list them", "nipa externals")
	}
	// The nested copy is checked and deleted before the file and state
	// change, so a refused or failed deletion leaves the entry declared.
	result, err := x.removeNested(ctx, root, norm, keepFiles)
	if err != nil {
		return result, err
	}
	if err := l.save(ctx); err != nil {
		return result, err
	}
	state, err := l.lr.LoadExternalsState()
	if err != nil {
		return result, err
	}
	delete(state.Entries, norm)
	return result, l.lr.SaveExternalsState(state)
}

// removeNested deletes the nested copy mounted at path for Remove: kept with
// keepFiles or when it has something to lose, deleted (or only unlinked)
// otherwise.
func (x *Externals) removeNested(ctx context.Context, root, path string, keepFiles bool) (ExternalResult, error) {
	result := ExternalResult{Path: path, Action: ExternalRemoved}
	target := filepath.Join(root, filepath.FromSlash(path))
	if keepFiles {
		if hasNestedConfig(target) {
			result.Action, result.Detail = ExternalKept, "--keep-files; the folder stays as an undeclared working copy"
		}
		return result, nil
	}
	link, err := guardNestedTarget(root, path, "remove")
	if err != nil {
		return result, err
	}
	if link == "" && !hasNestedConfig(target) {
		return result, nil
	}
	reason, err := nestedRemovable(ctx, x.newLocal, root, path)
	if err != nil {
		return result, err
	}
	if reason != "" {
		result.Action, result.Detail = ExternalKept, "it has "+reason+"; delete the folder when done"
		return result, nil
	}
	return result, deleteNestedCopy(root, path)
}

// selectEntries returns the entries named by paths (every entry when none),
// refusing a path that is not declared.
func selectEntries(file *externals.File, paths []string, keep func(externals.Entry) bool) ([]externals.Entry, error) {
	if len(paths) == 0 {
		var out []externals.Entry
		for _, e := range file.Entries() {
			if keep == nil || keep(e) {
				out = append(out, e)
			}
		}
		return out, nil
	}
	out := make([]externals.Entry, 0, len(paths))
	for _, p := range paths {
		e, ok := file.Lookup(filepath.ToSlash(p))
		if !ok {
			return nil, clientDomain.NewUserError(fmt.Sprintf("%s is not an external of this working copy", p)).
				WithHint("list them", "nipa externals")
		}
		out = append(out, e)
	}
	return out, nil
}

// Pin writes each nested copy's checked-out commit as the entry's commit=
// (after you pushed inside the external) and stages the file. A floating
// entry becomes pinned (its branch stays for bump); a tag stays only while
// the copy is detached at it. A copy with a pending merge or revert is
// refused. The state records the pin as applied, so the next sync leaves the
// copy where it is.
func (x *Externals) Pin(ctx context.Context, root string, paths []string) ([]ExternalResult, error) {
	l, err := x.openEdit(root)
	if err != nil {
		return nil, err
	}
	defer l.close()
	entries, err := selectEntries(l.file, paths, nil)
	if err != nil {
		return nil, err
	}
	state, err := l.lr.LoadExternalsState()
	if err != nil {
		return nil, err
	}
	var results []ExternalResult
	changed := false
	for _, e := range entries {
		r := x.pinEntry(l, e, state)
		if r.Action == ExternalPinned {
			changed = true
		}
		results = append(results, r)
	}
	if changed {
		if err := l.save(ctx); err != nil {
			return results, err
		}
	}
	if err := l.lr.SaveExternalsState(state); err != nil {
		return results, err
	}
	return results, failedResults(results)
}

func (x *Externals) pinEntry(l *editLevel, e externals.Entry, state *clientDomain.ExternalsState) ExternalResult {
	fail := func(err error) ExternalResult {
		return ExternalResult{Path: e.Path, Action: ExternalFailed, Err: err}
	}
	res, err := e.Resolve(l.cfg.Url)
	if err != nil {
		return fail(clientDomain.NewUserError(err.Error()))
	}
	// Nothing is read (or opened, which writes) through a link.
	link, err := guardNestedTarget(l.root, e.Path, "pin")
	if err != nil {
		return fail(err)
	}
	if link != "" {
		return fail(refusedLinkError("pin", e.Path, e.Path, link))
	}
	target := filepath.Join(l.root, filepath.FromSlash(e.Path))
	nested, err := inspectNested(x.newLocal, target)
	if err != nil {
		return fail(err)
	}
	if nested == nil {
		return fail(clientDomain.NewUserError("not checked out").WithHint("check it out first", "nipa externals sync --externals=all "+e.Path))
	}
	if pending, err := nestedPending(x.newLocal, target); err != nil || pending != "" {
		if err == nil {
			err = clientDomain.NewUserError("it has a pending " + pending + "; finish or abort it first")
		}
		return fail(err)
	}
	commit := nested.commitID()
	if commit == "" {
		return fail(clientDomain.NewUserError("no commit checked out"))
	}
	if !sameProject(nested.cfg.Url, res) || nested.cfg.Root != e.Root {
		return fail(clientDomain.NewUserError(fmt.Sprintf("holds a working copy of %s, not %s", describeNested(nested.cfg), describeWant(res, e.Root))))
	}
	result := ExternalResult{Path: e.Path, Action: ExternalAlreadyPinned, Commit: commit}
	before := externals.Format(e)
	e.Commit = commit
	e.Float = false
	if e.Branch == "" && nested.cfg.Head == nil {
		e.Branch = nested.cfg.Branch
	}
	if e.Tag != "" && !nested.atTag(e.Tag) {
		e.Tag = ""
	}
	if externals.Format(e) != before {
		if err := l.file.Set(e); err != nil {
			return fail(externalsParseError(err))
		}
		result.Action = ExternalPinned
	}
	want := wantState(e, res, x.now())
	want.CheckedOut = commit
	// Pin applies no sparse= change: keep the set last applied, so a
	// pending change is still applied by the next sync.
	want.Sparse = nil
	if prev, had := state.Entries[e.Path]; had {
		want.Sparse = prev.Sparse
	}
	state.Entries[e.Path] = want
	return result
}

// nestedPending names a pending merge or revert in the nested copy.
func nestedPending(newLocal func() ExternalsLocalRepo, target string) (string, error) {
	lr := newLocal()
	defer func() { _ = lr.Close() }()
	if err := lr.Init(target); err != nil {
		return "", err
	}
	if m, err := lr.LoadMergeState(); err != nil || m != nil {
		return "merge", err
	}
	if r, err := lr.LoadRevertState(); err != nil || r != nil {
		return "revert", err
	}
	return "", nil
}

// Bump moves each entry with branch= to the head commit of its branch
// (floating entries already follow it and are skipped when not named),
// stages the file and syncs the bumped externals.
func (x *Externals) Bump(ctx context.Context, root string, paths []string, opts ExternalsSyncOptions) ([]ExternalResult, error) {
	l, err := x.openEdit(root)
	if err != nil {
		return nil, err
	}
	entries, err := selectEntries(l.file, paths, func(e externals.Entry) bool { return e.Branch != "" && !e.Float })
	if err != nil {
		l.close()
		return nil, err
	}
	ops := x.ops(opts.Progress)
	var results []ExternalResult
	var bumped []string
	for _, e := range entries {
		r := x.bumpEntry(ctx, l, ops, e)
		if r.Action == ExternalPinned {
			bumped = append(bumped, e.Path)
		}
		results = append(results, r)
	}
	ops.close()
	if len(bumped) > 0 {
		err = l.save(ctx)
	}
	l.close()
	if err != nil {
		return results, err
	}
	if len(bumped) > 0 {
		opts.Paths = bumped
		synced, serr := x.Sync(ctx, root, opts)
		results = append(results, synced...)
		if serr != nil {
			if _, ok := serr.(*ExternalsSyncError); !ok {
				return results, serr
			}
		}
	}
	return results, failedResults(results)
}

func (x *Externals) bumpEntry(ctx context.Context, l *editLevel, ops externalOps, e externals.Entry) ExternalResult {
	fail := func(err error) ExternalResult {
		return ExternalResult{Path: e.Path, Action: ExternalFailed, Err: err}
	}
	if e.Branch == "" || e.Float {
		return fail(clientDomain.NewUserError("no branch= to bump along (floating entries follow their branch already)"))
	}
	res, err := e.Resolve(l.cfg.Url)
	if err != nil {
		return fail(clientDomain.NewUserError(err.Error()))
	}
	_, commit, err := ops.branchHead(ctx, res, e.Branch)
	if err != nil {
		return fail(err)
	}
	if commit == "" {
		return fail(clientDomain.NewUserError(fmt.Sprintf("branch %q has no commit", e.Branch)))
	}
	if commit == e.Commit {
		return ExternalResult{Path: e.Path, Action: ExternalAlreadyPinned, Commit: commit, Detail: "head of " + e.Branch}
	}
	e.Commit = commit
	if e.Tag != "" {
		e.Tag = ""
	}
	if err := l.file.Set(e); err != nil {
		return fail(externalsParseError(err))
	}
	return ExternalResult{Path: e.Path, Action: ExternalPinned, Commit: commit, Detail: "head of " + e.Branch}
}

// failedResults is the *ExternalsSyncError of the failed results, nil when
// none failed.
func failedResults(results []ExternalResult) error {
	var failed []ExternalResult
	seen := map[string]bool{}
	for _, r := range results {
		if r.Err != nil && !seen[r.Path+"\x00"+r.Err.Error()] {
			seen[r.Path+"\x00"+r.Err.Error()] = true
			failed = append(failed, r)
		}
	}
	if len(failed) == 0 {
		return nil
	}
	return &ExternalsSyncError{Failed: failed}
}
