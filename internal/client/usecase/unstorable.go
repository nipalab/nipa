package usecase

import (
	"fmt"
	"path"
	"runtime"
	"slices"
	"strings"

	clientDomain "github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/merge"
	"github.com/nipalab/nipa/internal/treedelta"
)

// unstorableName reports whether this machine cannot store a valid tree name:
// on Windows the ones domain.UnportableReason describes, none elsewhere. A
// name that is unsafe everywhere (domain.ValidatePathSegment) is not one: it
// is refused, never skipped. A variable so tests can apply the Windows rule on
// every system.
var unstorableName = func(name string) bool {
	return runtime.GOOS == "windows" && windowsUnstorable(name)
}

func windowsUnstorable(name string) bool {
	return domain.UnportableReason(name) != "" && domain.ValidatePathSegment(name) == nil
}

// unstorablePath reports whether p, or a folder it is in, has a name this
// machine cannot store.
func unstorablePath(p string) bool {
	return slices.ContainsFunc(strings.Split(p, "/"), unstorableName)
}

// SkippedProgress is implemented by progress sinks that want to tell which
// files a sync left out because this machine cannot store their names. A
// folder is listed once, with a trailing slash, for everything in it. The
// paths are relative to root, the working copy: the one the operation is on or
// an external in it.
type SkippedProgress interface {
	Skipped(root string, paths []string)
}

func reportSkipped(root string, skipped []string, progress []DownloadProgress) {
	if len(skipped) == 0 || len(progress) == 0 {
		return
	}
	if p, ok := progress[0].(SkippedProgress); ok {
		p.Skipped(root, displayPaths(root, skipped))
	}
}

// dropUnstorable takes the names this machine cannot store out of tree, so
// neither the working copy nor the stored tree holds them and status does not
// call them deleted. It returns what it took out. The directory hashes stay
// the server's: the root hash still names the commit's tree, and a push only
// sends its changes, so the server keeps the skipped files.
func dropUnstorable(tree *domain.TreeNode) []string {
	var skipped []string
	var walk func(node *domain.TreeNode, prefix string)
	walk = func(node *domain.TreeNode, prefix string) {
		node.FileChildren = slices.DeleteFunc(node.FileChildren, func(f *domain.File) bool {
			if f == nil || !unstorableName(f.Name) {
				return false
			}
			skipped = append(skipped, prefix+f.Name)
			return true
		})
		node.TreeChildren = slices.DeleteFunc(node.TreeChildren, func(d *domain.TreeNode) bool {
			if d == nil {
				return false
			}
			if unstorableName(d.Name) {
				skipped = append(skipped, prefix+d.Name+"/")
				return true
			}
			walk(d, prefix+d.Name+"/")
			return false
		})
	}
	if tree != nil {
		walk(tree, "")
	}
	return skipped
}

// deltaNamesUnstorable reports whether a delta lists a name this machine
// cannot store. The stored tree lacks it, so the delta does not apply.
func deltaNamesUnstorable(d *treedelta.Dir) bool {
	return d != nil && (slices.ContainsFunc(d.Files, func(f treedelta.File) bool { return unstorableName(f.Name) }) ||
		slices.ContainsFunc(d.Dirs, func(sub *treedelta.Dir) bool {
			return unstorableName(sub.Name) || deltaNamesUnstorable(sub)
		}))
}

// refuseUnstorableChanges refuses a merge or revert that changes a file this
// machine cannot store: the change could not be written, and leaving it out
// of the result would lose it. A file ours does not hold has nothing to
// delete. A deletion inside a parent boundary is staged without touching the
// disk, but only of a file the stored tree tracks (an older clone's): push
// drops any other, so that one is refused too.
func refuseUnstorableChanges(ours map[string]merge.File, baseByPath map[string]clientDomain.SnapshotFile, res *merge.Result, bounds *boundaryFilter) error {
	var changed []string
	for p, e := range res.Entries {
		if e.Decision != merge.KeepOurs && unstorablePath(p) {
			changed = append(changed, p)
		}
	}
	for _, p := range res.Deleted {
		if _, held := ours[p]; !held || !unstorablePath(p) {
			continue
		}
		if _, tracked := baseByPath[p]; tracked && bounds.covers(p) {
			continue
		}
		changed = append(changed, p)
	}
	if len(changed) == 0 {
		return nil
	}
	slices.Sort(changed)
	return clientDomain.NewUserError(fmt.Sprintf("the result changes %d file(s) whose names Windows cannot store:%s\nno file was changed", len(changed), listPaths(changed))).
		WithHint("these files are not in this working copy, so their changes would be lost", "use a merge request, or run this on Linux or macOS")
}

// skipUnstorable reports whether the spool leaves out p, an entry this machine
// cannot store or one below a folder it cannot store, and remembers it.
func (s *manifestSpool) skipUnstorable(p string, dir bool) bool {
	if s.skippedDir != "" && strings.HasPrefix(p, s.skippedDir) {
		return true
	}
	if p == "" || !unstorableName(path.Base(p)) {
		return false
	}
	if dir {
		p += "/"
		s.skippedDir = p
	}
	s.skipped = append(s.skipped, p)
	return true
}
