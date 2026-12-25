package usecase

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	clientDomain "github.com/nipalab/nipa/internal/client/domain"
	serverDomain "github.com/nipalab/nipa/internal/domain"
)

// caseRenames are the renames of a sync that only change letter case, on a
// case-insensitive disk: the removed eol.txt and the written EOL.txt are the
// same file there. Removing the old name would delete what was just written,
// a check of the new one would take the synced content for an untracked file,
// and a renamed folder would keep its old spelling. planCaseRenames finds
// them; it is empty on a case-sensitive disk.
type caseRenames struct {
	root string
	// files maps a written path to the removed path it takes the place of.
	files map[string]clientDomain.SnapshotFile
	// taken are the removals done by writing the new name.
	taken map[string]struct{}
	// folders are the new spellings of folders that change case, parents
	// first.
	folders []string
}

// planCaseRenames compares the written paths with the removed ones. kept
// reports whether the target tree still tracks something below a folder: such
// a folder (a tree that holds both spellings) keeps its name. It costs one
// Lstat unless both lists have entries on a case-insensitive disk, and looks
// at the disk only for pairs that differ by nothing but case.
func planCaseRenames(root string, writes []string, removals []clientDomain.SnapshotFile, kept func(dir string) (bool, error)) (*caseRenames, error) {
	plan := &caseRenames{root: root}
	if len(writes) == 0 || len(removals) == 0 {
		return plan, nil
	}
	names := newDiskNames(root)
	if !names.ignoresCase() {
		return plan, nil
	}
	plan.files = map[string]clientDomain.SnapshotFile{}
	plan.taken = map[string]struct{}{}
	removed := map[string][]clientDomain.SnapshotFile{}
	removedDirs := map[string]map[string]bool{}
	for _, f := range removals {
		key := serverDomain.NameFoldKey(f.Path)
		removed[key] = append(removed[key], f)
		noteFolders(root, f.Path, removedDirs)
	}
	writtenDirs := map[string]map[string]bool{}
	for _, w := range writes {
		noteFolders(root, w, writtenDirs)
		for _, f := range removed[serverDomain.NameFoldKey(w)] {
			if f.Path == w || !sameDiskEntry(root, w, f.Path) {
				continue
			}
			plan.taken[f.Path] = struct{}{}
			if _, ok := plan.files[w]; !ok || names.has(f.Path) {
				plan.files[w] = f
			}
		}
	}
	for key, spellings := range writtenDirs {
		old := removedDirs[key]
		// A tree that writes both spellings has no single one to give.
		if len(old) == 0 || len(spellings) != 1 {
			continue
		}
		for dir := range spellings {
			rename, err := plan.recaseFolder(names, dir, old, kept)
			if err != nil {
				return nil, err
			}
			if rename {
				plan.folders = append(plan.folders, dir)
			}
		}
	}
	sort.Slice(plan.folders, func(i, j int) bool {
		di, dj := strings.Count(plan.folders[i], "/"), strings.Count(plan.folders[j], "/")
		if di != dj {
			return di < dj
		}
		return plan.folders[i] < plan.folders[j]
	})
	return plan, nil
}

func (c *caseRenames) recaseFolder(names *diskNames, dir string, old map[string]bool, kept func(string) (bool, error)) (bool, error) {
	if names.has(dir) {
		return false, nil
	}
	found := false
	for o := range old {
		if o == dir || !sameDiskEntry(c.root, dir, o) {
			continue
		}
		if keeps, err := kept(o); err != nil || keeps {
			return false, err
		}
		found = true
	}
	return found, nil
}

// noteFolders records the folders above p by the key their spellings share.
func noteFolders(root, p string, into map[string]map[string]bool) {
	for d := parentDir(p); d != "" && belowRoot(root, d); d = parentDir(d) {
		key := serverDomain.NameFoldKey(d)
		if into[key][d] {
			return
		}
		if into[key] == nil {
			into[key] = map[string]bool{}
		}
		into[key][d] = true
	}
}

func sameDiskEntry(root, a, b string) bool {
	ai, err := os.Lstat(diskPath(root, a))
	if err != nil {
		return false
	}
	bi, err := os.Lstat(diskPath(root, b))
	return err == nil && os.SameFile(ai, bi)
}

// adopt makes the version last synced under the old name the base of each
// written new name: only a real edit of it counts as a local change, and its
// tracked mode explains the file's permission.
func (c *caseRenames) adopt(p *syncPlan) {
	if len(c.files) == 0 {
		return
	}
	for i := range p.replaced {
		if old, ok := c.files[p.replaced[i].target.Path]; ok && !p.replaced[i].tracked {
			p.replaced[i].base, p.replaced[i].tracked = old, true
		}
	}
	for _, jobs := range [][]materializeJob{p.jobs, p.directJobs} {
		for i := range jobs {
			if old, ok := c.files[jobs[i].file.Path]; ok && jobs[i].prevMode == 0 {
				jobs[i].prevMode = old.Mode
			}
		}
	}
}

// left returns the removals that writing the new names does not do.
func (c *caseRenames) left(removals []clientDomain.SnapshotFile) []clientDomain.SnapshotFile {
	if len(c.taken) == 0 {
		return removals
	}
	out := make([]clientDomain.SnapshotFile, 0, len(removals))
	for _, f := range removals {
		if _, done := c.taken[f.Path]; !done {
			out = append(out, f)
		}
	}
	return out
}

func (c *caseRenames) took(p string) bool {
	_, done := c.taken[p]
	return done
}

// renameFolders gives the folders their new spelling. It runs right before
// the files are written, with nothing of the sync open below them.
func (c *caseRenames) renameFolders() error {
	for _, dir := range c.folders {
		// The rename of a parent makes the names read before it stale.
		if err := c.respell(newDiskNames(c.root), "folder", dir); err != nil {
			return err
		}
	}
	return nil
}

// nameFiles gives the written files their new spelling where replacing the
// old file kept its name, which depends on the file system.
func (c *caseRenames) nameFiles() error {
	names := newDiskNames(c.root)
	for p := range c.files {
		if err := c.respell(names, "file", p); err != nil {
			return err
		}
	}
	return nil
}

// respell renames the last segment of p on disk to the case p has.
func (c *caseRenames) respell(names *diskNames, kind, p string) error {
	name, err := diskName(c.root, p)
	if err != nil {
		return err
	}
	leaf := filepath.Base(name)
	_, onDisk := splitRepoPath(names.spelling(filepath.ToSlash(name)))
	if onDisk == leaf {
		return nil
	}
	if err := checkWriteInsideRoot(c.root, p); err != nil {
		return err
	}
	wt := acquireWorkTree(c.root)
	defer wt.release()
	d, done, err := wt.dirOf("write", name, false)
	if err != nil {
		return err
	}
	defer done()
	err = retryInUse(func() error { return d.Rename(onDisk, leaf) })
	if err != nil && mayBeInUse(err) {
		return inUseError(fmt.Sprintf("cannot rename the %s %q to %q: another program has it, or something in it, open", kind, onDisk, displayPath(c.root, p)), err)
	}
	return err
}

// keptBelow answers planCaseRenames' question from the synced tree: a folder
// is kept when a file tracked below it is not removed.
func keptBelow(lr snapshotLoader, removals []clientDomain.SnapshotFile) func(dir string) (bool, error) {
	var (
		scope   *trackedScope
		removed map[string]bool
	)
	return func(dir string) (bool, error) {
		if scope == nil {
			var err error
			if scope, err = newTrackedScope(lr); err != nil {
				return false, err
			}
			removed = make(map[string]bool, len(removals))
			for _, f := range removals {
				removed[f.Path] = true
			}
		}
		under, err := scope.under(dir)
		if err != nil {
			return false, err
		}
		for _, p := range under {
			if !removed[p] {
				return true, nil
			}
		}
		return false, nil
	}
}
