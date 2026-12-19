// Package externals parses, validates and rewrites the root .nipaexternals
// file, which declares the other projects (externals) checked out as nested
// working copies inside a project (docs/EXTERNALS.md 4.1).
//
// The package is pure: it imports no client code, so the server can reuse it
// to validate pushes, exactly like internal/pathmatch. Errors are plain
// *ParseError values carrying the line number; callers wrap them in their own
// user error type.
package externals

import (
	"fmt"
	"sort"
	"strings"

	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/snow"
)

// FileName is the name of the externals file at the project root.
const FileName = ".nipaexternals"

// Option keys understood by this version.
const (
	OptCommit   = "commit"
	OptTag      = "tag"
	OptBranch   = "branch"
	OptFloat    = "float"
	OptRoot     = "root"
	OptSparse   = "sparse"
	OptOptional = "optional"
)

// Option is an option this version does not understand. It is kept so a
// rewrite of the line round-trips it, and reported as a warning.
type Option struct {
	Key   string
	Value string
	// Bare is true for a keyword without "=value".
	Bare bool
}

// Entry is one external: a mount path in the parent and the project to put
// there.
type Entry struct {
	// Path is the normalized mount path (slash separated, never the root).
	Path string
	// URL is the external's URL exactly as written (see ParseRef/Resolve).
	URL string
	// Commit is the pin (base36 commit id or hex commit hash); authoritative
	// when set.
	Commit string
	// Tag is informational with Commit, followed without it.
	Tag string
	// Branch is the branch bump moves along (with Commit) or the branch a
	// floating entry follows (with Float).
	Branch string
	// Float marks an entry that follows the head of Branch.
	Float bool
	// Root is the folder of the external project mounted at Path
	// (normalized; empty = the project root).
	Root string
	// Sparse is the external's sparse set (normalized prefixes).
	Sparse []string
	// Optional entries are skipped by default syncs.
	Optional bool
	// Unknown holds the options this version does not understand, in order.
	Unknown []Option
	// Line is the 1-based line number the entry was parsed from (0 for an
	// entry that is not in a file yet).
	Line int
}

// Floating reports whether the entry follows a branch head instead of a pin.
func (e Entry) Floating() bool { return e.Float }

// Pinned reports whether the entry names a fixed commit.
func (e Entry) Pinned() bool { return e.Commit != "" }

// ParseError is a malformed .nipaexternals file or entry. Line is 0 when the
// error is not tied to one line (for example an entry built in code).
type ParseError struct {
	Line int
	Msg  string
}

func (e *ParseError) Error() string {
	if e.Line > 0 {
		return fmt.Sprintf("%s:%d: %s", FileName, e.Line, e.Msg)
	}
	return fmt.Sprintf("%s: %s", FileName, e.Msg)
}

// Warning is a non-fatal remark about a line (an unknown option).
type Warning struct {
	Line int
	Msg  string
}

func (w Warning) String() string {
	return fmt.Sprintf("%s:%d: %s", FileName, w.Line, w.Msg)
}

func errorf(line int, format string, args ...any) *ParseError {
	return &ParseError{Line: line, Msg: fmt.Sprintf(format, args...)}
}

// Validate checks one entry on its own (not against other entries) and
// normalizes its Path, Root and Sparse in place.
func (e *Entry) Validate() error {
	return e.validate(e.Line)
}

func (e *Entry) validate(line int) error {
	p, err := normalizeRelPath(e.Path, "path")
	if err != nil {
		return errorf(line, "%v", err)
	}
	if p == FileName {
		return errorf(line, "path %q must not be the externals file itself", e.Path)
	}
	e.Path = p
	if strings.TrimSpace(e.URL) == "" {
		return errorf(line, "external %q has no url", e.Path)
	}
	ref, err := ParseRef(e.URL)
	if err != nil {
		return errorf(line, "external %q: %v", e.Path, err)
	}
	if e.Commit != "" && !validCommit(e.Commit) {
		return errorf(line, "external %q: invalid commit %q: expected a base36 commit id or hex hash", e.Path, e.Commit)
	}
	if e.Float && e.Commit != "" {
		return errorf(line, "external %q: float cannot be combined with commit=; remove one of them", e.Path)
	}
	if e.Float && e.Branch == "" {
		return errorf(line, "external %q: float needs branch=<name>", e.Path)
	}
	if e.Branch != "" && e.Commit == "" && !e.Float {
		return errorf(line, "external %q: branch= without commit= floats on the branch head; add commit=<id> to pin it or the keyword float to follow the branch", e.Path)
	}
	if e.Root != "" {
		if ref.Path != "" {
			return errorf(line, "external %q: root= cannot be combined with a url path (%q); use one of them", e.Path, ref.Path)
		}
		root, err := normalizeRelPath(e.Root, "root")
		if err != nil {
			return errorf(line, "external %q: %v", e.Path, err)
		}
		e.Root = root
	}
	if e.Sparse != nil {
		sparse := make([]string, 0, len(e.Sparse))
		for _, s := range e.Sparse {
			n, err := normalizeRelPath(s, "sparse prefix")
			if err != nil {
				return errorf(line, "external %q: %v", e.Path, err)
			}
			sparse = append(sparse, n)
		}
		if len(sparse) == 0 {
			return errorf(line, "external %q: sparse= needs at least one prefix", e.Path)
		}
		e.Sparse = sparse
	}
	return nil
}

func validCommit(c string) bool {
	if _, err := domain.ParseHashHex(c); err == nil {
		return true
	}
	id, err := snow.ParseBase36(c)
	return err == nil && id > 0
}

// normalizeRelPath normalizes a slash separated repository path that must not
// be the root, contain "..", or name the .nipa metadata folder.
func normalizeRelPath(raw, what string) (string, error) {
	p, err := domain.NormalizePathPrefix(raw)
	if err != nil {
		return "", fmt.Errorf("invalid %s %q: must not contain a .. segment", what, raw)
	}
	if p == "" {
		return "", fmt.Errorf("invalid %s %q: must not be the project root", what, raw)
	}
	for _, seg := range strings.Split(p, "/") {
		if seg != strings.TrimSpace(seg) {
			return "", fmt.Errorf("invalid %s %q: a name starts or ends with a space", what, raw)
		}
		if err := domain.ValidateLocalPathSegment(seg); err != nil {
			return "", fmt.Errorf("invalid %s %q: %s", what, raw, domainMessage(err))
		}
	}
	return p, nil
}

func domainMessage(err error) string {
	if de, ok := err.(*domain.Error); ok {
		return de.Message
	}
	return err.Error()
}

// checkSet validates that entry paths are unique and that none covers
// another.
func checkSet(entries []*Entry) error {
	sorted := make([]*Entry, len(entries))
	copy(sorted, entries)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Path < sorted[j].Path })
	for i := 0; i < len(sorted); i++ {
		for j := i + 1; j < len(sorted); j++ {
			a, b := sorted[i], sorted[j]
			if a.Path == b.Path {
				return errorf(laterLine(a, b), "duplicate external path %q (also on line %d)", a.Path, earlierLine(a, b))
			}
			if domain.PrefixCovers(a.Path, b.Path) {
				return errorf(laterLine(a, b), "external %q is inside external %q; nest it in that project's own %s instead", b.Path, a.Path, FileName)
			}
			if !strings.HasPrefix(b.Path, a.Path) {
				break
			}
		}
	}
	return nil
}

func laterLine(a, b *Entry) int {
	if a.Line > b.Line {
		return a.Line
	}
	return b.Line
}

func earlierLine(a, b *Entry) int {
	if a.Line < b.Line {
		return a.Line
	}
	return b.Line
}
