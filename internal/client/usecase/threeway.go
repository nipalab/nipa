package usecase

import (
	"context"
	"maps"
	"strings"

	"github.com/nipalab/nipa/internal/chunker"
	"github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/diff"
	serverDomain "github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/merge"
)

type threeWayLocalRepo interface {
	workingCopyLocalRepo
	StageAdd(path string) error
}

type threeWayResult struct {
	Files      map[string]merge.File
	Staged     []string
	Deleted    []string
	Conflicted []string
	Kinds      map[string]string
	Binary     []string
}

func (r *threeWayResult) conflict(p, kind string, binary bool) {
	r.Conflicted = append(r.Conflicted, p)
	r.Kinds[p] = kind
	if binary {
		r.Binary = append(r.Binary, p)
	}
}

// applyThreeWay decides and (when write is true) materializes the merge
// result. A dry-run (write false) computes the exact resulting file map and
// conflicts in memory, downloading missing content if needed but touching
// neither the working copy nor the local metadata.
//
// A path inside a parent boundary (a declared external or a nested working
// copy) keeps ours: the nested copy's files are never written, so theirs'
// change there is not taken, no conflict is raised and nothing is staged.
// Only a clean deletion there is staged, without touching the disk, like
// `nipa add` stages a tracked path inside a boundary (classifyStaged pushes
// it as a removal).
func applyThreeWay(ctx context.Context, client chunkDownloader, local threeWayLocalRepo, root string, ours map[string]merge.File, baseByPath map[string]domain.SnapshotFile, res *merge.Result, scope domain.ChunkScope, write bool) (*threeWayResult, error) {
	bounds := newBoundaryFilter(root)
	res = withoutBoundaryEntries(res, bounds)
	if err := settleAddAdds(ctx, client, local, res, scope); err != nil {
		return nil, err
	}
	if err := refuseUnstorableChanges(ours, baseByPath, res, bounds); err != nil {
		return nil, err
	}
	var needs []merge.File
	var writes []string
	for p, e := range res.Entries {
		switch e.Decision {
		case merge.KeepTheirs:
			needs = append(needs, e.Theirs)
			writes = append(writes, p)
		case merge.TextMerge:
			needs = append(needs, e.Base, e.Ours, e.Theirs)
			writes = append(writes, p)
		}
	}
	swaps, recased := &swapPlan{}, &caseRenames{}
	if write {
		defer guardWrites(root)()
		if err := checkTargets(root, "write", writes); err != nil {
			return nil, err
		}
		var removes []string
		var removals []domain.SnapshotFile
		for _, p := range res.Deleted {
			if base, ok := baseByPath[p]; ok && !bounds.covers(p) {
				removes = append(removes, p)
				removals = append(removals, base)
			}
		}
		if err := checkTargets(root, "remove", removes); err != nil {
			return nil, err
		}
		// A file that becomes a folder or a folder that becomes a file: what
		// is in the way is checked before anything is downloaded or written.
		targets := make([]materializedFile, 0, len(writes))
		for _, p := range sortedStrings(writes) {
			targets = append(targets, materializedFile{Path: p})
		}
		// The writes are a merge result, not a commit: two sound sides can
		// clash (ours adds the file a, theirs a/b), so a tracked file in the
		// way is not blamed on a damaged target (no markKeptTracked).
		var err error
		removed := toSet(res.Deleted)
		if recased, err = planCaseRenames(root, writes, removals, func(dir string) (bool, error) {
			for p := range ours {
				if strings.HasPrefix(p, dir+"/") && !removed[p] {
					return true, nil
				}
			}
			return false, nil
		}); err != nil {
			return nil, err
		}
		if err = checkReplaceable(ctx, root, syncPaths(targets, recased.left(removals)), true); err != nil {
			return nil, err
		}
		if swaps, err = planSwapsWith(ctx, root, local, targets, removals, false); err != nil {
			return nil, err
		}
	}
	var want []serverDomain.Hash
	for _, f := range needs {
		want = append(want, f.ChunkHashes...)
	}
	missing, err := local.MissingChunks(want)
	if err != nil {
		return nil, err
	}
	if err := downloadMissing(ctx, client, local, scope, missing, estimatedBytes(needs, missing)); err != nil {
		return nil, err
	}

	if write {
		if err := swaps.removeBlocking(ctx, root); err != nil {
			return nil, err
		}
		if err := recased.renameFolders(); err != nil {
			return nil, err
		}
		if err := swaps.clearFolders(ctx, root); err != nil {
			return nil, err
		}
	}

	out := &threeWayResult{Files: make(map[string]merge.File, len(ours)), Kinds: map[string]string{}}
	for p, f := range ours {
		out.Files[p] = f
	}
	statEntries := make(map[string]domain.StatEntry)
	// The mode a written file was tracked with, under its old name when only
	// the case of the name changes.
	prevMode := func(p string, ours merge.File) int {
		if old, ok := recased.files[p]; ok && ours.Mode == 0 {
			return old.Mode
		}
		return ours.Mode
	}

	for _, p := range sortedEntryPaths(res.Entries) {
		e := res.Entries[p]
		switch e.Decision {
		case merge.KeepOurs:
			out.Files[p] = e.Ours

		case merge.KeepTheirs:
			if write {
				if err := materializeFile(root, toMaterialized(e.Theirs), prevMode(p, e.Ours), local.OpenChunk); err != nil {
					return nil, err
				}
				if entry, err := statEntryFor(root, p, e.Theirs.Hash); err == nil {
					statEntries[p] = entry
				}
			}
			out.Files[p] = e.Theirs
			out.Staged = append(out.Staged, p)

		case merge.TextMerge:
			baseContent, err := loadFileContent(local.LoadChunk, e.Base)
			if err != nil {
				return nil, err
			}
			oursContent, err := loadFileContent(local.LoadChunk, e.Ours)
			if err != nil {
				return nil, err
			}
			theirsContent, err := loadFileContent(local.LoadChunk, e.Theirs)
			if err != nil {
				return nil, err
			}
			merged, wasConflict := merge.MergeText(baseContent, oursContent, theirsContent)
			var mf merge.File
			if write {
				mf, err = storeMergedFile(local, p, merged, e.Ours.Mode, e.Ours.IsBinary || e.Theirs.IsBinary)
				if err != nil {
					return nil, err
				}
				if err := materializeFile(root, toMaterialized(mf), prevMode(p, e.Ours), local.OpenChunk); err != nil {
					return nil, err
				}
				if entry, err := statEntryFor(root, p, mf.Hash); err == nil {
					statEntries[p] = entry
				}
			} else {
				var batch []*serverDomain.ChunkData
				mf, batch, err = encodeMergedFile(p, merged, e.Ours.Mode, e.Ours.IsBinary || e.Theirs.IsBinary)
				if err != nil {
					return nil, err
				}
				// Cache the merged chunks so a chained dry-run (a later target
				// merging the same path) can reload them instead of asking the
				// server for content that was never uploaded.
				if err := local.StoreChunks(batch); err != nil {
					return nil, err
				}
			}
			out.Files[p] = mf
			out.Staged = append(out.Staged, p)
			if wasConflict {
				out.conflict(p, domain.ConflictText, false)
			}

		case merge.BinaryConflict:
			out.Files[p] = e.Ours
			out.conflict(p, domain.ConflictBinary, true)

		case merge.AddAddConflict:
			out.Files[p] = e.Ours
			out.conflict(p, domain.ConflictAddAdd, e.Ours.IsBinary || e.Theirs.IsBinary)

		case merge.ModifyDeleteConflict:
			out.Files[p] = e.Ours
			out.conflict(p, domain.ConflictModifyDelete, e.Ours.IsBinary)

		case merge.DeleteModifyConflict:
			out.conflict(p, domain.ConflictDeleteModify, e.Theirs.IsBinary)
		}
	}

	if err := recased.nameFiles(); err != nil {
		return nil, err
	}
	for _, p := range sortedStrings(res.Deleted) {
		delete(out.Files, p)
		base, ok := baseByPath[p]
		if !ok {
			continue
		}
		if !write {
			out.Deleted = append(out.Deleted, p)
			out.Staged = append(out.Staged, p)
			continue
		}
		// A path inside a boundary leaves the tree without its file being
		// touched: it is the nested working copy's.
		removed := swaps.gone(p) || recased.took(p) || bounds.covers(p)
		if !removed {
			var err error
			if removed, err = guardedRemove(root, base); err != nil {
				return nil, removeError(root, p, err)
			}
		}
		if removed {
			out.Deleted = append(out.Deleted, p)
			out.Staged = append(out.Staged, p)
		}
	}

	if !write {
		return out, nil
	}
	for _, p := range out.Staged {
		if err := local.StageAdd(p); err != nil {
			return nil, err
		}
	}
	if len(statEntries) > 0 {
		if err := local.SaveStatEntries(statEntries); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// settleAddAdds keeps ours where both sides added the same text with different
// line endings, so that is no conflict. It downloads what the comparison needs
// and is missing.
func settleAddAdds(ctx context.Context, client chunkDownloader, local threeWayLocalRepo, res *merge.Result, scope domain.ChunkScope) error {
	candidates := res.EndingCandidates()
	if len(candidates) == 0 {
		return nil
	}
	files := make([]merge.File, 0, 2*len(candidates))
	var want []serverDomain.Hash
	for _, c := range candidates {
		files = append(files, c.Ours, c.Theirs)
		want = append(append(want, c.Ours.ChunkHashes...), c.Theirs.ChunkHashes...)
	}
	missing, err := local.MissingChunks(want)
	if err != nil {
		return err
	}
	if err := downloadMissing(ctx, client, local, scope, missing, estimatedBytes(files, missing)); err != nil {
		return err
	}
	var same []string
	for _, c := range candidates {
		ours, err := loadFileContent(local.LoadChunk, c.Ours)
		if err != nil {
			return err
		}
		theirs, err := loadFileContent(local.LoadChunk, c.Theirs)
		if err != nil {
			return err
		}
		if diff.OnlyEndingsChanged(ours, theirs) {
			same = append(same, c.Path)
		}
	}
	res.KeepOurs(same...)
	return nil
}

// withoutBoundaryEntries is res without the decisions on paths inside a
// parent boundary, so the merge keeps ours there (applyThreeWay); res itself
// when there is none.
func withoutBoundaryEntries(res *merge.Result, bounds *boundaryFilter) *merge.Result {
	var drop []string
	for p := range res.Entries {
		if bounds.covers(p) {
			drop = append(drop, p)
		}
	}
	if len(drop) == 0 {
		return res
	}
	out := &merge.Result{Entries: maps.Clone(res.Entries), Deleted: res.Deleted}
	for _, p := range drop {
		delete(out.Entries, p)
	}
	for _, c := range res.Conflicts {
		if !bounds.covers(c.Path) {
			out.Conflicts = append(out.Conflicts, c)
		}
	}
	return out
}

func encodeMergedFile(path string, data []byte, mode int, isBinary bool) (merge.File, []*serverDomain.ChunkData, error) {
	probeBinary := chunker.IsBinary(data)
	encoding, chunks, err := chunker.EncodeBytes(data, path, probeBinary, "")
	if err != nil {
		return merge.File{}, nil, err
	}
	var hashes []serverDomain.Hash
	var sizes []int64
	batch := make([]*serverDomain.ChunkData, 0, len(chunks))
	for _, c := range chunks {
		hashes = append(hashes, c.Hash)
		sizes = append(sizes, c.SizeBytes)
		batch = append(batch, &serverDomain.ChunkData{Hash: c.Hash, Data: c.Data})
	}
	return merge.File{
		Path:        path,
		Mode:        mode,
		SizeBytes:   int64(len(data)),
		IsBinary:    isBinary || probeBinary,
		Encoding:    encoding,
		Hash:        chunker.FileHash(hashes),
		ChunkHashes: hashes,
		ChunkSizes:  sizes,
	}, batch, nil
}

func storeMergedFile(local threeWayLocalRepo, path string, data []byte, mode int, isBinary bool) (merge.File, error) {
	file, batch, err := encodeMergedFile(path, data, mode, isBinary)
	if err != nil {
		return merge.File{}, err
	}
	if err := local.StoreChunks(batch); err != nil {
		return merge.File{}, err
	}
	return file, nil
}
