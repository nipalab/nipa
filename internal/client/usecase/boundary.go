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
