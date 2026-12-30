package usecase

import (
	"context"
	"maps"

	clientDomain "github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/merge"
)

// threeWayGuard collects the working files one or more three-way results
// (merge, or every target of a revert) are about to replace, so the operation
// can refuse before it writes or saves anything. A removal is not collected:
// applyThreeWay keeps an edited file it would remove.
type threeWayGuard struct {
	root       string
	bounds     *boundaryFilter
	baseByPath map[string]clientDomain.SnapshotFile
	replaced   map[string]overwriteCandidate
	removed    map[string]clientDomain.SnapshotFile
}

func newThreeWayGuard(root string, baseByPath map[string]clientDomain.SnapshotFile) *threeWayGuard {
	return &threeWayGuard{
		root:       root,
		bounds:     newBoundaryFilter(root),
		baseByPath: baseByPath,
		replaced:   map[string]overwriteCandidate{},
		removed:    map[string]clientDomain.SnapshotFile{},
	}
}

func (g *threeWayGuard) add(res *merge.Result) {
	for p, e := range res.Entries {
		var target merge.File
		switch e.Decision {
		case merge.KeepTheirs:
			target = e.Theirs
		case merge.TextMerge:
			// The merged text starts from ours, so a file equal to it loses nothing.
			target = e.Ours
		default:
			continue
		}
		if _, seen := g.replaced[p]; seen || g.bounds.covers(p) || unstorablePath(p) {
			continue
		}
		base, tracked := g.baseByPath[p]
		f := toMaterialized(target)
		f.Path = p
		g.replaced[p] = overwriteCandidate{target: f, base: base, tracked: tracked}
	}
	for _, p := range res.Deleted {
		if base, ok := g.baseByPath[p]; ok && !g.bounds.covers(p) {
			g.removed[p] = base
		}
	}
}

// check refuses when a collected file holds local changes. The paths in
// settled are the operation's own and are not looked at.
func (g *threeWayGuard) check(ctx context.Context, lr snapshotLoader, settled map[string]bool) error {
	plan := &syncPlan{}
	var writes []string
	for p, c := range g.replaced {
		if !settled[p] {
			plan.replaced = append(plan.replaced, c)
			writes = append(writes, p)
		}
	}
	removals := make([]clientDomain.SnapshotFile, 0, len(g.removed))
	for _, f := range g.removed {
		removals = append(removals, f)
	}
	recased, err := planCaseRenames(g.root, writes, removals, keptBelow(lr, removals))
	if err != nil {
		return err
	}
	recased.adopt(plan)
	conflicts, err := localChangeConflicts(ctx, g.root, lr, plan.replaced)
	if err != nil {
		return err
	}
	if len(conflicts) > 0 {
		return localChangesError(conflicts, false)
	}
	return nil
}

// refuseLocalChanges refuses to revert refs, one after the other onto ours,
// when that would replace a locally changed or untracked file. All of them are
// checked up front: a refusal between two targets would leave a half done
// sequence behind.
func (r *Revert) refuseLocalChanges(ctx context.Context, root string, url *clientDomain.NipaUrl, refs []clientDomain.CommitRef, mainline int, ours map[string]merge.File, settled map[string]bool) error {
	if len(refs) == 0 {
		return nil
	}
	baseByPath, err := r.snapshotByPath()
	if err != nil {
		return err
	}
	guard := newThreeWayGuard(root, baseByPath)
	ours = maps.Clone(ours)
	for _, ref := range refs {
		detail, err := r.client.GetCommit(ctx, url.Org, url.Project, ref.ID)
		if err != nil {
			return err
		}
		theirs, err := r.parentTree(ctx, url, detail, mainline)
		if err != nil {
			return err
		}
		res := merge.ThreeWay(merge.Flatten(detail.Tree), ours, theirs)
		guard.add(res)
		// A text merge leaves a version only known once it is made; its path
		// is collected by then, whatever a later target does to it.
		for p, e := range res.Entries {
			if e.Decision == merge.KeepTheirs {
				ours[p] = e.Theirs
			}
		}
		for _, p := range res.Deleted {
			delete(ours, p)
		}
	}
	return guard.check(ctx, r.localRepo, settled)
}

// refuseRemaining is refuseLocalChanges for the targets after the one that
// stopped on conflicts. The files of that step are the revert's own.
func (r *Revert) refuseRemaining(ctx context.Context, root string, url *clientDomain.NipaUrl, state *clientDomain.RevertState, ours map[string]merge.File) error {
	staged, err := r.localRepo.ListStaged()
	if err != nil {
		return err
	}
	settled := toSet(staged)
	for _, p := range state.Conflicts {
		settled[p] = true
	}
	return r.refuseLocalChanges(ctx, root, url, state.Targets[1:], state.Mainline, ours, settled)
}
