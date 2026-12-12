package usecase

import (
	"context"
	"sync"

	"golang.org/x/sync/errgroup"

	"github.com/nipalab/nipa/internal/diff"
	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/snow"
)

// diffLoadWorkers bounds how many file contents one diff loads at once.
const diffLoadWorkers = 16

// diffContentLimit is the most bytes of one side a diff loads: every renderer
// of a server-side diff applies diff.DefaultBudget, which omits a side larger
// than this, so the rest of such a file is never needed.
var diffContentLimit = int64(diff.DefaultBudget.MaxBytes)

type diffContentKey struct {
	hash     domain.Hash
	encoding string
}

type diffContent struct {
	data []byte
	ok   bool
}

// diffContents holds the side contents of one diff, each loaded at most once
// and shared by rename detection and the attached contents.
type diffContents struct {
	limit    int64
	contents map[diffContentKey]diffContent
	get      func(domain.Hash) ([]byte, error)
}

func diffKey(e diff.Entry) diffContentKey {
	return diffContentKey{hash: e.Hash, encoding: e.Encoding}
}

// diffChanges is diff.TreeDiffEntries with the text contents of every changed
// side loaded up front, concurrently and at most once each, after one chunk
// location prefetch, and capped at diffContentLimit bytes per side.
func (b *Branch) diffChanges(ctx context.Context, projectID snow.ID, baseEntries, headEntries map[string]diff.Entry) ([]diff.FileDiff, error) {
	loadChunk := b.loadChunk(ctx, projectID)
	if loadChunk == nil {
		return diff.TreeDiffEntries(baseEntries, headEntries, nil), nil
	}
	changes := diff.Compare(baseEntries, headEntries)
	contents, err := b.preloadDiffContents(ctx, projectID, changes, loadChunk, diffContentLimit)
	if err != nil {
		return nil, err
	}
	changes = diff.DetectRenames(changes, contents.forRename)
	return diff.AttachContents(changes, contents.forAttach), nil
}

// changedTextEntries lists the distinct non-binary sides of changes: the ones
// rename detection and the attached contents read.
func changedTextEntries(changes []diff.Change) []diff.Entry {
	var entries []diff.Entry
	seen := make(map[diffContentKey]bool)
	add := func(e diff.Entry) {
		if e.IsBinary || seen[diffKey(e)] {
			return
		}
		seen[diffKey(e)] = true
		entries = append(entries, e)
	}
	for _, c := range changes {
		switch c.Status {
		case diff.Added:
			add(c.New)
		case diff.Deleted:
			add(c.Old)
		default:
			add(c.Old)
			add(c.New)
		}
	}
	return entries
}

// preloadDiffContents loads the text sides of changes with a bounded worker
// pool. A side whose load fails is kept as unavailable; only a cancelled ctx
// fails the call.
func (b *Branch) preloadDiffContents(ctx context.Context, projectID snow.ID, changes []diff.Change, loadChunk func(domain.Hash) ([]byte, error), limit int64) (*diffContents, error) {
	entries := changedTextEntries(changes)
	shared := newSharedChunks(entries, loadChunk)
	if prefetcher, ok := b.chunks.(chunkPrefetcher); ok && len(shared.order) > 0 {
		// Best effort: without it every chunk read resolves its own location.
		_ = prefetcher.Prefetch(ctx, projectID, shared.order)
	}

	results := make([]diffContent, len(entries))
	var g errgroup.Group
	g.SetLimit(diffLoadWorkers)
	for i, e := range entries {
		if ctx.Err() != nil {
			break
		}
		g.Go(func() error {
			if ctx.Err() != nil {
				return nil
			}
			data, err := diff.LoadContentLimit(shared.get, e, limit)
			results[i] = diffContent{data: data, ok: err == nil}
			return nil
		})
	}
	_ = g.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	contents := &diffContents{
		limit:    limit,
		contents: make(map[diffContentKey]diffContent, len(entries)),
		get:      loadChunk,
	}
	for i, e := range entries {
		contents.contents[diffKey(e)] = results[i]
	}
	return contents, nil
}

func (c *diffContents) lookup(e diff.Entry) diffContent {
	if content, ok := c.contents[diffKey(e)]; ok {
		return content
	}
	data, err := diff.LoadContentLimit(c.get, e, c.limit)
	return diffContent{data: data, ok: err == nil}
}

// forRename serves rename detection. A side cut at the limit is reported
// unavailable so its similarity falls back to chunk overlap instead of being
// scored on a prefix.
func (c *diffContents) forRename(e diff.Entry) ([]byte, bool) {
	if e.IsBinary {
		return nil, true
	}
	content := c.lookup(e)
	if !content.ok || int64(len(content.data)) > c.limit {
		return nil, false
	}
	return content.data, true
}

// forAttach serves the attached contents. A side cut at the limit keeps its
// limit+1 bytes, which the renderers' budget marks too large as before.
func (c *diffContents) forAttach(e diff.Entry, _ bool) ([]byte, bool) {
	if e.IsBinary {
		return nil, true
	}
	content := c.lookup(e)
	return content.data, content.ok
}

// sharedChunks reads each chunk referenced by more than one side once (an old
// and new version of a modified file share most chunks) and drops it after its
// last reader. Chunks referenced once go straight to the store.
type sharedChunks struct {
	fetch func(domain.Hash) ([]byte, error)
	order []domain.Hash

	mu     sync.Mutex
	chunks map[domain.Hash]*sharedChunk
}

type sharedChunk struct {
	refs    int
	started bool
	done    chan struct{}
	data    []byte
	err     error
}

func newSharedChunks(entries []diff.Entry, get func(domain.Hash) ([]byte, error)) *sharedChunks {
	refs := make(map[domain.Hash]int)
	var order []domain.Hash
	for _, e := range entries {
		for _, h := range e.ChunkHashes {
			if refs[h] == 0 {
				order = append(order, h)
			}
			refs[h]++
		}
	}
	s := &sharedChunks{fetch: get, order: order, chunks: make(map[domain.Hash]*sharedChunk)}
	for h, n := range refs {
		if n > 1 {
			s.chunks[h] = &sharedChunk{refs: n, done: make(chan struct{})}
		}
	}
	return s
}

func (s *sharedChunks) get(hash domain.Hash) ([]byte, error) {
	s.mu.Lock()
	c, ok := s.chunks[hash]
	if !ok {
		s.mu.Unlock()
		return s.fetch(hash)
	}
	c.refs--
	if c.refs <= 0 {
		delete(s.chunks, hash)
	}
	if c.started {
		s.mu.Unlock()
		<-c.done
		return c.data, c.err
	}
	c.started = true
	s.mu.Unlock()
	c.data, c.err = s.fetch(hash)
	close(c.done)
	return c.data, c.err
}
