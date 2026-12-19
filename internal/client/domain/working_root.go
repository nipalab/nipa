package domain

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync"

	serverDomain "github.com/nipalab/nipa/internal/domain"
)

// WorkingRoot maps the paths of a re-rooted working copy (nipa clone --root,
// docs/EXTERNALS.md 4.2.1) between the project (server paths, the ones the
// local database, the manifest, pushes and locks use) and the disk (paths
// relative to the working-copy folder). The working copy shows the folder
// Prefix of the project as its root: server "src/solver.cpp" is disk
// "solver.cpp" when Prefix is "src". The zero value (no prefix) is the
// identity, which every clone without --root uses.
type WorkingRoot struct {
	prefix string
}

// NewWorkingRoot normalizes prefix like a path prefix (slash separated, no
// leading or trailing slash, no "." segment) and refuses "..", a metadata
// segment (.nipa) and segments the local filesystem cannot hold. An empty
// prefix (or "/", ".") is the identity.
func NewWorkingRoot(prefix string) (WorkingRoot, error) {
	p, err := serverDomain.NormalizePathPrefix(prefix)
	if err != nil {
		return WorkingRoot{}, NewUserError(err.Error())
	}
	if p == "" {
		return WorkingRoot{}, nil
	}
	for _, seg := range strings.Split(p, "/") {
		if serverDomain.IsMetadataSegment(seg) {
			return WorkingRoot{}, NewUserError(fmt.Sprintf("invalid root %q: must not name the .nipa folder", prefix))
		}
		if err := serverDomain.ValidateLocalPathSegment(seg); err != nil {
			return WorkingRoot{}, NewUserError(fmt.Sprintf("invalid root %q: %v", prefix, err))
		}
	}
	return WorkingRoot{prefix: p}, nil
}

// Prefix is the project folder shown as the working-copy root ("" for the
// identity).
func (w WorkingRoot) Prefix() string { return w.prefix }

// IsIdentity reports whether disk and server paths are the same.
func (w WorkingRoot) IsIdentity() bool { return w.prefix == "" }

// ToDisk maps a server path (slash separated, relative to the project root)
// to the disk path relative to the working-copy folder. ok is false for a
// path outside the root, which has no place on disk. The root folder itself
// maps to "".
func (w WorkingRoot) ToDisk(server string) (string, bool) {
	if w.prefix == "" {
		return server, true
	}
	switch {
	case server == w.prefix:
		return "", true
	case len(server) > len(w.prefix) && server[len(w.prefix)] == '/' && strings.HasPrefix(server, w.prefix):
		return server[len(w.prefix)+1:], true
	default:
		return "", false
	}
}

// ToServer maps a disk path (slash separated, relative to the working-copy
// folder; "" is the folder itself) to its server path.
func (w WorkingRoot) ToServer(disk string) string {
	if w.prefix == "" {
		return disk
	}
	if disk == "" || disk == "." {
		return w.prefix
	}
	return w.prefix + "/" + disk
}

// ToServerAll is ToServer over a list (the list itself for the identity).
func (w WorkingRoot) ToServerAll(disk []string) []string {
	if w.prefix == "" || disk == nil {
		return disk
	}
	out := make([]string, len(disk))
	for i, p := range disk {
		out[i] = w.ToServer(p)
	}
	return out
}

// DiskOrServer is ToDisk for display: a path outside the root is shown as
// its server path with a leading slash, so it is never mistaken for a file
// of the working copy.
func (w WorkingRoot) DiskOrServer(server string) string {
	if d, ok := w.ToDisk(server); ok {
		return d
	}
	return "/" + server
}

// SparseToServer turns sparse prefixes relative to the working root into the
// server prefixes the manifest is asked with: the root itself when there are
// none, else each prefix below the root. Prefixes are expected normalized.
func (w WorkingRoot) SparseToServer(disk []string) []string {
	if w.prefix == "" {
		return disk
	}
	if len(disk) == 0 {
		return []string{w.prefix}
	}
	return w.ToServerAll(disk)
}

// SparseToDisk is the inverse of SparseToServer: the root alone means no
// sparse set relative to it, prefixes outside the root are dropped.
func (w WorkingRoot) SparseToDisk(server []string) []string {
	if w.prefix == "" {
		return server
	}
	var out []string
	for _, p := range server {
		d, ok := w.ToDisk(p)
		if !ok {
			continue
		}
		if d == "" {
			return nil
		}
		out = append(out, d)
	}
	return out
}

// workingRoots remembers the working root of every working copy this process
// opened, by its folder: the local repository registers it when it opens a
// clone (the value comes from the clone's database), so the code that meets
// the disk asks for it by the folder it already has. Folders without an entry
// map with the identity.
var workingRoots = struct {
	sync.RWMutex
	m map[string]WorkingRoot
}{m: map[string]WorkingRoot{}}

func workingRootKeys(dir string) []string {
	clean := filepath.Clean(dir)
	keys := []string{clean}
	if abs, err := filepath.Abs(clean); err == nil && abs != clean {
		keys = append(keys, abs)
	}
	return keys
}

// SetWorkingRoot records the working root of the working copy at dir (an
// identity root forgets the entry).
func SetWorkingRoot(dir string, w WorkingRoot) {
	keys := workingRootKeys(dir)
	workingRoots.Lock()
	defer workingRoots.Unlock()
	for _, k := range keys {
		if w.IsIdentity() {
			delete(workingRoots.m, k)
			continue
		}
		workingRoots.m[k] = w
	}
}

// WorkingRootOf is the working root recorded for the working copy at dir, the
// identity when none was. dir is compared after filepath.Clean, and also as
// an absolute path when it was registered relative.
func WorkingRootOf(dir string) WorkingRoot {
	workingRoots.RLock()
	defer workingRoots.RUnlock()
	if len(workingRoots.m) == 0 {
		return WorkingRoot{}
	}
	clean := filepath.Clean(dir)
	if w, ok := workingRoots.m[clean]; ok || filepath.IsAbs(clean) {
		return w
	}
	if abs, err := filepath.Abs(clean); err == nil {
		return workingRoots.m[abs]
	}
	return WorkingRoot{}
}
