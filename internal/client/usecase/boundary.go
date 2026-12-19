package usecase

import (
	"github.com/nipalab/nipa/internal/client/boundary"
)

// checkTargetsOutsideBoundaries refuses command targets (raw, as the user
// typed them relative to the root) at or inside a parent boundary: a declared
// external or a nested working copy. Targets that do not normalize are left
// to the command's own validation.
func checkTargetsOutsideBoundaries(root string, targets []string) error {
	var bounds *boundary.Set
	for _, raw := range targets {
		t, err := normalizeTarget(raw)
		if err != nil || t == "" {
			continue
		}
		if bounds == nil {
			bounds = boundary.Load(root)
		}
		if err := bounds.Check(t); err != nil {
			return err
		}
	}
	return nil
}

// boundaryFilter tells the tracked paths a command must leave alone because
// they lie at or inside a parent boundary of root: the parent never writes,
// creates, deletes or stats a file there, it belongs to the nested working
// copy. The boundary set is loaded on first use and memoized, so asking
// about many paths costs one Lstat per folder on their way (none below a
// boundary). Not safe for concurrent use.
type boundaryFilter struct {
	root string
	set  *boundary.Set
}

func newBoundaryFilter(root string) *boundaryFilter {
	return &boundaryFilter{root: root}
}

// covers reports whether the tracked (server) path p is at or inside a
// boundary. The boundary is on disk, so p is asked as its disk path; a path
// outside the working root is no boundary's (the write guard refuses it).
func (b *boundaryFilter) covers(p string) bool {
	if b.set == nil {
		b.set = boundary.Load(b.root).Memoize()
	}
	if b.root != "" {
		rel, ok := diskRel(b.root, p)
		if !ok {
			return false
		}
		p = rel
	}
	_, inside := b.set.Covering(p)
	return inside
}

// outside returns paths without the ones covers reports; paths itself when
// none is covered.
func (b *boundaryFilter) outside(paths []string) []string {
	for i, p := range paths {
		if !b.covers(p) {
			continue
		}
		out := append(make([]string, 0, len(paths)-1), paths[:i]...)
		for _, q := range paths[i+1:] {
			if !b.covers(q) {
				out = append(out, q)
			}
		}
		return out
	}
	return paths
}

// outsideBoundaries is boundaryFilter.outside for one list of paths below
// root.
func outsideBoundaries(root string, paths []string) []string {
	if len(paths) == 0 {
		return paths
	}
	return newBoundaryFilter(root).outside(paths)
}
