package usecase

import (
	"context"

	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/snow"
)

// chunkGrantLookup answers which chunks were granted to a user
// (ChunkGrantRepository.GrantedChunks).
type chunkGrantLookup interface {
	GrantedChunks(ctx context.Context, projectID, userID snow.ID, hashes []domain.Hash) (map[domain.Hash]struct{}, error)
}

// visibleChunkSource is the download visibility rule (Branch).
type visibleChunkSource interface {
	visibleChunksUnder(ctx context.Context, projectID snow.ID, commitIDs []string, filter *PathFilter) ([]domain.Hash, error)
}

// WithChunkAccess makes a push by a path-restricted caller reference only
// chunks they may know: granted to them (ChunkGrantRepository) or visible to
// them in the commits the push builds on. Without it (tests) a push may
// reference any chunk the project holds.
func (p *Push) WithChunkAccess(grants chunkGrantLookup, visible visibleChunkSource) *Push {
	p.chunkGrants = grants
	p.visible = visible
	return p
}

// checkChunkAccess refuses a push by a caller whose read right does not cover
// the whole project when a file references a chunk that is neither granted to
// them nor visible to them in bases (the head and the second parent, the
// commits the push builds on). A chunk row is the project's link to the
// content, so without this a restricted writer could name the hash of a
// file in a folder they cannot read in a file of their own, and download it
// from there.
//
// The refusal is the one the push gets for a chunk the project does not hold
// at all ("missing chunk data for <hash>", first offending hash in file
// order), so it does not tell the two apart. Whole-project callers return
// after the filter check, which reads the rule set the push's access check
// cached: no statement. A restricted caller costs one batched grant lookup,
// plus the visible set of the bases (the cache downloads share) only when
// some chunk is not granted.
func (p *Push) checkChunkAccess(ctx context.Context, projectID, userID snow.ID, files []*domain.PushFile, bases ...*domain.Commit) error {
	if p.chunkGrants == nil {
		return nil
	}
	filter, err := p.permUc.CompileFilter(ctx, projectID, domain.PermissionRead)
	if err != nil {
		return err
	}
	if filter.Unrestricted() {
		return nil
	}
	var hashes []domain.Hash
	seen := map[domain.Hash]struct{}{}
	for _, file := range files {
		for _, hash := range file.ChunkHashes {
			if _, ok := seen[hash]; ok {
				continue
			}
			seen[hash] = struct{}{}
			hashes = append(hashes, hash)
		}
	}
	if len(hashes) == 0 {
		return nil
	}
	granted, err := p.chunkGrants.GrantedChunks(ctx, projectID, userID, hashes)
	if err != nil {
		return err
	}
	pending := keepHashes(hashes, func(hash domain.Hash) bool {
		_, ok := granted[hash]
		return !ok
	})
	if len(pending) == 0 {
		return nil
	}
	var commitIDs []string
	for _, base := range bases {
		if base != nil {
			commitIDs = append(commitIDs, base.ID.Base36())
		}
	}
	if len(commitIDs) > 0 && p.visible != nil {
		visible, err := p.visible.visibleChunksUnder(ctx, projectID, commitIDs, filter)
		if err != nil {
			return err
		}
		pending = keepHashes(pending, func(hash domain.Hash) bool { return !hashInSorted(visible, hash) })
	}
	if len(pending) > 0 {
		return domain.NewErrorUser("missing chunk data for " + pending[0].String())
	}
	return nil
}
