package usecase

import (
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/text/unicode/norm"

	serverDomain "github.com/nipalab/nipa/internal/domain"
)

// diskNames tells how the disk spells a working path. A case-insensitive
// disk (Windows, macOS by default) finds EOL.txt under eol.txt as well, so a
// stat alone cannot tell that a tracked file was renamed to another letter
// case. Callers ask only about paths that may collide with another path by
// case: a path costs one directory lookup per segment on Windows, one listing
// per distinct folder elsewhere, all remembered.
//
// On a case-sensitive disk, found with one Lstat, every path counts as
// spelled the way it is asked and nothing is read. It is not safe for
// concurrent use.
type diskNames struct {
	root     string
	probed   bool
	caseless bool
	// known maps a disk path to its spelling on disk.
	known    map[string]string
	listings map[string][]string
}

func newDiskNames(root string) *diskNames {
	return &diskNames{root: root, known: map[string]string{}, listings: map[string][]string{}}
}

// ignoresCase reports whether the working copy is on a case-insensitive
// disk: whether its .nipa folder is found under another case.
func (d *diskNames) ignoresCase() bool {
	if !d.probed {
		d.probed = true
		if other, err := os.Lstat(filepath.Join(d.root, strings.ToUpper(nipaDir))); err == nil {
			own, err := os.Lstat(filepath.Join(d.root, nipaDir))
			d.caseless = err == nil && os.SameFile(own, other)
		}
	}
	return d.caseless
}

// spelling returns the disk path rel (relative to the root) as the disk
// spells it. A segment that is missing, or found under a name that differs by
// more than case (a Windows short name, another Unicode composition), is
// returned as asked.
func (d *diskNames) spelling(rel string) string {
	if rel == "" || !d.ignoresCase() {
		return rel
	}
	if s, ok := d.known[rel]; ok {
		return s
	}
	dir, name := splitRepoPath(rel)
	real := joinRepoPath(d.spelling(dir), d.entry(d.spelling(dir), name))
	d.known[rel] = real
	return real
}

func (d *diskNames) entry(dir, name string) string {
	abs := filepath.Join(d.root, filepath.FromSlash(dir))
	if hasEntryNamed(abs, name) {
		return name
	}
	names, ok := d.listings[dir]
	if !ok {
		if f, err := os.Open(abs); err == nil {
			names, _ = f.Readdirnames(-1)
			_ = f.Close()
		}
		d.listings[dir] = names
	}
	composed, key := norm.NFC.String(name), serverDomain.NameFoldKey(name)
	found := name
	for _, n := range names {
		if n == name || norm.NFC.String(n) == composed {
			return name
		}
		if serverDomain.NameFoldKey(n) == key {
			found = n
		}
	}
	return found
}

// has reports whether the server path p, which a stat finds, is on disk
// under exactly that name.
func (d *diskNames) has(p string) bool {
	rel, ok := diskRel(d.root, p)
	return !ok || d.spelling(rel) == rel
}

// splitTracked separates the paths that are not tracked from those that are.
func splitTracked(paths []string, isTracked func(string) bool) (fresh, tracked []string) {
	for _, p := range paths {
		if isTracked(p) {
			tracked = append(tracked, p)
		} else {
			fresh = append(fresh, p)
		}
	}
	return fresh, tracked
}

// renamed returns the paths the disk holds only under another letter case,
// looking just at the pairs of a new and a tracked path that differ by
// nothing else. After eol.txt was renamed to EOL.txt it holds the tracked
// eol.txt; a new path staged before the file was renamed back is in it too.
func (d *diskNames) renamed(fresh, tracked []string) map[string]bool {
	if len(fresh) == 0 || len(tracked) == 0 || !d.ignoresCase() {
		return nil
	}
	byKey := make(map[string][]string, len(fresh))
	for _, p := range fresh {
		key := serverDomain.NameFoldKey(p)
		byKey[key] = append(byKey[key], p)
	}
	out := map[string]bool{}
	for _, p := range tracked {
		pair := byKey[serverDomain.NameFoldKey(p)]
		if len(pair) == 0 {
			continue
		}
		for _, q := range append([]string{p}, pair...) {
			if !d.has(q) {
				out[q] = true
			}
		}
	}
	return out
}

// caseTwins finds what is tracked under another letter case of target, a
// path that is on disk under its own name, and gone from disk under the
// tracked one: the old name of a rename that only changed case. A folder
// target yields the tracked files below the old folder. The caller asks only
// about a target that is not tracked itself.
func (d *diskNames) caseTwins(scope *trackedScope, listDir func(string) ([]string, []string, error), target string, isDir bool) ([]string, error) {
	if target == "" || !d.ignoresCase() {
		return nil, nil
	}
	segs := strings.Split(target, "/")
	dirs := []string{""}
	for i, seg := range segs {
		key := serverDomain.NameFoldKey(seg)
		var next []string
		for _, dir := range dirs {
			subdirs, files, err := listDir(dir)
			if err != nil {
				return nil, err
			}
			names := subdirs
			if i == len(segs)-1 && !isDir {
				names = files
			}
			for _, n := range names {
				if serverDomain.NameFoldKey(n) == key {
					next = append(next, joinRepoPath(dir, n))
				}
			}
		}
		dirs = next
	}
	var out []string
	for _, p := range dirs {
		if p == target || d.has(p) {
			continue
		}
		if !isDir {
			out = append(out, p)
			continue
		}
		under, err := scope.under(p)
		if err != nil {
			return nil, err
		}
		out = append(out, under...)
	}
	return out, nil
}
