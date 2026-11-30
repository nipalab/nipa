package usecase

import (
	"context"

	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/snow"
)

// ChunkGrantRepository records the chunks a path-restricted caller may be
// told the project holds (chunk_grants): the ones they proved to hold by
// uploading them. A grant is tied to the project's chunk row, so it goes away
// with the row and never vouches for content stored again later.
type ChunkGrantRepository interface {
	// GrantChunks grants the user the project's rows of hashes; hashes
	// without a row get nothing. It joins the transaction ctx carries.
	GrantChunks(ctx context.Context, projectID, userID snow.ID, hashes []domain.Hash) error
	// GrantedChunks returns the hashes, among hashes, whose row is granted
	// to the user.
	GrantedChunks(ctx context.Context, projectID, userID snow.ID, hashes []domain.Hash) (map[domain.Hash]struct{}, error)
}

// ChunkUploader is the caller of an upload presign or confirm, as far as
// dedup goes. Scope is the caller's read scope (Branch.ChunkReadScope): a
// caller who may read every path (ChunkReadProject) may learn which chunks
// the project holds, since they could download every one of them. Any other
// caller (the zero value, ChunkReadPaths) must not: the project's rows are
// answered for them only when known to them, i.e. granted
// (ChunkGrantRepository) or visible to them in the commits their push builds
// on (the download rule; Branch.ChunkUploader validates the commits), so
// neither presign, nor confirm, nor the quota checks tell apart a chunk
// stored only in paths they cannot read from one the project does not hold.
type ChunkUploader struct {
	UserID snow.ID
	Scope  ChunkReadScope

	// visible, filter and commitIDs answer the download rule for a
	// restricted caller who named the commits of their push.
	visible   visibleChunkSource
	filter    *PathFilter
	commitIDs []string
}

// WholeProjectUploader is a caller who may read every path of the project:
// dedup answers from the project's rows as they are.
var WholeProjectUploader = ChunkUploader{Scope: ChunkReadProject}

func (u ChunkUploader) restricted() bool {
	return u.Scope != ChunkReadProject
}

// WithChunkGrants attaches the grant records path-restricted uploaders are
// answered from. Without them (tests) such a caller is never told a chunk is
// stored and no grant is written.
func (c *Chunk) WithChunkGrants(grants ChunkGrantRepository) *Chunk {
	c.grants = grants
	return c
}

// grantedChunks returns the hashes granted to the uploader; nothing without
// grant records or hashes.
func (c *Chunk) grantedChunks(ctx context.Context, projectID snow.ID, uploader ChunkUploader, hashes []domain.Hash) (map[domain.Hash]struct{}, error) {
	if c.grants == nil || len(hashes) == 0 {
		return map[domain.Hash]struct{}{}, nil
	}
	return c.grants.GrantedChunks(ctx, projectID, uploader.UserID, hashes)
}

// knownChunks returns, among hashes (rows of the project), the ones granted
// to the uploader and the ones known to them: granted, or visible to them in
// the commits they named (the download rule, from the visible-set cache
// downloads share, asked only when some hash is not granted). Nothing is
// asked for no hashes.
func (c *Chunk) knownChunks(ctx context.Context, projectID snow.ID, uploader ChunkUploader, hashes []domain.Hash) (granted, known map[domain.Hash]struct{}, err error) {
	granted, err = c.grantedChunks(ctx, projectID, uploader, hashes)
	if err != nil {
		return nil, nil, err
	}
	known = make(map[domain.Hash]struct{}, len(hashes))
	var pending []domain.Hash
	for _, hash := range hashes {
		if _, ok := granted[hash]; ok {
			known[hash] = struct{}{}
			continue
		}
		pending = append(pending, hash)
	}
	if len(pending) == 0 || uploader.visible == nil || len(uploader.commitIDs) == 0 {
		return granted, known, nil
	}
	visible, err := uploader.visible.visibleChunksUnder(ctx, projectID, uploader.commitIDs, uploader.filter)
	if err != nil {
		return nil, nil, err
	}
	for _, hash := range pending {
		if hashInSorted(visible, hash) {
			known[hash] = struct{}{}
		}
	}
	return granted, known, nil
}

// visibleRecords narrows the project's rows to what the uploader may be told
// about: all of them for a whole-project caller (no query), only the known
// ones (knownChunks) for a path-restricted caller (one batched grant lookup,
// none when no row was found, plus the visible set when some row is not
// granted). The rows left out are answered exactly as if they did not exist.
func (c *Chunk) visibleRecords(ctx context.Context, projectID snow.ID, uploader ChunkUploader, recorded map[domain.Hash]ChunkRecord) (visible map[domain.Hash]ChunkRecord, granted map[domain.Hash]struct{}, err error) {
	if !uploader.restricted() || len(recorded) == 0 {
		return recorded, nil, nil
	}
	var known map[domain.Hash]struct{}
	granted, known, err = c.knownChunks(ctx, projectID, uploader, hashesOfRecords(recorded))
	if err != nil {
		return nil, nil, err
	}
	visible = make(map[domain.Hash]ChunkRecord, len(known))
	for hash, record := range recorded {
		if _, ok := known[hash]; ok {
			visible[hash] = record
		}
	}
	return visible, granted, nil
}

func hashesOfRecords(recorded map[domain.Hash]ChunkRecord) []domain.Hash {
	hashes := make([]domain.Hash, 0, len(recorded))
	for hash := range recorded {
		hashes = append(hashes, hash)
	}
	return hashes
}

// uploadAccess is what confirm may rely on for one uploader. For a
// whole-project caller it changes nothing. For a path-restricted caller:
//
//   - a row neither granted nor visible to them (knownChunks) is hidden: the
//     chunk counts as new for the quota check and is never trusted from the
//     row;
//   - when their uploads go through the server (bundles, so every upload has a
//     receipt), a chunk is present only with a valid receipt or when known: the
//     store is not read for the others, since an object put there by another
//     user would otherwise vouch for bytes the caller never sent;
//   - when they upload straight to an own-storage bucket (no receipts), a
//     chunk is present when its object reads back, but only one whose row this
//     confirm creates is granted: an existing row is no proof the caller held
//     the bytes.
type uploadAccess struct {
	restricted bool
	proof      bool
	granted    map[domain.Hash]struct{}
	known      map[domain.Hash]struct{}
}

func (c *Chunk) uploadAccessFor(ctx context.Context, resolved ProjectStore, projectID snow.ID, uploader ChunkUploader, recorded map[domain.Hash]ChunkRecord) (uploadAccess, error) {
	if !uploader.restricted() {
		return uploadAccess{}, nil
	}
	_, direct := c.directUploads(resolved, uploader)
	access := uploadAccess{restricted: true, proof: !direct}
	granted, known, err := c.knownChunks(ctx, projectID, uploader, hashesOfRecords(recorded))
	if err != nil {
		return uploadAccess{}, err
	}
	access.granted, access.known = granted, known
	return access, nil
}

func (a uploadAccess) isGranted(hash domain.Hash) bool {
	_, ok := a.granted[hash]
	return ok
}

func (a uploadAccess) isKnown(hash domain.Hash) bool {
	_, ok := a.known[hash]
	return ok
}

// mayReadBack reports whether confirm may check the store for a chunk that
// came without a valid receipt.
func (a uploadAccess) mayReadBack(hash domain.Hash) bool {
	return !a.restricted || !a.proof || a.isKnown(hash)
}

// hidden reports whether a present chunk's existing row is one the caller
// must not learn about.
func (a uploadAccess) hidden(hash domain.Hash) bool {
	return a.restricted && !a.isKnown(hash)
}

// grants reports whether a present chunk is granted to the caller by this
// confirm: one they sent through the server, one whose row their own direct
// upload creates, or one they may already read in the commits they named (a
// revert or restore reintroducing content of another revision: the push
// check only sees the head and second parent, so the grant carries it).
func (a uploadAccess) grants(hash domain.Hash, receipted, recorded bool) bool {
	if !a.restricted || a.isGranted(hash) {
		return false
	}
	return receipted || !recorded || a.isKnown(hash)
}
