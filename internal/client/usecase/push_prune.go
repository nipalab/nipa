package usecase

import (
	"log/slog"

	clientDomain "github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/domain"
)

// chunkUserFinder finds the tracked files that list any chunk of a set
// through the local chunk-to-file index: the cost follows the hashes and
// their matches, never the number of tracked files.
type chunkUserFinder interface {
	FilesWithAnyChunk(hashes []domain.Hash) ([]clientDomain.SnapshotFile, error)
}

// pushCacheEffect is what a successful push can have left unreferenced in
// the object cache.
type pushCacheEffect struct {
	// applied is true when the stored tree was brought to the pushed commit
	// by the local apply: only the rows of paths changed, so only chunks can
	// have lost their last reference.
	applied bool
	// paths are the pushed files, whose rows the push rewrote.
	paths []string
	// chunks are the chunks of the previous rows of the pushed and removed
	// files, and of the rows the push wrote (the push caches some of those
	// for rows that end up not keeping them).
	chunks []domain.Hash
	// sweep is set when the push touched too many chunks for a targeted
	// prune to be the cheaper one: the full sweep runs instead, which holds
	// only the chunks the cache keeps.
	sweep bool
}

// maxTargetedPruneChunks is the most chunk references a push may touch for
// its prune to look them up one by one; a bigger push (a first push of a
// whole tree) is followed by the full sweep instead of a set of every chunk.
var maxTargetedPruneChunks = 1 << 17

func newPushCacheEffect(applied bool, base map[string]clientDomain.SnapshotFile, files []*domain.PushFile, removed []string) *pushCacheEffect {
	effect := &pushCacheEffect{applied: applied}
	if !applied {
		return effect
	}
	refs := 0
	for _, f := range files {
		refs += len(base[f.Path].Chunks) + len(f.ChunkHashes)
	}
	for _, path := range removed {
		refs += len(base[path].Chunks)
	}
	if refs > maxTargetedPruneChunks {
		effect.sweep = true
		return effect
	}
	seen := map[domain.Hash]bool{}
	add := func(hashes []domain.Hash) {
		for _, h := range hashes {
			if !seen[h] {
				seen[h] = true
				effect.chunks = append(effect.chunks, h)
			}
		}
	}
	for _, f := range files {
		effect.paths = append(effect.paths, f.Path)
		add(base[f.Path].Chunks)
		add(f.ChunkHashes)
	}
	for _, path := range removed {
		add(base[path].Chunks)
	}
	return effect
}

// targetedPruneRepo is a local repository that can prune a known set of
// chunks without listing the object cache or loading the snapshot.
type targetedPruneRepo interface {
	cacheLocalRepo
	MissingChunks(hashes []domain.Hash) ([]domain.Hash, error)
	SnapshotFiles(paths []string) (map[string]clientDomain.SnapshotFile, error)
	chunkUserFinder
	RemoveObjects(hashes []domain.Hash) (int, int64, error)
}

// pruneAfterPush prunes the object cache after a successful push. A push that
// was applied to the stored tree locally changed only the rows of the paths
// it sent, so the objects it can have orphaned are known (effect.chunks) and
// only those are checked and deleted. Every other push — one that concluded
// a merge or revert (nil effect) or saved a fetched manifest — and every
// repository without the by-path and by-chunk reads gets the full sweep.
func pruneAfterPush(lr any, effect *pushCacheEffect, err error) {
	if err != nil {
		return
	}
	if repo, ok := lr.(targetedPruneRepo); ok && effect != nil && effect.applied && !effect.sweep {
		if _, pruneErr := pruneChunks(repo, effect.chunks, effect.paths); pruneErr != nil {
			slog.Warn("local cache prune failed", "error", pruneErr)
		}
		return
	}
	pruneAfterSuccess(lr, nil)
}

// pruneChunks deletes those of the candidate objects that no snapshot file
// keeps, by the rule of the full sweep (pruneCache): an object stays while a
// tracked file that is cached in the pristine store (cachedInPristine) lists
// it as a chunk. It never deletes an object outside candidates, and runs
// under the same guard as the full sweep. changed names the paths whose rows
// were just rewritten; they are read first because they settle the chunks
// the push itself stored, so a chunk a changed file keeps is not looked up
// (and a popular one does not bring back every file sharing it). The cached
// candidates left are looked up in the chunk index by unkeptChunks.
func pruneChunks(lr targetedPruneRepo, candidates []domain.Hash, changed []string) (PruneResult, error) {
	cached, err := cachedChunks(lr, candidates)
	if err != nil {
		return PruneResult{}, err
	}
	if len(cached) == 0 {
		// Nothing the push touched is in the cache: it orphaned nothing.
		return PruneResult{}, nil
	}
	release, skipped, err := pruneGuard(lr)
	if err != nil {
		return PruneResult{}, err
	}
	if skipped != nil {
		return *skipped, nil
	}
	defer release()

	pins, err := lr.ListPins()
	if err != nil {
		return PruneResult{}, err
	}
	rows, err := lr.SnapshotFiles(changed)
	if err != nil {
		return PruneResult{}, err
	}
	keep := map[domain.Hash]bool{}
	for _, f := range rows {
		if cachedInPristine(f, pins) {
			for _, h := range f.Chunks {
				keep[h] = true
			}
		}
	}
	unsettled := cached[:0]
	for _, h := range cached {
		if !keep[h] {
			unsettled = append(unsettled, h)
		}
	}
	orphans, err := unkeptChunks(lr, unsettled, pins)
	if err != nil {
		return PruneResult{}, err
	}
	files, freed, err := lr.RemoveObjects(orphans)
	return PruneResult{Objects: files, Bytes: freed}, err
}

// unkeptChunks returns the chunks of hashes that no tracked file cached in
// the pristine store lists, with one index lookup for all of them.
func unkeptChunks(lr chunkUserFinder, hashes []domain.Hash, pins []string) ([]domain.Hash, error) {
	if len(hashes) == 0 {
		return nil, nil
	}
	users, err := lr.FilesWithAnyChunk(hashes)
	if err != nil {
		return nil, err
	}
	wanted := make(map[domain.Hash]bool, len(hashes))
	for _, h := range hashes {
		wanted[h] = true
	}
	kept := map[domain.Hash]bool{}
	for _, f := range users {
		if !cachedInPristine(f, pins) {
			continue
		}
		for _, h := range f.Chunks {
			if wanted[h] {
				kept[h] = true
			}
		}
	}
	var orphans []domain.Hash
	for _, h := range hashes {
		if !kept[h] {
			orphans = append(orphans, h)
		}
	}
	return orphans, nil
}

// pruneCandidates prunes, after a successful command, the cached objects the
// command can have orphaned (candidates) by the rule of the full sweep,
// without loading the snapshot or listing the cache, when the repository has
// the by-path and by-chunk reads (targetedPruneRepo). Any other repository
// gets the full sweep.
func pruneCandidates(lr any, candidates []domain.Hash, err error) {
	if err != nil {
		return
	}
	if repo, ok := lr.(targetedPruneRepo); ok {
		if _, pruneErr := pruneChunks(repo, candidates, nil); pruneErr != nil {
			slog.Warn("local cache prune failed", "error", pruneErr)
		}
		return
	}
	pruneAfterSuccess(lr, nil)
}

// cachedChunks returns the candidates that have an object in the cache.
func cachedChunks(lr targetedPruneRepo, candidates []domain.Hash) ([]domain.Hash, error) {
	if len(candidates) == 0 {
		return nil, nil
	}
	missing, err := lr.MissingChunks(candidates)
	if err != nil {
		return nil, err
	}
	absent := make(map[domain.Hash]bool, len(missing))
	for _, h := range missing {
		absent[h] = true
	}
	seen := make(map[domain.Hash]bool, len(candidates))
	var cached []domain.Hash
	for _, h := range candidates {
		if absent[h] || seen[h] {
			continue
		}
		seen[h] = true
		cached = append(cached, h)
	}
	return cached, nil
}
