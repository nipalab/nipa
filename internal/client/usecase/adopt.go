package usecase

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"go.opentelemetry.io/otel/attribute"

	"github.com/nipalab/nipa/internal/client/boundary"
	clientDomain "github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/externals"
	"github.com/nipalab/nipa/internal/obs"
	"github.com/nipalab/nipa/internal/treedelta"
)

// Adopt makes the existing folder target a working copy of the project's
// branch (nipa init), the way git init plus git remote add would, without
// ever overwriting or deleting a file that is already there.
//
// The merge rules, decided per remote path before anything is written:
//   - a remote file absent locally is downloaded and written through the sync
//     plan every sync uses (the same guards, writes and fingerprints);
//   - a remote file present locally is left alone and gets no fingerprint, so
//     status hashes it: identical content is clean, different content shows
//     as modified;
//   - a local file the remote does not have stays untracked;
//   - a path that is a file on one side and a folder on the other refuses the
//     whole command before anything is written.
//
// On any failure the .nipa directory and the files this command wrote are
// removed again; the files that were there before are never touched.
func (r *Repo) Adopt(ctx context.Context, url, host, org, project, branch, target string, progress ...DownloadProgress) (err error) {
	ctx, span := obs.StartSpan(ctx, "nipa.adopt",
		attribute.String(obs.AttrOrg, org),
		attribute.String(obs.AttrProject, project),
		attribute.String(obs.AttrBranch, branch))
	defer func() { obs.FinishSpan(span, err) }()

	if err := checkAdoptTarget(target); err != nil {
		return err
	}
	if err := r.auth.MakeSureLoggedIn(ctx, host); err != nil {
		return err
	}
	branch, headCommitID, err := r.resolveBranchHead(ctx, org, project, branch)
	if err != nil {
		return err
	}
	span.SetAttributes(attribute.String(obs.AttrBranch, branch))

	a := newAdoption(target)
	in := adoptInput{url: url, org: org, project: project, branch: branch, headCommitID: headCommitID}
	defer func() {
		if err != nil {
			a.rollback(r.localRepo)
		}
	}()
	if streamer, ok := r.repoInterface.(manifestStreamer); ok {
		if saver, ok := r.localRepo.(streamedTreeSaver); ok {
			span.SetAttributes(attribute.Bool("nipa.adopt.streamed", true))
			return r.adoptStreamed(ctx, streamer, saver, a, in, progress...)
		}
	}
	err = r.adoptTree(ctx, a, in, progress...)
	pruneAfterSuccess(r.localRepo, err)
	return err
}

// resolveBranchHead returns the branch (the project's default one when branch
// is empty) and its head commit id, "" for a branch without commits.
func (r *Repo) resolveBranchHead(ctx context.Context, org, project, branch string) (string, string, error) {
	if branch == "" {
		b, err := r.repoInterface.GetDefaultBranch(ctx, org, project)
		if err != nil {
			return "", "", err
		}
		return b.Name, commitIDString(b), nil
	}
	b, err := r.repoInterface.GetBranchByName(ctx, org, project, branch)
	if err != nil {
		return "", "", err
	}
	return branch, commitIDString(b), nil
}

// checkAdoptTarget refuses a target that is missing, not a folder, or already
// a working copy.
func checkAdoptTarget(target string) error {
	info, err := os.Stat(target)
	if errors.Is(err, fs.ErrNotExist) {
		return clientDomain.NewUserError(fmt.Sprintf("target %q does not exist", target)).
			WithHint("nipa init adopts an existing folder; to start in a new folder use nipa clone", "nipa clone <url> <dir>")
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return clientDomain.NewUserError(fmt.Sprintf("target %q is not a directory", target))
	}
	if _, err := os.Lstat(filepath.Join(target, nipaDir)); err == nil {
		return clientDomain.NewUserError(fmt.Sprintf("target %q is already a nipa working copy (it has a %s folder)", target, nipaDir)).
			WithHint("use nipa status and nipa update in it instead", "nipa status")
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// adoptInput is what Adopt resolved before touching the folder.
type adoptInput struct {
	url, org, project, branch, headCommitID string
}

func (in adoptInput) manifestTarget() treedelta.Target {
	t := treedelta.Target{CommitID: in.headCommitID}
	if in.headCommitID == "" {
		t.Branch = in.branch
	}
	return t
}

func (in adoptInput) scope() clientDomain.ChunkScope {
	return clientDomain.ChunkScope{Org: in.org, Project: in.project, CommitIDs: commitIDs(in.headCommitID)}
}

// adoptStreamed is the adoption over a streaming transport and repository:
// the manifest is spooled inside the new .nipa, surveyed against the folder
// as a whole (clashes refuse before any write), then the absent files are
// written batch by batch and the rows saved from the spool.
func (r *Repo) adoptStreamed(ctx context.Context, streamer manifestStreamer, saver streamedTreeSaver, a *adoption, in adoptInput, progress ...DownloadProgress) error {
	a.touched = true
	if err := r.localRepo.Init(a.root); err != nil {
		return err
	}
	unlock, err := lockShared(r.localRepo)
	if err != nil {
		return err
	}
	defer unlock()
	spool, err := newManifestSpool(filepath.Join(a.root, nipaDir))
	if err != nil {
		return err
	}
	defer spool.close()
	spool.view, err = streamer.StreamTreeManifestTo(ctx, in.org, in.project, in.manifestTarget(), nil, spool)
	if err != nil {
		return err
	}
	if err := spool.finish(); err != nil {
		return err
	}
	reportSkipped(a.root, spool.skipped, progress)
	cache, _ := r.localRepo.(chunkCache)
	if err := a.useTargetBoundaries(ctx, r.repoInterface, cache, in.scope(), spool.externals); err != nil {
		return err
	}
	if err := spool.read(func(rec spoolRecord) error {
		if rec.file == nil {
			return a.surveyDir(rec.path)
		}
		return a.surveyFile(rec.path, rec.file)
	}); err != nil {
		return err
	}
	if err := a.refuseClashes(); err != nil {
		return err
	}
	if err := r.localRepo.SaveConfig(clientDomain.Config{Url: in.url, Branch: in.branch}); err != nil {
		return err
	}
	if err := a.writeSpooled(ctx, r.repoInterface, r.localRepo, spool, in.scope(), progress...); err != nil {
		return err
	}
	if err := saver.SaveSyncedTreeRows(in.headCommitID, nil, spool.view, spool.rows); err != nil {
		return err
	}
	if in.headCommitID != "" {
		return r.localRepo.SaveCommit(in.headCommitID, "")
	}
	return nil
}

// adoptTree is the adoption over a transport that hands the manifest over as
// a tree: it is surveyed before .nipa is even created.
func (r *Repo) adoptTree(ctx context.Context, a *adoption, in adoptInput, progress ...DownloadProgress) error {
	root, view, err := fetchManifest(ctx, r.repoInterface, in.org, in.project, in.manifestTarget(), nil, func() (*domain.TreeNode, error) {
		return r.repoInterface.GetTreeNodeManifest(ctx, in.org, in.project, in.branch, nil)
	})
	if err != nil {
		return err
	}
	reportSkipped(a.root, dropUnstorable(root), progress)
	if err := validateSyncTree(root); err != nil {
		return err
	}
	// Nothing exists in .nipa yet: the target's .nipaexternals, if needed, is
	// fetched without the object cache.
	if err := a.useTargetBoundaries(ctx, r.repoInterface, nil, in.scope(), rootExternalsInTree(root)); err != nil {
		return err
	}
	if err := walkAdoptTree(root, "", a.surveyDir, func(p string, f *domain.File) error {
		return a.surveyFile(p, nil)
	}); err != nil {
		return err
	}
	if err := a.refuseClashes(); err != nil {
		return err
	}
	a.touched = true
	if err := r.localRepo.Init(a.root); err != nil {
		return err
	}
	unlock, err := lockShared(r.localRepo)
	if err != nil {
		return err
	}
	defer unlock()
	if err := r.localRepo.SaveConfig(clientDomain.Config{Url: in.url, Branch: in.branch}); err != nil {
		return err
	}
	if err := a.writeFiles(ctx, r.repoInterface, r.localRepo, flattenTree(root, ""), in.scope(), progress...); err != nil {
		return err
	}
	if err := saveSyncedTree(r.localRepo, root, in.headCommitID, nil, view); err != nil {
		return err
	}
	if in.headCommitID != "" {
		return r.localRepo.SaveCommit(in.headCommitID, "")
	}
	return nil
}

// walkAdoptTree calls dir for every folder below the root and file for every
// file, with their repository paths.
func walkAdoptTree(node *domain.TreeNode, prefix string, dir func(p string) error, file func(p string, f *domain.File) error) error {
	if node == nil {
		return nil
	}
	for _, f := range node.FileChildren {
		if f == nil {
			continue
		}
		if err := file(joinRepoPath(prefix, f.Name), f); err != nil {
			return err
		}
	}
	for _, child := range node.TreeChildren {
		if child == nil {
			continue
		}
		p := joinRepoPath(prefix, child.Name)
		if err := dir(p); err != nil {
			return err
		}
		if err := walkAdoptTree(child, p, dir, file); err != nil {
			return err
		}
	}
	return nil
}

// adoption is the state of one nipa init: the folder, what the survey found,
// and what the command wrote, so a failure can take exactly that back.
type adoption struct {
	root string
	// touched is set once .nipa may exist.
	touched bool
	clashes []string
	// The totals of the files the survey found absent (the download run).
	chunks int
	bytes  int64
	// written lists the files the command writes (all absent before it),
	// created the folders it creates for them, dirs what it knows of folders.
	written []string
	created []string
	dirs    map[string]bool
	// bounds finds the nested working copies (and declared externals) in the
	// folder; inside collects the ones the remote tree has paths in.
	bounds *boundary.Set
	inside map[string]bool
	// target is the boundary of the files the adoption writes when the
	// folder has no .nipaexternals and the remote tree declares one: its
	// declared paths are skipped (never surveyed nor written) without a
	// refusal. nil when bounds is the whole boundary.
	target *boundary.Set
}

// useTargetBoundaries sets the boundary the adoption writes under. A
// .nipaexternals already in the folder is kept (the adoption never replaces
// a file), so it stays the boundary; otherwise the remote tree's ext (nil
// for none) is written and declares it, fetched now, before the survey.
func (a *adoption) useTargetBoundaries(ctx context.Context, client chunkDownloader, cache chunkCache, scope clientDomain.ChunkScope, ext *materializedFile) error {
	if ext == nil {
		return nil
	}
	if _, exists, err := a.lstat(externals.FileName); err != nil || exists {
		return err
	}
	set, err := syncBoundaries(ctx, client, cache, a.root, scope, ext, false)
	if err != nil {
		return err
	}
	a.target = set
	return nil
}

// planBounds is the boundary of the adoption's sync plans.
func (a *adoption) planBounds() *boundary.Set {
	if a.target != nil {
		return a.target
	}
	return a.bounds
}

func newAdoption(root string) *adoption {
	return &adoption{root: root, dirs: map[string]bool{}, bounds: boundary.Load(root).Memoize(), inside: map[string]bool{}}
}

// insideBoundary reports whether p is at or inside a nested working copy (or
// declared external) of the folder, remembering which.
func (a *adoption) insideBoundary(p string) bool {
	b, ok := a.bounds.Covering(p)
	if ok {
		a.inside[b] = true
		return true
	}
	_, ok = a.target.DeclaredCovering(p)
	return ok
}

func (a *adoption) abs(p string) string {
	return diskPath(a.root, p)
}

// lstat looks p up in the folder: exists false when it is missing or below a
// file (which a clash reports on its own).
func (a *adoption) lstat(p string) (info fs.FileInfo, exists bool, err error) {
	if err := checkWorkingPath(p); err != nil {
		return nil, false, err
	}
	info, err = os.Lstat(a.abs(p))
	switch {
	case err == nil:
		return info, true, nil
	case errors.Is(err, fs.ErrNotExist) || isNotDir(err):
		return nil, false, nil
	default:
		return nil, false, err
	}
}

// surveyDir checks a remote folder: anything but a real folder in its place
// (a file or a link) is a clash.
func (a *adoption) surveyDir(p string) error {
	if p == "" || a.insideBoundary(p) {
		return nil
	}
	info, exists, err := a.lstat(p)
	if err != nil {
		return err
	}
	if exists && !info.IsDir() {
		a.clashes = append(a.clashes, p)
	}
	return nil
}

// surveyFile checks a remote file: a folder in its place is a clash, an
// absent one counts towards the download totals (when f is known).
func (a *adoption) surveyFile(p string, f *materializedFile) error {
	if a.insideBoundary(p) {
		return nil
	}
	info, exists, err := a.lstat(p)
	if err != nil {
		return err
	}
	if exists {
		if info.IsDir() {
			a.clashes = append(a.clashes, p)
		}
		return nil
	}
	if f != nil {
		a.chunks += len(f.ChunkHashes)
		a.bytes += storedBytes(f)
	}
	return nil
}

// storedBytes is what downloading f costs, as the clone spool counts it.
func storedBytes(f *materializedFile) int64 {
	if f.ChunkSizes == nil {
		return f.SizeBytes
	}
	var n int64
	for _, s := range f.ChunkSizes {
		n += s
	}
	return n
}

// refuseClashes is the survey's refusal, nil when nothing clashes.
func (a *adoption) refuseClashes() error {
	if len(a.inside) > 0 {
		inside := make([]string, 0, len(a.inside))
		for b := range a.inside {
			inside = append(inside, strconv.Quote(b))
		}
		sort.Strings(inside)
		noun := "the nested working copy"
		if len(inside) > 1 {
			noun = "the nested working copies"
		}
		return clientDomain.NewUserError(fmt.Sprintf("cannot adopt %q: the project has paths inside %s %s (a folder with its own %s). Nothing was written",
			a.root, noun, strings.Join(inside, ", "), nipaDir)).
			WithHint("move the nested working copy out of the way, then run nipa init again", "nipa init <url> [dir]")
	}
	if len(a.clashes) == 0 {
		return nil
	}
	clashes := append([]string(nil), a.clashes...)
	sort.Strings(clashes)
	shown, more := clashes, ""
	if len(shown) > stagedClashLimit {
		shown = shown[:stagedClashLimit]
		more = fmt.Sprintf(" (and %d more)", len(clashes)-stagedClashLimit)
	}
	quoted := make([]string, 0, len(shown))
	for _, p := range shown {
		quoted = append(quoted, strconv.Quote(p))
	}
	return clientDomain.NewUserError(fmt.Sprintf("cannot adopt %q: %s%s %s a file on one side and a folder on the other (local folder vs remote file, or the reverse). Nothing was written",
		a.root, strings.Join(quoted, ", "), more, pluralVerb(len(clashes)))).
		WithHint("move or rename the local paths out of the way, then run nipa init again", "nipa init <url> [dir]")
}

func pluralVerb(n int) string {
	if n == 1 {
		return "is"
	}
	return "are"
}

// plan adds the files of files that are absent from the folder to plan,
// remembering each and the folders its write creates; present files are
// skipped, never written and never fingerprinted.
func (a *adoption) plan(plan *syncPlan, files []materializedFile) error {
	for _, f := range files {
		if a.insideBoundary(f.Path) {
			continue
		}
		_, exists, err := a.lstat(f.Path)
		if err != nil {
			return err
		}
		if exists {
			continue
		}
		if err := a.record(f.Path); err != nil {
			return err
		}
		plan.write(f, clientDomain.SnapshotFile{}, false)
	}
	return nil
}

// record remembers p as written by this command and every folder above it
// that does not exist yet as created by it.
func (a *adoption) record(p string) error {
	a.written = append(a.written, p)
	for d := parentDir(p); d != ""; d = parentDir(d) {
		if _, known := a.dirs[d]; known {
			return nil
		}
		_, exists, err := a.lstat(d)
		if err != nil {
			return err
		}
		a.dirs[d] = exists
		if exists {
			return nil
		}
		a.created = append(a.created, d)
	}
	return nil
}

// writeSpooled writes the absent files of the spooled tree one batch at a
// time, with one download run over all batches.
func (a *adoption) writeSpooled(ctx context.Context, client chunkDownloader, lr workingCopyLocalRepo, spool *manifestSpool, scope clientDomain.ChunkScope, progress ...DownloadProgress) (err error) {
	ctx, span := obs.StartSpan(ctx, "nipa.sync",
		attribute.String(obs.AttrOrg, scope.Org),
		attribute.String(obs.AttrProject, scope.Project),
		attribute.Int("nipa.sync.files", spool.files))
	defer func() { obs.FinishSpan(span, err) }()

	endWrite, err := beginWorkingWrite(lr, a.root)
	if err != nil {
		return err
	}
	defer endWrite()
	pins, err := loadPins(lr)
	if err != nil {
		return err
	}
	var batchProgress []DownloadProgress
	var whole *runProgress
	if len(progress) > 0 && progress[0] != nil {
		whole = &runProgress{inner: progress[0], objects: a.chunks, bytes: a.bytes}
		batchProgress = []DownloadProgress{whole}
	}
	var objects cloneObjects
	err = spool.batches(cloneBatchFiles, cloneBatchChunks, func(batch []materializedFile) error {
		plan := newSyncPlan(pins, syncOptions{}, a.planBounds())
		plan.missing = func(want []domain.Hash) ([]domain.Hash, error) {
			return objects.missing(lr, want)
		}
		if err := a.plan(plan, batch); err != nil {
			return err
		}
		if len(plan.jobFiles) == 0 {
			return nil
		}
		if err := plan.run(ctx, client, lr, a.root, scope, batchProgress...); err != nil {
			return err
		}
		objects.add(plan.cached)
		return nil
	})
	if err != nil {
		return err
	}
	whole.end()
	return nil
}

// writeFiles writes the absent files of files in one sync plan.
func (a *adoption) writeFiles(ctx context.Context, client chunkDownloader, lr workingCopyLocalRepo, files []materializedFile, scope clientDomain.ChunkScope, progress ...DownloadProgress) error {
	endWrite, err := beginWorkingWrite(lr, a.root)
	if err != nil {
		return err
	}
	defer endWrite()
	pins, err := loadPins(lr)
	if err != nil {
		return err
	}
	plan := newSyncPlan(pins, syncOptions{}, a.planBounds())
	if err := a.plan(plan, files); err != nil {
		return err
	}
	if len(plan.jobFiles) == 0 {
		return nil
	}
	return plan.run(ctx, client, lr, a.root, scope, progress...)
}

// rollback takes back what a failed adoption did: the .nipa directory, the
// files it wrote and the folders it created for them (only while empty). A
// file that was there before was never written, so it is never removed.
func (a *adoption) rollback(lr any) {
	if !a.touched {
		return
	}
	if closer, ok := lr.(io.Closer); ok {
		_ = closer.Close()
	}
	_ = os.RemoveAll(filepath.Join(a.root, nipaDir))
	for _, p := range a.written {
		if info, err := os.Lstat(a.abs(p)); err == nil && !info.IsDir() {
			_ = os.Remove(a.abs(p))
		}
	}
	created := append([]string(nil), a.created...)
	sort.Slice(created, func(i, j int) bool {
		di, dj := strings.Count(created[i], "/"), strings.Count(created[j], "/")
		if di != dj {
			return di > dj
		}
		return created[i] > created[j]
	})
	for _, d := range created {
		_ = os.Remove(a.abs(d))
	}
}
