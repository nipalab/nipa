package usecase

import (
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/nipalab/nipa/internal/client/domain"
	serverDomain "github.com/nipalab/nipa/internal/domain"
)

// dirLister reads one level of the tracked tree: the sub-directory names and
// the files directly inside dir ("" is the root).
type dirLister interface {
	ListDir(dir string) ([]string, []domain.SnapshotFile, error)
}

// nameCheck is what stagedNameCollisions needs to know about a push.
type nameCheck struct {
	// added are the paths the push writes that are not tracked yet.
	added []string
	// tracksAny is false for a repository that tracks nothing, which is
	// then never read.
	tracksAny bool
	// listDir returns the names of the tracked sub-directories and files
	// directly inside a tracked directory.
	listDir func(dir string) (dirs, files []string, err error)
	// survives reports whether a tracked file (or every tracked file below
	// a tracked directory) is still there after the push.
	survives func(path string, isDir bool) (bool, error)
}

// stagedNameCollisions finds the names a push adds that collide with another
// entry of their directory once the push lands: equal under
// serverDomain.NameFoldKey, the rule the server enforces in its tree
// builder. Like the server, it only refuses a collision a new name takes
// part in, so a tracked tree that already holds one does not block other
// changes, and a case-only rename that deletes the old name passes.
//
// The added paths are grouped by directory in memory; a tracked directory
// that receives a new name is listed once (one level), and a tracked entry
// is checked for survival only when it collides. Nothing is read for a
// repository that tracks nothing.
//
// unportable are the paths of the new names Windows cannot store, which the
// server refuses too.
func stagedNameCollisions(in nameCheck) (collisions [][]string, unportable []string, err error) {
	if len(in.added) == 0 {
		return nil, nil, nil
	}
	// fresh maps every directory a new path passes through to the names it
	// adds there, each with whether it is a directory.
	fresh := map[string]map[string]bool{}
	note := func(dir, name string, isDir bool) bool {
		names := fresh[dir]
		if names == nil {
			names = map[string]bool{}
			fresh[dir] = names
		}
		_, seen := names[name]
		names[name] = names[name] || isDir
		return seen
	}
	for _, p := range in.added {
		dir, name := splitRepoPath(p)
		note(dir, name, false)
		for dir != "" {
			parent, base := splitRepoPath(dir)
			if note(parent, base, true) {
				break
			}
			dir = parent
		}
	}

	var visit func(dir string, tracked bool) error
	visit = func(dir string, tracked bool) error {
		names := fresh[dir]
		trackedDirs := map[string]bool{}
		trackedNames := map[string]bool{}
		if tracked {
			dirs, files, err := in.listDir(dir)
			if err != nil {
				return err
			}
			for _, d := range dirs {
				trackedDirs[d] = true
				trackedNames[d] = true
			}
			for _, f := range files {
				trackedNames[f] = false
			}
		}
		var newNames []string
		for name := range names {
			if _, ok := trackedNames[name]; !ok {
				newNames = append(newNames, name)
				if serverDomain.UnportableReason(name) != "" {
					unportable = append(unportable, joinRepoPath(dir, name))
				}
			}
		}
		if len(newNames) > 0 {
			found, err := dirCollisions(dir, newNames, names, trackedNames, in.survives)
			if err != nil {
				return err
			}
			collisions = append(collisions, found...)
		}
		subdirs := make([]string, 0, len(names))
		for name, isDir := range names {
			if isDir {
				subdirs = append(subdirs, name)
			}
		}
		sort.Strings(subdirs)
		for _, name := range subdirs {
			if err := visit(joinRepoPath(dir, name), tracked && trackedDirs[name]); err != nil {
				return err
			}
		}
		return nil
	}
	if err := visit("", in.tracksAny); err != nil {
		return nil, nil, err
	}
	sort.Slice(collisions, func(i, j int) bool { return collisions[i][0] < collisions[j][0] })
	sort.Strings(unportable)
	return collisions, unportable, nil
}

// refuseNewNames refuses a push or add (verb) of new names that collide or
// that Windows cannot store.
func refuseNewNames(verb, root string, check nameCheck) error {
	collisions, unportable, err := stagedNameCollisions(check)
	switch {
	case err != nil:
		return err
	case len(collisions) > 0:
		return nameCollisionError(verb, root, collisions)
	case len(unportable) > 0:
		return unportableNameError(verb, root, unportable)
	}
	return nil
}

// dirCollisions groups the entries of one directory after the push by
// NameFoldKey and returns each group a new name is in that keeps two or more
// entries. tracked maps the tracked names to whether they are directories.
func dirCollisions(dir string, newNames []string, added map[string]bool, tracked map[string]bool, survives func(string, bool) (bool, error)) ([][]string, error) {
	byKey := make(map[string][]string, len(added)+len(tracked))
	for name := range tracked {
		key := serverDomain.NameFoldKey(name)
		byKey[key] = append(byKey[key], name)
	}
	for _, name := range newNames {
		key := serverDomain.NameFoldKey(name)
		byKey[key] = append(byKey[key], name)
	}
	sort.Strings(newNames)
	var out [][]string
	reported := map[string]bool{}
	for _, name := range newNames {
		key := serverDomain.NameFoldKey(name)
		group := byKey[key]
		if len(group) < 2 || reported[key] {
			continue
		}
		reported[key] = true
		var paths []string
		for _, member := range group {
			isDir, isTracked := tracked[member]
			if _, isNew := added[member]; isTracked && !isNew {
				ok, err := survives(joinRepoPath(dir, member), isDir)
				if err != nil {
					return nil, err
				}
				if !ok {
					continue
				}
			}
			paths = append(paths, joinRepoPath(dir, member))
		}
		if len(paths) >= 2 {
			sort.Strings(paths)
			out = append(out, paths)
		}
	}
	return out, nil
}

func splitRepoPath(p string) (dir, name string) {
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		return p[:i], p[i+1:]
	}
	return "", p
}

func joinRepoPath(dir, name string) string {
	if dir == "" {
		return name
	}
	return dir + "/" + name
}

// nameCollisionError is the client's refusal of names that differ only by
// letter case or Unicode composition; verb is the command ("push", "add").
// The collisions hold server paths; the message and hint name the
// working-copy paths of root.
func nameCollisionError(verb, root string, collisions [][]string) error {
	if !workingRootOf(root).IsIdentity() {
		mapped := make([][]string, len(collisions))
		for i, paths := range collisions {
			mapped[i] = displayPaths(root, paths)
		}
		collisions = mapped
	}
	shown := collisions
	more := ""
	if len(shown) > stagedClashLimit {
		shown = shown[:stagedClashLimit]
		more = fmt.Sprintf("\n  (and %d more)", len(collisions)-stagedClashLimit)
	}
	lines := make([]string, 0, len(shown))
	for _, paths := range shown {
		lines = append(lines, "  "+serverDomain.DescribeNameCollision(paths))
	}
	msg := "cannot " + verb + ": " + serverDomain.NameCollisionMessage + "\n" + strings.Join(lines, "\n") + more
	first := collisions[0]
	return domain.NewUserError(msg).WithHint(
		"rename or delete one of them; a rename that only changes case must stage the deletion of the old name too",
		"nipa add "+first[0])
}

// unportableNameError is the client's refusal of names Windows cannot store.
func unportableNameError(verb, root string, paths []string) error {
	var b strings.Builder
	b.WriteString("cannot " + verb + ": " + serverDomain.UnportableNameMessage)
	for i, p := range displayPaths(root, paths) {
		if i == stagedClashLimit {
			fmt.Fprintf(&b, "\n  (and %d more)", len(paths)-i)
			break
		}
		b.WriteString("\n  " + serverDomain.DescribeUnportableName(p))
	}
	return domain.NewUserError(b.String()).WithHint("rename them, or list files that do not belong in the project in .nipaignore", "")
}

// trackedNameCheck builds the nameCheck of a scope: a repository that lists
// directories is read one level at a time, any other answers from the whole
// snapshot, loaded once.
func trackedNameCheck(scope *trackedScope, lister dirLister, added []string, gone func(string) bool) (nameCheck, error) {
	tracksAny, err := scope.tracksUnder("")
	if err != nil {
		return nameCheck{}, err
	}
	check := nameCheck{added: added, tracksAny: tracksAny}
	check.survives = func(path string, isDir bool) (bool, error) {
		if !isDir {
			return !gone(path), nil
		}
		under, err := scope.under(path)
		if err != nil {
			return false, err
		}
		for _, p := range under {
			if !gone(p) {
				return true, nil
			}
		}
		return false, nil
	}
	check.listDir = trackedDirNames(scope, lister)
	return check, nil
}

// trackedDirNames returns a function that lists the names of the tracked
// sub-directories and files directly inside a directory: one level read at a
// time when the repository lists directories, from the whole snapshot, loaded
// on the first call, otherwise.
func trackedDirNames(scope *trackedScope, lister dirLister) func(dir string) (dirs, files []string, err error) {
	if lister != nil && !scope.all {
		return func(dir string) ([]string, []string, error) {
			dirs, files, err := lister.ListDir(dir)
			if err != nil {
				return nil, nil, err
			}
			names := make([]string, 0, len(files))
			for _, f := range files {
				_, name := splitRepoPath(f.Path)
				names = append(names, name)
			}
			return dirs, names, nil
		}
	}
	var index map[string]*dirListing
	return func(dir string) ([]string, []string, error) {
		if index == nil {
			if err := scope.loadAll(); err != nil {
				return nil, nil, err
			}
			index = indexDirs(scope.order)
		}
		l := index[dir]
		if l == nil {
			return nil, nil, nil
		}
		dirs := make([]string, 0, len(l.dirs))
		for d := range l.dirs {
			dirs = append(dirs, d)
		}
		return dirs, l.files, nil
	}
}

type dirListing struct {
	dirs  map[string]bool
	files []string
}

// indexDirs lists every directory of a set of file paths one level deep.
func indexDirs(paths []string) map[string]*dirListing {
	index := map[string]*dirListing{}
	get := func(dir string) *dirListing {
		l := index[dir]
		if l == nil {
			l = &dirListing{dirs: map[string]bool{}}
			index[dir] = l
		}
		return l
	}
	for _, p := range paths {
		dir, name := splitRepoPath(p)
		get(dir).files = append(get(dir).files, name)
		for dir != "" {
			parent, base := splitRepoPath(dir)
			l := get(parent)
			if l.dirs[base] {
				break
			}
			l.dirs[base] = true
			dir = parent
		}
	}
	return index
}

// checkStagedNames refuses a push whose written files add a name that
// collides with another entry of its directory or that Windows cannot store.
// It runs before the first chunk is read or uploaded.
func (p *Push) checkStagedNames(root string, scope *trackedScope, toRead []stagedFile, removed []string) error {
	var added []string
	for _, sf := range toRead {
		if _, tracked := scope.files[sf.path]; !tracked {
			added = append(added, sf.path)
		}
	}
	if len(added) == 0 {
		return nil
	}
	gone := make(map[string]bool, len(removed))
	for _, r := range removed {
		gone[r] = true
	}
	lister, _ := p.localRepo.(dirLister)
	check, err := trackedNameCheck(scope, lister, added, func(path string) bool { return gone[path] })
	if err != nil {
		return err
	}
	return refuseNewNames("push", root, check)
}

// checkAddedNames refuses an add after which the staged set would add a name
// that collides with another entry of its directory or that Windows cannot
// store, the check push makes again before it uploads. paths are the paths
// this add stages; inside are those of them that are gone after the push
// whatever a stat of them says: tracked files inside a parent boundary, and
// the old names of renames that only changed case.
func (w *WorkingCopy) checkAddedNames(scope *trackedScope, paths []string, inside map[string]bool) error {
	staged, err := w.localRepo.ListStaged()
	if err != nil {
		return err
	}
	all := make([]string, 0, len(staged)+len(paths))
	all = append(all, staged...)
	all = append(all, paths...)
	added, err := scope.untracked(all)
	if err != nil {
		return err
	}
	if len(added) == 0 {
		return nil
	}
	added = dedupeSorted(added)
	stagedSet := make(map[string]bool, len(all))
	for _, p := range all {
		stagedSet[p] = true
	}
	// A tracked file is gone after the push when it is staged and no longer
	// a file on disk under that name (classifyStaged's rule). Only names
	// that collide are asked about.
	names := newDiskNames(w.root)
	gone := func(path string) bool {
		if !stagedSet[path] {
			return false
		}
		if inside[path] {
			return true
		}
		info, err := os.Stat(diskPath(w.root, path))
		return (err != nil && isMissing(err)) || (err == nil && (info.IsDir() || !names.has(path)))
	}
	lister, _ := w.localRepo.(dirLister)
	check, err := trackedNameCheck(scope, lister, added, gone)
	if err != nil {
		return err
	}
	return refuseNewNames("add", w.root, check)
}

func dedupeSorted(paths []string) []string {
	sort.Strings(paths)
	out := paths[:0]
	for i, p := range paths {
		if i == 0 || p != paths[i-1] {
			out = append(out, p)
		}
	}
	return out
}
