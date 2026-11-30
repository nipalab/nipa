package e2e

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/chunker"
	"github.com/nipalab/nipa/internal/client/domain"
	clientgrpc "github.com/nipalab/nipa/internal/client/grpc"
	serverDomain "github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/hasher"
	"github.com/nipalab/nipa/internal/repository/sqlite"
	"github.com/nipalab/nipa/internal/snow"
	"github.com/nipalab/nipa/internal/treehash"
	serverusecase "github.com/nipalab/nipa/internal/usecase"
)

// countingPushRepo counts the grant reads and writes of the chunk RPCs.
type countingPushRepo struct {
	*sqlite.PushRepository
	lookups, writes atomic.Int64
}

func (r *countingPushRepo) GrantedChunks(ctx context.Context, projectID, userID snow.ID, hashes []serverDomain.Hash) (map[serverDomain.Hash]struct{}, error) {
	r.lookups.Add(1)
	return r.PushRepository.GrantedChunks(ctx, projectID, userID, hashes)
}

func (r *countingPushRepo) GrantChunks(ctx context.Context, projectID, userID snow.ID, hashes []serverDomain.Hash) error {
	r.writes.Add(1)
	return r.PushRepository.GrantChunks(ctx, projectID, userID, hashes)
}

// countingPBAC counts rule set loads (one per cache miss of the permission
// usecase).
type countingPBAC struct {
	*sqlite.PBAC
	loads atomic.Int64
}

func (p *countingPBAC) ListEffectiveRules(ctx context.Context, projectID, userID snow.ID) ([]*serverDomain.PBACRule, error) {
	p.loads.Add(1)
	return p.PBAC.ListEffectiveRules(ctx, projectID, userID)
}

// oracleHarness is a project with a public and a secret folder, a writer who
// may read and write the public folder only, and a writer who may read and
// write everything; neither is an administrator.
type oracleHarness struct {
	t           *testing.T
	ctx         context.Context
	db          *sql.DB
	pushes      *countingPushRepo
	rules       *countingPBAC
	admin       *clientgrpc.Client
	restricted  *clientgrpc.Client
	wholeWriter *clientgrpc.Client
	commit      string
	head        string
	pub, secret []byte
}

func newOracleHarness(t *testing.T) *oracleHarness {
	t.Helper()
	ctx := context.Background()
	dbConn := openTestDB(t)
	h := &oracleHarness{t: t, ctx: ctx, db: dbConn, pub: []byte("public content\n"), secret: []byte("top secret content\n")}
	host, _ := startTestServerWithRepos(t, dbConn, func(repos *serverusecase.Repositories) {
		h.pushes = &countingPushRepo{PushRepository: sqlite.NewPushRepository(dbConn)}
		h.rules = &countingPBAC{PBAC: sqlite.NewPBACRepository(dbConn)}
		repos.Push = h.pushes
		repos.PBAC = h.rules
	})
	h.admin, _ = loginE2EClient(t, ctx, host, e2eSuperAdminEmail, e2eSuperAdminPass)
	h.commit = deltaPush(t, ctx, h.admin, deltaModel{}, deltaModel{
		"pub/readme.md":  {content: string(h.pub), mode: 0o644},
		"secret/key.bin": {content: string(h.secret), mode: 0o644},
	}, "")
	h.head = h.commit
	h.restricted = h.newWriter(host, 61, "pub")
	h.wholeWriter = h.newWriter(host, 62, "")
	return h
}

// newWriter creates a plain user holding read and write on prefix and logs it
// in.
func (h *oracleHarness) newWriter(host string, id int64, prefix string) *clientgrpc.Client {
	h.t.Helper()
	passwordHasher := hasher.NewHasher(1)
	h.t.Cleanup(passwordHasher.Close)
	passwordHash, err := passwordHasher.Hash("writer-pass")
	require.NoError(h.t, err)
	email := snow.ID(id).Base36() + "@example.com"
	_, err = h.db.ExecContext(h.ctx, `INSERT INTO users (id, name, email, password, is_admin) VALUES (?, ?, ?, ?, 0)`, id, "Writer", email, passwordHash)
	require.NoError(h.t, err)
	userID, projectID := snow.ID(id), snow.ID(1)
	_, err = sqlite.NewPBACRepository(h.db).CreateRule(h.ctx, serverDomain.PBACRule{
		UserID: &userID, OrgID: 1, ProjectID: &projectID, PathPrefix: prefix,
		Permission: serverDomain.PermissionRead | serverDomain.PermissionWrite,
	})
	require.NoError(h.t, err)
	client, _ := loginE2EClient(h.t, h.ctx, host, email, "writer-pass")
	return client
}

func encodeChunks(t *testing.T, path string, content []byte) ([]*serverDomain.ChunkData, *serverDomain.PushFile) {
	t.Helper()
	encoding, encoded, err := chunker.EncodeBytes(content, path, false, "")
	require.NoError(t, err)
	var chunks []*serverDomain.ChunkData
	var hashes []serverDomain.Hash
	for _, e := range encoded {
		chunks = append(chunks, &serverDomain.ChunkData{Hash: e.Hash, Data: e.Data, RawSize: e.RawSize})
		hashes = append(hashes, e.Hash)
	}
	return chunks, &serverDomain.PushFile{
		Path: path, Mode: 0o644, SizeBytes: int64(len(content)), Encoding: encoding,
		FileHash: treehash.FileHash(hashes), ChunkHashes: hashes,
	}
}

// upload sends chunks as c, scoped to commits (the commits the push builds
// on, as the client names them).
func (h *oracleHarness) upload(c *clientgrpc.Client, chunks []*serverDomain.ChunkData, commits ...string) (uploaded, skipped int) {
	h.t.Helper()
	uploaded, skipped, err := h.tryUpload(c, chunks, commits...)
	require.NoError(h.t, err)
	return uploaded, skipped
}

func (h *oracleHarness) tryUpload(c *clientgrpc.Client, chunks []*serverDomain.ChunkData, commits ...string) (int, int, error) {
	return c.UploadChunks(h.ctx, domain.ChunkScope{Org: e2eOrgSlug, Project: e2eProjectSlug, CommitIDs: commits}, chunks)
}

// push commits files onto the head of main and moves the harness's head.
func (h *oracleHarness) push(c *clientgrpc.Client, files ...*serverDomain.PushFile) (*serverDomain.PushResult, error) {
	res, err := c.Push(h.ctx, e2eOrgSlug, e2eProjectSlug, "main", "", "oracle", files, nil, "", h.head)
	if err == nil {
		h.head = res.CommitID.Base36()
	}
	return res, err
}

// TestEndToEnd_RestrictedWriterChunkOracle checks, through the real server,
// that a writer who may read only the public folder cannot learn whether
// content exists in the secret folder (upload presign), nor obtain it by
// naming its hashes in a push, while a whole-project writer keeps its dedup.
func TestEndToEnd_RestrictedWriterChunkOracle(t *testing.T) {
	t.Parallel()
	h := newOracleHarness(t)
	secretChunks, _ := encodeChunks(t, "secret/key.bin", h.secret)
	freshChunks, freshFile := encodeChunks(t, "pub/fresh.txt", []byte("content nobody has\n"))

	// Naming the secret file's chunks in a file of their own is refused like
	// naming chunks the project never held, before anything was uploaded.
	_, copyOfSecret := encodeChunks(t, "pub/copy.bin", h.secret)
	_, err := h.push(h.restricted, copyOfSecret)
	require.Error(t, err)
	require.Contains(t, err.Error(), "missing chunk data for "+copyOfSecret.ChunkHashes[0].String())
	_, err = h.push(h.restricted, freshFile)
	require.Error(t, err)
	require.Contains(t, err.Error(), "missing chunk data for "+freshFile.ChunkHashes[0].String())
	require.Equal(t, h.commit, h.head, "no commit landed")
	require.Error(t, h.download(h.restricted, copyOfSecret.ChunkHashes), "the secret chunks stay out of reach")

	// The secret chunks look exactly like fresh ones: both need an upload,
	// also when the writer names the commit holding the secret file (its
	// chunks are not visible to them there).
	uploaded, skipped := h.upload(h.restricted, secretChunks, h.head)
	require.Equal(t, len(secretChunks), uploaded)
	require.Zero(t, skipped)
	uploaded, skipped = h.upload(h.restricted, freshChunks, h.head)
	require.Equal(t, len(freshChunks), uploaded)
	require.Zero(t, skipped)

	// Having sent the bytes, the writer holds them: later uploads skip them
	// and a push may name them.
	uploaded, skipped = h.upload(h.restricted, secretChunks)
	require.Zero(t, uploaded)
	require.Equal(t, len(secretChunks), skipped)
	_, err = h.push(h.restricted, copyOfSecret, freshFile)
	require.NoError(t, err)
	require.NoError(t, h.download(h.restricted, copyOfSecret.ChunkHashes), "their own copy is theirs to read")

	// A chunk visible to the writer in the head may be named without an
	// upload (the download rule).
	_, copyOfPublic := encodeChunks(t, "pub/copy.md", h.pub)
	_, err = h.push(h.restricted, copyOfPublic)
	require.NoError(t, err)

	// A whole-project writer's dedup is unchanged.
	uploaded, skipped = h.upload(h.wholeWriter, secretChunks)
	require.Zero(t, uploaded)
	require.Equal(t, len(secretChunks), skipped)
}

// download fetches hashes as c from the harness's head commit.
func (h *oracleHarness) download(c *clientgrpc.Client, hashes []serverDomain.Hash) error {
	scope := domain.ChunkScope{Org: e2eOrgSlug, Project: e2eProjectSlug, CommitIDs: []string{h.head}}
	return c.DownloadChunks(h.ctx, scope, hashes, func(serverDomain.Hash, []byte) error { return nil })
}

// TestEndToEnd_ChunkGrantCost pins what the oracle fix costs: a
// whole-project writer's upload and push read and write no grant and load
// the rule set once (the new scope checks hit the permission cache), so they
// run the statements they ran before; a restricted writer's single-page flow
// costs one grant write at confirm and one grant lookup at push.
func TestEndToEnd_ChunkGrantCost(t *testing.T) {
	t.Parallel()
	h := newOracleHarness(t)

	reset := func() {
		h.pushes.lookups.Store(0)
		h.pushes.writes.Store(0)
		h.rules.loads.Store(0)
	}
	flow := func(c *clientgrpc.Client, path string) {
		chunks, file := encodeChunks(t, path, []byte("cost of "+path+"\n"))
		h.upload(c, chunks, h.head)
		_, err := h.push(c, file)
		require.NoError(t, err)
	}

	reset()
	flow(h.wholeWriter, "pub/whole.txt")
	require.Zero(t, h.pushes.lookups.Load(), "whole-project callers never read grants")
	require.Zero(t, h.pushes.writes.Load(), "whole-project callers never write grants")
	require.Equal(t, int64(1), h.rules.loads.Load(), "the read scope comes from the cached rule set")

	reset()
	flow(h.admin, "pub/admin.txt")
	require.Zero(t, h.pushes.lookups.Load())
	require.Zero(t, h.pushes.writes.Load())
	require.Zero(t, h.rules.loads.Load(), "administrators load no rules")

	reset()
	flow(h.restricted, "pub/restricted.txt")
	require.Equal(t, int64(1), h.pushes.lookups.Load(), "fresh content: no lookup at presign or confirm, one at push")
	require.Equal(t, int64(1), h.pushes.writes.Load(), "one grant write at confirm")
	require.Equal(t, int64(1), h.rules.loads.Load())
}

// TestEndToEnd_RestrictedWriterEditsVisibleFile is the everyday case the
// visibility rule exists for: a writer limited to a folder edits a few bytes
// of a large file someone else uploaded there. Naming the commit the push
// builds on, they upload only the chunks the edit changed; without it (grants
// only) they would upload the whole file again. A commit that is not one of
// the project's widens nothing: the upload is refused.
func TestEndToEnd_RestrictedWriterEditsVisibleFile(t *testing.T) {
	t.Parallel()
	h := newOracleHarness(t)
	original := make([]byte, 8<<20)
	_, err := rand.Read(original)
	require.NoError(t, err)
	originalChunks, originalFile := encodeBinary(t, "pub/texture.bin", original)
	h.upload(h.admin, originalChunks)
	_, err = h.push(h.admin, originalFile)
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(originalChunks), 4, "the texture spans several chunks")

	edited := append([]byte(nil), original...)
	copy(edited[len(edited)-1000:], bytes.Repeat([]byte{0x42}, 1000))
	editedChunks, editedFile := encodeBinary(t, "pub/texture.bin", edited)
	known := map[serverDomain.Hash]bool{}
	for _, c := range originalChunks {
		known[c.Hash] = true
	}
	var newChunks, newBytes, totalBytes int
	for _, c := range editedChunks {
		totalBytes += len(c.Data)
		if !known[c.Hash] {
			newChunks++
			newBytes += len(c.Data)
		}
	}
	require.Positive(t, newChunks)
	require.Less(t, newBytes, totalBytes/2, "the edit changes a small part of the file")

	_, _, err = h.tryUpload(h.restricted, editedChunks, snow.ID(999999).Base36())
	require.Error(t, err, "a commit outside the project is refused")

	uploaded, skipped := h.upload(h.restricted, editedChunks, h.head)
	require.Equal(t, newChunks, uploaded, "only the changed chunks are uploaded (%d of %d bytes)", newBytes, totalBytes)
	require.Equal(t, len(editedChunks)-newChunks, skipped)
	_, err = h.restricted.LockFile(h.ctx, e2eOrgSlug, e2eProjectSlug, "pub/texture.bin", "main", 0)
	require.NoError(t, err)
	_, err = h.push(h.restricted, editedFile)
	require.NoError(t, err)

	// Without the commit only grants count. The chunks the first presign
	// answered as stored (visible in the named commit) and the ones they sent
	// are granted now, so only chunks nobody stored go again.
	again, _ := encodeBinary(t, "pub/texture.bin", append(append([]byte(nil), original...), 'x'))
	granted := map[serverDomain.Hash]bool{}
	for _, c := range originalChunks {
		granted[c.Hash] = true
	}
	for _, c := range editedChunks {
		granted[c.Hash] = true
	}
	wantUploaded := 0
	for _, c := range again {
		if !granted[c.Hash] {
			wantUploaded++
		}
	}
	require.Positive(t, wantUploaded)
	uploaded, skipped = h.upload(h.restricted, again)
	require.Equal(t, wantUploaded, uploaded)
	require.Equal(t, len(again)-wantUploaded, skipped)
}

func encodeBinary(t *testing.T, path string, content []byte) ([]*serverDomain.ChunkData, *serverDomain.PushFile) {
	t.Helper()
	encoding, encoded, err := chunker.EncodeBytes(content, path, true, "")
	require.NoError(t, err)
	var chunks []*serverDomain.ChunkData
	var hashes []serverDomain.Hash
	for _, e := range encoded {
		chunks = append(chunks, &serverDomain.ChunkData{Hash: e.Hash, Data: e.Data, RawSize: e.RawSize})
		hashes = append(hashes, e.Hash)
	}
	return chunks, &serverDomain.PushFile{
		Path: path, Mode: 0o644, SizeBytes: int64(len(content)), IsBinary: true, Encoding: encoding,
		FileHash: treehash.FileHash(hashes), ChunkHashes: hashes,
	}
}
