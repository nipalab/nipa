// Package boundary implements the parent boundary rule of nested working
// copies (docs/EXTERNALS.md 4.2): a folder below a working-copy root is
// opaque to that working copy when it is a path declared in the root
// .nipaexternals, or when it holds a .nipa/config (an undeclared nested
// working copy). Every working-copy walk skips such folders, and commands
// that take paths refuse paths at or inside one.
package boundary

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/nipalab/nipa/internal/client/domain"
	serverDomain "github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/externals"
)

// The metadata folder and config file of a working copy (the values of
// localrepo.ConfigDir and localrepo.ConfigFile, repeated so this package
// stays free of the localrepo/sqlite dependency).
const (
	metaDir    = ".nipa"
	configFile = "config"
)

// Set is the boundary of one working copy. Declared paths are read once by
// Load; nested working copies are found with one Lstat of
// <dir>/.nipa/config per folder asked about. A Set is not safe for
// concurrent use when memoizing (Memoize).
type Set struct {
	root     string
	declared []string
	// folded maps serverDomain.FoldPath of each declared path to it: declared
	// paths are matched ignoring case, like the server's push check, so
	// Vendor/Ext is the external vendor/ext on every file system.
	folded  map[string]string
	warning error
	memo    map[string]bool
}

// Load reads the declared externals of the working copy at root. A missing
// .nipaexternals declares nothing; one that does not parse declares nothing
// either (only nested .nipa/config folders count then) and is reported by
// Warning, so a broken file never fails a status or a walk.
func Load(root string) *Set {
	if !domain.WorkingRootOf(root).IsIdentity() {
		// A re-rooted working copy shows a folder of the project: the file
		// at its root is that folder's, not the project's root file, so it
		// declares nothing (nested working copies still count).
		return FromFile(root, nil, false)
	}
	data, err := os.ReadFile(filepath.Join(root, externals.FileName))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return FromFile(root, nil, false)
		}
		return &Set{root: root, warning: fmt.Errorf("cannot read %s: %w", externals.FileName, err)}
	}
	return FromFile(root, data, true)
}

// FromFile is Load with the content of the root .nipaexternals given instead
// of read from disk (present false when there is no such file): the boundary
// of a sync is declared by the target tree's file, which may not be on disk
// yet, while nested working copies are still found on disk below root. A
// missing file declares nothing; one that does not parse declares nothing
// and is reported by Warning.
func FromFile(root string, data []byte, present bool) *Set {
	s := &Set{root: root}
	if !present {
		return s
	}
	file, err := externals.Parse(data)
	if err != nil {
		s.warning = fmt.Errorf("ignoring the declared externals: %w", err)
		return s
	}
	s.declared = file.Paths()
	sort.Strings(s.declared)
	s.folded = make(map[string]string, len(s.declared))
	for _, d := range s.declared {
		s.folded[serverDomain.FoldPath(d)] = d
	}
	return s
}

// Root is the working-copy folder the set belongs to.
func (s *Set) Root() string {
	if s == nil {
		return ""
	}
	return s.root
}

// Memoize makes Covering remember the folders it looked at, for callers that
// ask about many paths in the same folders at one point in time (the nipa
// init survey). It returns s.
func (s *Set) Memoize() *Set {
	s.memo = map[string]bool{}
	return s
}

// Warning is the reason the declared externals were ignored, or nil.
func (s *Set) Warning() error {
	if s == nil {
		return nil
	}
	return s.warning
}

// Declared lists the declared external paths, sorted.
func (s *Set) Declared() []string {
	if s == nil {
		return nil
	}
	return append([]string(nil), s.declared...)
}

// SkipDir reports whether the folder at rel (slash separated, relative to the
// root, never "") is a boundary a walk must not enter. A nil Set skips
// nothing.
func (s *Set) SkipDir(rel string) bool {
	if s == nil || rel == "" || rel == "." {
		return false
	}
	if s.isDeclared(rel) {
		return true
	}
	return s.nested(rel)
}

// Covering returns the boundary at or above rel (a file or folder path, slash
// separated, relative to the root): a declared path covering it, or the
// outermost folder on its way that is a nested working copy.
func (s *Set) Covering(rel string) (string, bool) {
	if s == nil {
		return "", false
	}
	rel = strings.Trim(rel, "/")
	if rel == "" || rel == "." {
		return "", false
	}
	if d, ok := s.DeclaredCovering(rel); ok {
		return d, true
	}
	for i := 0; i <= len(rel); i++ {
		if i < len(rel) && rel[i] != '/' {
			continue
		}
		dir := rel[:i]
		if s.nested(dir) {
			return dir, true
		}
	}
	return "", false
}

// DeclaredCovering returns the declared path at or above rel, ignoring
// nested working copies (no file system access). Case is ignored
// (strings.EqualFold per path), as in the server's push check.
func (s *Set) DeclaredCovering(rel string) (string, bool) {
	if s == nil || len(s.folded) == 0 {
		return "", false
	}
	rel = strings.Trim(rel, "/")
	if rel == "" || rel == "." {
		return "", false
	}
	folded := serverDomain.FoldPath(rel)
	for i := 0; i <= len(folded); i++ {
		if i < len(folded) && folded[i] != '/' {
			continue
		}
		if d, ok := s.folded[folded[:i]]; ok {
			return d, true
		}
	}
	return "", false
}

// Check is the refusal for a command run on a path at or inside a boundary,
// nil when rel is outside every boundary.
func (s *Set) Check(rel string) error {
	if b, ok := s.Covering(rel); ok {
		return InsideError(b)
	}
	return nil
}

// InsideError is the user error for a path at or inside the boundary b.
func InsideError(b string) error {
	return domain.NewUserError(fmt.Sprintf("path is inside external %q; run the command there", b)).
		WithHint("run the command inside the external's own working copy", "cd "+b)
}

func (s *Set) isDeclared(rel string) bool {
	if len(s.folded) == 0 {
		return false
	}
	_, ok := s.folded[serverDomain.FoldPath(rel)]
	return ok
}

func (s *Set) nested(rel string) bool {
	if s.memo != nil {
		if v, ok := s.memo[rel]; ok {
			return v
		}
	}
	v := IsWorkingCopy(filepath.Join(s.root, filepath.FromSlash(rel)))
	if s.memo != nil {
		s.memo[rel] = v
	}
	return v
}

// IsWorkingCopy reports whether the folder dir holds a .nipa/config, i.e. is
// the root of a working copy.
func IsWorkingCopy(dir string) bool {
	_, err := os.Lstat(filepath.Join(dir, metaDir, configFile))
	return err == nil
}
