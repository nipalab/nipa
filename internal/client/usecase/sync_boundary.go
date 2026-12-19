package usecase

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"sync"

	"github.com/nipalab/nipa/internal/chunker"
	"github.com/nipalab/nipa/internal/client/boundary"
	clientDomain "github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/externals"
)

// maxExternalsFileBytes bounds the root .nipaexternals a sync fetches to
// learn its boundaries; a bigger one declares nothing (like one that does
// not parse), so a pathological tree costs no big download up front.
const maxExternalsFileBytes = 1 << 20

// chunkCache is the object cache a sync reads chunks from and stores the
// downloaded ones in.
type chunkCache interface {
	LoadChunk(hash domain.Hash) ([]byte, error)
	StoreChunks(chunks []*domain.ChunkData) error
}

// syncBoundaries is the parent boundary of a sync to a target tree whose root
// .nipaexternals is ext (nil when the target has none). The declared paths
// come from the target's file, not the one on disk, which is absent (a
// clone) or stale (an update that adds, changes or removes the file) while
// the plan runs; nested working copies are still found on disk. onDisk tells
// that the working file already holds ext's content (it is tracked with the
// same hash and mode and present), so it is read from disk; otherwise its
// chunks come from the object cache or are downloaded (and cached) before
// anything else is planned. The set is built once per sync and memoized, so
// every batch of the sync asks the same set.
func syncBoundaries(ctx context.Context, client chunkDownloader, cache chunkCache, root string, scope clientDomain.ChunkScope, ext *materializedFile, onDisk bool) (*boundary.Set, error) {
	var set *boundary.Set
	if !workingRootOf(root).IsIdentity() {
		// A re-rooted working copy holds no root .nipaexternals of the
		// project (boundary.Load): only nested working copies count.
		ext = nil
	}
	switch {
	case ext == nil:
		set = boundary.FromFile(root, nil, false)
	case onDisk:
		set = boundary.Load(root)
	case ext.SizeBytes > maxExternalsFileBytes:
		slog.Warn("ignoring the declared externals of the target tree", "file", externals.FileName, "bytes", ext.SizeBytes)
		set = boundary.FromFile(root, nil, false)
	default:
		data, err := fetchFileContent(ctx, client, cache, scope, *ext)
		if err != nil {
			return nil, err
		}
		set = boundary.FromFile(root, data, true)
	}
	if w := set.Warning(); w != nil {
		slog.Warn("the sync ignores the declared externals", "error", w)
	}
	return set.Memoize(), nil
}

// externalsOnDisk reports whether the working copy at root already holds the
// target's .nipaexternals ext: tracked (base) with the same hash and mode,
// and present on disk.
func externalsOnDisk(root string, ext *materializedFile, base clientDomain.SnapshotFile, tracked bool) bool {
	return ext != nil && tracked && base.Hash == ext.FileHash && base.Mode == ext.Mode && fileExists(root, externals.FileName)
}

// rootExternalsInTree is the root .nipaexternals of a tree, nil when it has
// none.
func rootExternalsInTree(tree *domain.TreeNode) *materializedFile {
	if tree == nil {
		return nil
	}
	for _, f := range tree.FileChildren {
		if f != nil && f.Name == externals.FileName {
			m := materializedFromTree(externals.FileName, f)
			return &m
		}
	}
	return nil
}

// fetchFileContent reads the plaintext of f: its chunks from cache (nil for
// none) when there, the others through the sync's download path (which
// verifies every chunk hash), stored in cache as they arrive so the plan
// that writes f does not download them again.
func fetchFileContent(ctx context.Context, client chunkDownloader, cache chunkCache, scope clientDomain.ChunkScope, f materializedFile) ([]byte, error) {
	stored := make(map[domain.Hash][]byte, len(f.ChunkHashes))
	var missing []domain.Hash
	for _, h := range f.ChunkHashes {
		if _, ok := stored[h]; ok {
			continue
		}
		if cache != nil {
			if data, err := cache.LoadChunk(h); err == nil {
				stored[h] = data
				continue
			}
		}
		stored[h] = nil
		missing = append(missing, h)
	}
	var mu sync.Mutex
	sink := func(c *domain.ChunkData) error {
		data := bytes.Clone(c.Data)
		mu.Lock()
		stored[c.Hash] = data
		mu.Unlock()
		if cache != nil {
			return cache.StoreChunks([]*domain.ChunkData{{Hash: c.Hash, Data: data}})
		}
		return nil
	}
	if err := downloadChunksStream(ctx, client, narrowChunkScope(scope, []materializedFile{f}), missing, 0, sink, nil); err != nil {
		return nil, err
	}
	out := make([]byte, 0, f.SizeBytes)
	for _, h := range f.ChunkHashes {
		var err error
		if out, err = chunker.DecodeAppend(out, f.Encoding, stored[h]); err != nil {
			return nil, fmt.Errorf("decode chunk %s for %s: %w", h, f.Path, err)
		}
	}
	if int64(len(out)) != f.SizeBytes {
		return nil, fmt.Errorf("content length mismatch for %s: got %d want %d", f.Path, len(out), f.SizeBytes)
	}
	return out, nil
}
