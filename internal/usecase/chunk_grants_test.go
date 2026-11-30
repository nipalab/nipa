package usecase

import (
	"bytes"
	"context"
	"errors"
	"io"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/nipalab/nipa/internal/chunkbundle"
	"github.com/nipalab/nipa/internal/chunker"
	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/snow"
	"github.com/nipalab/nipa/internal/storage"
)

const restrictedUserID snow.ID = 77

var restrictedUploader = ChunkUploader{UserID: restrictedUserID, Scope: ChunkReadPaths}

type grantKey struct {
	project snow.ID
	user    snow.ID
	hash    domain.Hash
}

// fakeChunkGrants keeps grants like chunk_grants: only on a row the chunk repo
// holds.
type fakeChunkGrants struct {
	mu       sync.Mutex
	rows     *fakeChunkRepo
	grants   map[grantKey]bool
	lookups  int
	writes   int
	lookErr  error
	writeErr error
	// onGrant runs before a grant is written (transaction checks).
	onGrant func(ctx context.Context)
}

func newFakeChunkGrants(rows *fakeChunkRepo) *fakeChunkGrants {
	return &fakeChunkGrants{rows: rows, grants: map[grantKey]bool{}}
}

func (g *fakeChunkGrants) GrantChunks(ctx context.Context, projectID, userID snow.ID, hashes []domain.Hash) error {
	if g.onGrant != nil {
		g.onGrant(ctx)
	}
	g.mu.Lock()
	g.writes++
	g.mu.Unlock()
	if g.writeErr != nil {
		return g.writeErr
	}
	for _, hash := range hashes {
		if !g.rows.has(projectID, hash) {
			continue
		}
		g.mu.Lock()
		g.grants[grantKey{projectID, userID, hash}] = true
		g.mu.Unlock()
	}
	return nil
}

func (g *fakeChunkGrants) GrantedChunks(_ context.Context, projectID, userID snow.ID, hashes []domain.Hash) (map[domain.Hash]struct{}, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.lookups++
	if g.lookErr != nil {
		return nil, g.lookErr
	}
	out := map[domain.Hash]struct{}{}
	for _, hash := range hashes {
		if g.grants[grantKey{projectID, userID, hash}] {
			out[hash] = struct{}{}
		}
	}
	return out, nil
}

func (g *fakeChunkGrants) grant(projectID, userID snow.ID, hash domain.Hash) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.grants[grantKey{projectID, userID, hash}] = true
}

func (g *fakeChunkGrants) granted(projectID, userID snow.ID, hash domain.Hash) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.grants[grantKey{projectID, userID, hash}]
}

// grantFixture is a project holding a chunk the restricted uploader cannot
// see (hidden: another user's, in paths they cannot read) and one granted to
// them, both with their object stored.
type grantFixture struct {
	uc      *Chunk
	store   *stubChunkStore
	repo    *fakeChunkRepo
	grants  *fakeChunkGrants
	hidden  []byte
	granted []byte
	fresh   []byte
}

func newGrantFixture(t *testing.T, store storage.ChunkStore, stub *stubChunkStore) *grantFixture {
	t.Helper()
	f := &grantFixture{
		store:   stub,
		hidden:  []byte("secret folder content"),
		granted: []byte("content the writer uploaded before"),
		fresh:   []byte("content nobody stored yet"),
	}
	f.uc, f.repo = newLinkFixture(t, store)
	f.grants = newFakeChunkGrants(f.repo)
	f.uc.WithChunkGrants(f.grants)
	for _, data := range [][]byte{f.hidden, f.granted} {
		hash := chunker.Sum(data)
		stub.data[ck(hash)] = data
		f.repo.record(testProject.ID, hash, int64(len(data)))
	}
	f.grants.grant(testProject.ID, restrictedUserID, chunker.Sum(f.granted))
	return f
}

func refsOf(chunks ...[]byte) []ChunkRef {
	refs := make([]ChunkRef, 0, len(chunks))
	for _, data := range chunks {
		refs = append(refs, ChunkRef{Hash: chunker.Sum(data), SizeBytes: int64(len(data))})
	}
	return refs
}

func bundleReceipts(t *testing.T, uc *Chunk, chunks ...[]byte) []ChunkReceipt {
	t.Helper()
	entries := make([]chunkbundle.Entry, 0, len(chunks))
	for _, data := range chunks {
		entries = append(entries, chunkbundle.Entry{Hash: chunker.Sum(data), Data: data})
	}
	body, err := io.ReadAll(chunkbundle.NewEncoder(entries))
	require.NoError(t, err)
	receipts, err := uc.StoreBundle(context.Background(), testProject.ID, bytes.NewReader(body), int64(len(body)), len(entries))
	require.NoError(t, err)
	return receipts
}

// A path-restricted writer asking about a chunk stored only for others gets
// exactly the answer of a chunk nobody stored; a chunk granted to them is
// already stored; a whole-project writer sees every row, and its presign
// never looks at grants.
func TestChunk_PresignUploadURLsAs_RestrictedSeesOnlyGrantedRows(t *testing.T) {
	ctx := context.Background()
	stub := newStubChunkStore()
	f := newGrantFixture(t, stub, stub)
	refs := refsOf(f.hidden, f.granted, f.fresh)

	restricted, err := f.uc.PresignUploadURLsAs(ctx, restrictedUploader, testOrg, testProject, refs, 0, "")
	require.NoError(t, err)
	require.Len(t, restricted.URLs, 3)
	require.Equal(t, ChunkURL{Hash: refs[0].Hash}, restricted.URLs[0], "hidden: needs upload")
	require.Equal(t, ChunkURL{Hash: refs[1].Hash, AlreadyStored: true}, restricted.URLs[1], "granted: already stored")
	require.Equal(t, ChunkURL{Hash: refs[2].Hash}, restricted.URLs[2], "fresh: needs upload")
	require.Equal(t, 2, restricted.BundleMaxChunks)
	require.NotEmpty(t, restricted.BundleURL)
	require.Equal(t, 1, f.grants.lookups, "one batched grant lookup per page")

	f.grants.lookups = 0
	whole, err := f.uc.PresignUploadURLs(ctx, testOrg, testProject, refs, 0, "")
	require.NoError(t, err)
	require.True(t, whole.URLs[0].AlreadyStored)
	require.True(t, whole.URLs[1].AlreadyStored)
	require.False(t, whole.URLs[2].AlreadyStored)
	require.Equal(t, 1, whole.BundleMaxChunks)
	require.Zero(t, f.grants.lookups, "whole-project callers never read grants")
}

// Without grant records a restricted writer is never told a chunk is stored.
func TestChunk_PresignUploadURLsAs_RestrictedWithoutGrantRecords(t *testing.T) {
	ctx := context.Background()
	stub := newStubChunkStore()
	data := []byte("stored")
	stub.data[ck(chunker.Sum(data))] = data
	uc, repo := newLinkFixture(t, stub)
	repo.record(testProject.ID, chunker.Sum(data), int64(len(data)))

	presign, err := uc.PresignUploadURLsAs(ctx, restrictedUploader, testOrg, testProject, refsOf(data), 0, "")
	require.NoError(t, err)
	require.False(t, presign.URLs[0].AlreadyStored)
}

func TestChunk_PresignUploadURLsAs_GrantLookupFails(t *testing.T) {
	stub := newStubChunkStore()
	f := newGrantFixture(t, stub, stub)
	f.grants.lookErr = errors.New("grants down")
	_, err := f.uc.PresignUploadURLsAs(context.Background(), restrictedUploader, testOrg, testProject, refsOf(f.hidden), 0, "")
	require.ErrorContains(t, err, "grants down")
}

type externalStores struct{ store storage.ChunkStore }

func (s externalStores) ForProject(context.Context, snow.ID) (ProjectStore, error) {
	return ProjectStore{Store: s.store, External: true}, nil
}

// A direct-transfer store hands a restricted writer bundles instead of
// presigned PUTs (a create-only PUT would answer 412 for a hidden object and
// prove nothing about their bytes), except on the project's own storage,
// whose bytes never go through the server.
func TestChunk_PresignUploadURLsAs_RestrictedUploadsThroughServer(t *testing.T) {
	ctx := context.Background()
	newDirect := func() *stubDirectChunkStore {
		return &stubDirectChunkStore{stubChunkStore: newStubChunkStore(), uploadTarget: storage.UploadTarget{URL: "https://bucket/put"}}
	}
	refs := refsOf([]byte("new content"))

	uc, _ := newLinkFixture(t, newDirect())
	whole, err := uc.PresignUploadURLs(ctx, testOrg, testProject, refs, 0, "")
	require.NoError(t, err)
	require.Equal(t, "https://bucket/put", whole.URLs[0].URL)
	require.Empty(t, whole.BundleURL)

	restricted, err := uc.PresignUploadURLsAs(ctx, restrictedUploader, testOrg, testProject, refs, 0, "")
	require.NoError(t, err)
	require.Empty(t, restricted.URLs[0].URL)
	require.NotEmpty(t, restricted.BundleURL)

	own, _ := newLinkFixture(t, nil)
	own.WithChunkStores(externalStores{store: newDirect()})
	external, err := own.PresignUploadURLsAs(ctx, restrictedUploader, testOrg, testProject, refs, 0, "")
	require.NoError(t, err)
	require.Equal(t, "https://bucket/put", external.URLs[0].URL, "own storage stays direct")
	require.Empty(t, external.BundleURL)
}

// The quota projection counts a row hidden from a restricted writer as new
// bytes, so a refusal never tells it apart from content the project lacks.
func TestChunk_PresignUploadURLsAs_RestrictedQuotaCountsHiddenRows(t *testing.T) {
	ctx := context.Background()
	stub := newStubChunkStore()
	f := newGrantFixture(t, stub, stub)
	hidden, granted := chunker.Sum(f.hidden), chunker.Sum(f.granted)
	ledger := NewMockStorageLedger(gomock.NewController(t))
	f.uc.WithStorageLedger(ledger)
	refs := refsOf(f.hidden, f.granted)
	ledger.EXPECT().AttributedSizes(gomock.Any(), testProject.ID, gomock.Any()).
		Return(map[domain.Hash]int64{hidden: int64(len(f.hidden)), granted: int64(len(f.granted))}, nil).Times(2)
	quota := domain.NewErrorQuotaExceeded("over quota")
	ledger.EXPECT().Headroom(gomock.Any(), testOrg, testProject, int64(len(f.hidden))).Return(quota)

	_, err := f.uc.PresignUploadURLsAs(ctx, restrictedUploader, testOrg, testProject, refs, 0, "")
	require.ErrorIs(t, err, quota)

	// The same refs for a whole-project caller add nothing: no Headroom call.
	_, err = f.uc.PresignUploadURLs(ctx, testOrg, testProject, refs, 0, "")
	require.NoError(t, err)

	f.grants.lookErr = errors.New("grants down")
	ledger.EXPECT().AttributedSizes(gomock.Any(), testProject.ID, gomock.Any()).
		Return(map[domain.Hash]int64{hidden: 1}, nil)
	_, err = f.uc.PresignUploadURLsAs(ctx, restrictedUploader, testOrg, testProject, refs, 0, "")
	require.ErrorContains(t, err, "grants down")
}

// A restricted writer re-uploading a chunk that exists only in paths hidden
// from them gets the answer of a fresh upload; the server records no second
// row, keeps one object, charges nothing again (the quota is checked as if
// the bytes were new), and grants them the chunk in the confirm's
// transaction.
func TestChunk_ConfirmUploadsAs_ReuploadedHiddenChunkLooksFresh(t *testing.T) {
	ctx := context.Background()
	stub := newStubChunkStore()
	f := newGrantFixture(t, stub, stub)
	hidden, fresh := chunker.Sum(f.hidden), chunker.Sum(f.fresh)
	tx := &chunkTxRecorder{}
	ledger := NewMockStorageLedger(gomock.NewController(t))
	f.uc.WithStorageLedger(ledger).WithTransactor(tx)
	f.grants.onGrant = func(ctx context.Context) {
		require.True(t, inFakeTx(ctx), "grants are written in the confirm's transaction")
	}

	receipts := bundleReceipts(t, f.uc, f.hidden, f.fresh)
	require.Len(t, stub.data, 3, "the hidden chunk's key is rewritten, not copied")

	ledger.EXPECT().Headroom(gomock.Any(), testOrg, testProject, int64(len(f.hidden)+len(f.fresh))).Return(nil)
	ledger.EXPECT().Attribute(gomock.Any(), testOrg, testProject, []LedgerChunk{{Hash: fresh, SizeBytes: int64(len(f.fresh))}}).Return(nil)
	missing, err := f.uc.ConfirmUploadsAs(ctx, restrictedUploader, testOrg, testProject, []domain.Hash{hidden, fresh}, receipts)
	require.NoError(t, err)
	require.Empty(t, missing, "the same answer as for two fresh chunks")
	require.Equal(t, [][]ChunkRow{{{Hash: fresh, SizeBytes: int64(len(f.fresh))}}}, f.repo.inserts, "no second row for the hidden chunk")
	require.True(t, f.grants.granted(testProject.ID, restrictedUserID, hidden))
	require.True(t, f.grants.granted(testProject.ID, restrictedUserID, fresh))
	require.Equal(t, 1, tx.committed)

	// Now granted, the next presign skips both.
	ledger.EXPECT().AttributedSizes(gomock.Any(), testProject.ID, gomock.Any()).
		Return(map[domain.Hash]int64{hidden: int64(len(f.hidden)), fresh: int64(len(f.fresh))}, nil)
	presign, err := f.uc.PresignUploadURLsAs(ctx, restrictedUploader, testOrg, testProject, refsOf(f.hidden, f.fresh), 0, "")
	require.NoError(t, err)
	require.True(t, presign.URLs[0].AlreadyStored)
	require.True(t, presign.URLs[1].AlreadyStored)
}

// The quota refuses a re-uploaded hidden chunk exactly when it would refuse
// new content of that size, and nothing is recorded or granted.
func TestChunk_ConfirmUploadsAs_HiddenChunkQuotaRefusal(t *testing.T) {
	ctx := context.Background()
	stub := newStubChunkStore()
	f := newGrantFixture(t, stub, stub)
	hidden := chunker.Sum(f.hidden)
	ledger := NewMockStorageLedger(gomock.NewController(t))
	f.uc.WithStorageLedger(ledger)
	receipts := bundleReceipts(t, f.uc, f.hidden)
	quota := domain.NewErrorQuotaExceeded("over quota")
	ledger.EXPECT().Headroom(gomock.Any(), testOrg, testProject, int64(len(f.hidden))).Return(quota)

	_, err := f.uc.ConfirmUploadsAs(ctx, restrictedUploader, testOrg, testProject, []domain.Hash{hidden}, receipts)
	require.ErrorIs(t, err, quota)
	require.False(t, f.grants.granted(testProject.ID, restrictedUserID, hidden))
	require.Zero(t, f.grants.writes)
}

// Through the server, a restricted writer's chunk is present only with a
// receipt or a grant: an object another user stored at the key never vouches
// for bytes they did not send (confirm-only access to hidden content), and
// the store is not even read for it.
func TestChunk_ConfirmUploadsAs_RestrictedNeedsProofForRowsNotGranted(t *testing.T) {
	ctx := context.Background()
	stub := newStubChunkStore()
	f := newGrantFixture(t, stub, stub)
	hidden, granted, fresh := chunker.Sum(f.hidden), chunker.Sum(f.granted), chunker.Sum(f.fresh)
	// Another user's upload of fresh landed and was not confirmed yet.
	stub.data[ck(fresh)] = f.fresh

	missing, err := f.uc.ConfirmUploadsAs(ctx, restrictedUploader, testOrg, testProject, []domain.Hash{hidden, granted, fresh}, nil)
	require.NoError(t, err)
	require.Equal(t, []domain.Hash{hidden, fresh}, missing)
	require.Equal(t, 1, stub.gets, "only the granted chunk is read back")
	require.Empty(t, f.repo.inserts)
	require.Zero(t, f.grants.writes)
	require.False(t, f.grants.granted(testProject.ID, restrictedUserID, hidden))
}

// On own storage a restricted writer uploads straight to the bucket, with no
// receipt: a chunk is present when its object reads back, but only a row the
// confirm creates is granted; an existing row proves nothing about the bytes
// they hold.
func TestChunk_ConfirmUploadsAs_OwnStorageGrantsOnlyNewRows(t *testing.T) {
	ctx := context.Background()
	stub := newStubChunkStore()
	direct := &stubDirectChunkStore{stubChunkStore: stub}
	f := newGrantFixture(t, direct, stub)
	f.uc.WithChunkStores(externalStores{store: direct})
	hidden, fresh := chunker.Sum(f.hidden), chunker.Sum(f.fresh)
	stub.data[ck(fresh)] = f.fresh

	missing, err := f.uc.ConfirmUploadsAs(ctx, restrictedUploader, testOrg, testProject, []domain.Hash{hidden, fresh}, nil)
	require.NoError(t, err)
	require.Empty(t, missing)
	require.False(t, f.grants.granted(testProject.ID, restrictedUserID, hidden))
	require.True(t, f.grants.granted(testProject.ID, restrictedUserID, fresh))
	require.Equal(t, [][]ChunkRow{{{Hash: fresh, SizeBytes: int64(len(f.fresh))}}}, f.repo.inserts)
}

// A whole-project writer's confirm is the one it always was: no grant read or
// written, rows trusted from the store.
func TestChunk_ConfirmUploads_WholeProjectNeverTouchesGrants(t *testing.T) {
	ctx := context.Background()
	stub := newStubChunkStore()
	f := newGrantFixture(t, stub, stub)
	fresh := chunker.Sum(f.fresh)
	stub.data[ck(fresh)] = f.fresh

	missing, err := f.uc.ConfirmUploads(ctx, testOrg, testProject, []domain.Hash{chunker.Sum(f.hidden), fresh}, nil)
	require.NoError(t, err)
	require.Empty(t, missing)
	require.Zero(t, f.grants.lookups)
	require.Zero(t, f.grants.writes)
	require.True(t, f.repo.has(testProject.ID, fresh))
}

func TestChunk_ConfirmUploadsAs_GrantFailures(t *testing.T) {
	ctx := context.Background()
	stub := newStubChunkStore()
	f := newGrantFixture(t, stub, stub)
	receipts := bundleReceipts(t, f.uc, f.fresh)
	hashes := []domain.Hash{chunker.Sum(f.fresh)}

	f.grants.writeErr = errors.New("grant write failed")
	tx := &chunkTxRecorder{}
	f.uc.WithTransactor(tx)
	_, err := f.uc.ConfirmUploadsAs(ctx, restrictedUploader, testOrg, testProject, hashes, receipts)
	require.ErrorContains(t, err, "grant write failed")
	require.Equal(t, 1, tx.rolledBack, "rows and grants commit together")

	f.grants.lookErr = errors.New("grants down")
	f.repo.record(testProject.ID, hashes[0], int64(len(f.fresh)))
	_, err = f.uc.ConfirmUploadsAs(ctx, restrictedUploader, testOrg, testProject, hashes, receipts)
	require.ErrorContains(t, err, "grants down")
}

// visibleUploader is the restricted uploader naming commit 7, whose visible
// set is visible.
func visibleUploader(visible *fakeVisibleChunks) ChunkUploader {
	u := restrictedUploader
	u.visible, u.commitIDs = visible, []string{snow.ID(7).Base36()}
	return u
}

// A restricted writer editing a file they can see gets already_stored for
// the chunks visible to them in the commit their push builds on (the
// download rule), not only for granted ones; chunks only in hidden paths
// still need an upload, and without commits only grants count.
func TestChunk_PresignUploadURLsAs_VisibleRowsAreStored(t *testing.T) {
	ctx := context.Background()
	stub := newStubChunkStore()
	f := newGrantFixture(t, stub, stub)
	public := []byte("chunk of a file the writer can read")
	publicHash := chunker.Sum(public)
	stub.data[ck(publicHash)] = public
	f.repo.record(testProject.ID, publicHash, int64(len(public)))
	visible := &fakeVisibleChunks{hashes: []domain.Hash{publicHash}}
	refs := refsOf(public, f.hidden, f.granted, f.fresh)

	presign, err := f.uc.PresignUploadURLsAs(ctx, visibleUploader(visible), testOrg, testProject, refs, 0, "")
	require.NoError(t, err)
	require.True(t, presign.URLs[0].AlreadyStored, "visible: already stored")
	require.Equal(t, ChunkURL{Hash: refs[1].Hash}, presign.URLs[1], "hidden: needs upload")
	require.True(t, presign.URLs[2].AlreadyStored, "granted: already stored")
	require.False(t, presign.URLs[3].AlreadyStored)
	require.Equal(t, 1, visible.calls)
	require.Equal(t, []string{snow.ID(7).Base36()}, visible.commits)

	// Only granted rows: the visible set is not asked for.
	visible.calls = 0
	_, err = f.uc.PresignUploadURLsAs(ctx, visibleUploader(visible), testOrg, testProject, refsOf(f.granted, f.fresh), 0, "")
	require.NoError(t, err)
	require.Zero(t, visible.calls)

	// Presign grants the visible chunk it answered as stored: the client skips
	// confirm for it, and the push check only sees the head and second parent.
	require.True(t, f.grants.granted(testProject.ID, restrictedUserID, publicHash))
	require.False(t, f.grants.granted(testProject.ID, restrictedUserID, chunker.Sum(f.hidden)), "hidden: no grant")

	// No commits: grants only.
	other := []byte("another chunk the writer can read")
	otherHash := chunker.Sum(other)
	stub.data[ck(otherHash)] = other
	f.repo.record(testProject.ID, otherHash, int64(len(other)))
	presign, err = f.uc.PresignUploadURLsAs(ctx, restrictedUploader, testOrg, testProject, refsOf(other), 0, "")
	require.NoError(t, err)
	require.False(t, presign.URLs[0].AlreadyStored)

	visible.err = errors.New("walk timed out")
	_, err = f.uc.PresignUploadURLsAs(ctx, visibleUploader(visible), testOrg, testProject, refsOf(other), 0, "")
	require.ErrorContains(t, err, "walk timed out")
}

// A visible row is not hidden: the quota projection does not count it, and
// confirm trusts it like a granted one (read back without a receipt, no
// quota check as new bytes) and grants it, so a push reintroducing content of
// a named commit (revert, restore) passes the push check, which only sees the
// head and second parent.
func TestChunk_VisibleRowsAreNotHiddenForQuota(t *testing.T) {
	ctx := context.Background()
	stub := newStubChunkStore()
	f := newGrantFixture(t, stub, stub)
	hidden := chunker.Sum(f.hidden)
	visible := &fakeVisibleChunks{hashes: []domain.Hash{hidden}}
	ledger := NewMockStorageLedger(gomock.NewController(t))
	f.uc.WithStorageLedger(ledger)
	ledger.EXPECT().AttributedSizes(gomock.Any(), testProject.ID, gomock.Any()).
		Return(map[domain.Hash]int64{hidden: int64(len(f.hidden))}, nil)

	presign, err := f.uc.PresignUploadURLsAs(ctx, visibleUploader(visible), testOrg, testProject, refsOf(f.hidden), 0, "")
	require.NoError(t, err, "no Headroom call: nothing new")
	require.True(t, presign.URLs[0].AlreadyStored)

	missing, err := f.uc.ConfirmUploadsAs(ctx, visibleUploader(visible), testOrg, testProject, []domain.Hash{hidden}, nil)
	require.NoError(t, err, "no Headroom call: the row is known")
	require.Empty(t, missing)
	require.Equal(t, 1, stub.gets, "a known row is read back without a receipt")
	require.True(t, f.grants.granted(testProject.ID, restrictedUserID, hidden), "readable in the named commits: granted for the push check")
}
