package e2e

import (
	"context"
	"crypto/rand"
	"database/sql"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	eedb "github.com/nipalab/nipa/ee/db"
	"github.com/nipalab/nipa/ee/repository/postgres"
	"github.com/nipalab/nipa/internal/chunker"
	clientdomain "github.com/nipalab/nipa/internal/client/domain"
	clientgrpc "github.com/nipalab/nipa/internal/client/grpc"
	clientusecase "github.com/nipalab/nipa/internal/client/usecase"
	"github.com/nipalab/nipa/internal/config"
	serverDomain "github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/hasher"
	"github.com/nipalab/nipa/internal/snow"
	"github.com/nipalab/nipa/internal/storage"
	"github.com/nipalab/nipa/internal/treehash"
)

// putRecorder records the PUT URLs of one client.
type putRecorder struct {
	base http.RoundTripper
	mu   sync.Mutex
	puts []string
}

func (r *putRecorder) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method == http.MethodPut {
		r.mu.Lock()
		r.puts = append(r.puts, req.URL.String())
		r.mu.Unlock()
	}
	return r.base.RoundTrip(req)
}

func (r *putRecorder) take() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.puts
	r.puts = nil
	return out
}

// newOracleWriter creates a plain user holding read and write on prefix of
// the default project and logs it in, recording its PUTs.
func newOracleWriter(t *testing.T, ctx context.Context, dbConn *sql.DB, host string, project snow.ID, prefix string) (*clientgrpc.Client, *putRecorder) {
	t.Helper()
	passwordHasher := hasher.NewHasher(1)
	t.Cleanup(passwordHasher.Close)
	passwordHash, err := passwordHasher.Hash("writer-pass")
	require.NoError(t, err)
	userID := snow.ID(time.Now().UnixNano())
	email := "writer-" + userID.Base36() + "@example.com"
	_, err = dbConn.ExecContext(ctx,
		`INSERT INTO users (id, name, email, password, is_admin) VALUES ($1, $2, $3, $4, false)`,
		userID.Int64(), "Writer", email, passwordHash)
	require.NoError(t, err)
	var orgID int64
	require.NoError(t, dbConn.QueryRowContext(ctx, `SELECT org_id FROM projects WHERE id = $1`, project.Int64()).Scan(&orgID))
	_, err = postgres.NewPBACRepository(dbConn).CreateRule(ctx, serverDomain.PBACRule{
		UserID: &userID, OrgID: snow.ID(orgID), ProjectID: &project, PathPrefix: prefix,
		Permission: serverDomain.PermissionRead | serverDomain.PermissionWrite,
	})
	require.NoError(t, err)

	recorder := &putRecorder{base: http.DefaultTransport}
	tokens := newMemoryStore()
	transport := clientgrpc.NewTransport()
	session := clientusecase.NewSession(tokens, transport, failPrompt{})
	client := clientgrpc.NewClient(transport, session, clientgrpc.WithHTTPClient(&http.Client{Transport: recorder}))
	require.NoError(t, client.Connect(ctx, host))
	login, err := client.LoginWithUsernamePassword(ctx, host, email, "writer-pass")
	require.NoError(t, err)
	require.NoError(t, tokens.SaveToken(login))
	return client, recorder
}

func oracleFile(t *testing.T, path string, content []byte) ([]*serverDomain.ChunkData, *serverDomain.PushFile) {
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

func mainHead(t *testing.T, dbConn *sql.DB, project snow.ID) string {
	t.Helper()
	var head sql.NullInt64
	require.NoError(t, dbConn.QueryRowContext(context.Background(),
		`SELECT commit_id FROM branches WHERE project_id = $1 AND name = 'main'`, project.Int64()).Scan(&head))
	if !head.Valid {
		return ""
	}
	return snow.ID(head.Int64).Base36()
}

// chunkRow returns the project's chunk rows of hash and the pack of the first.
func chunkRowOf(t *testing.T, dbConn *sql.DB, project snow.ID, hash serverDomain.Hash) (int, sql.NullInt64) {
	t.Helper()
	var count int
	var pack sql.NullInt64
	require.NoError(t, dbConn.QueryRowContext(context.Background(),
		`SELECT count(*), min(pack_id) FROM chunks WHERE project_id = $1 AND hash = $2`, project.Int64(), hash[:]).Scan(&count, &pack))
	return count, pack
}

// TestEnterpriseRestrictedWriterChunkOracle runs the oracle fix on postgres
// and MinIO in both upload layouts: direct presigned PUTs (where a
// restricted writer is moved to bundles, so a create-only PUT can neither
// answer 412 for a hidden object nor stand in for bytes they never sent) and
// proxied packs. A secret chunk re-uploaded by a writer who cannot read it
// looks fresh to them, keeps its single row (and, loose, its single object),
// and cannot be named in their push before they sent it.
func TestEnterpriseRestrictedWriterChunkOracle(t *testing.T) {
	for _, tc := range []struct {
		name  string
		opts  serverOptions
		packs bool
	}{
		{name: "direct uploads", opts: serverOptions{}},
		{name: "proxied packs", opts: serverOptions{uploadMode: config.ChunkUploadModeProxy, packs: true}, packs: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			dbConn, err := eedb.Open(testPGDSN, eedb.PoolConfig{})
			require.NoError(t, err)
			t.Cleanup(func() { _ = dbConn.Close() })
			require.NoError(t, eedb.MigrateUp(dbConn))
			host, uc := startEnterpriseServerWith(t, dbConn, newS3ChunkStore(t), mustSnowNode(t, 0), tc.opts)
			admin, _ := newOracleAdmin(t, ctx, host)
			project := defaultProjectID(t, dbConn)
			minio, _ := minioAdmin(t)

			suffix := snow.ID(time.Now().UnixNano()).Base36()
			pubDir, secretDir := "pub-"+suffix, "secret-"+suffix
			secret := make([]byte, 64<<10)
			_, err = rand.Read(secret)
			require.NoError(t, err)
			secretChunks, secretFile := oracleFile(t, secretDir+"/key.bin", secret)
			scope := clientdomain.ChunkScope{Org: e2eOrgSlug, Project: e2eProjectSlug}
			_, _, err = admin.UploadChunks(ctx, scope, secretChunks)
			require.NoError(t, err)
			_, err = admin.Push(ctx, e2eOrgSlug, e2eProjectSlug, "main", "", "secret", []*serverDomain.PushFile{secretFile}, nil, "", mainHead(t, dbConn, project))
			require.NoError(t, err)
			hash := secretChunks[0].Hash
			_, packBefore := chunkRowOf(t, dbConn, project, hash)

			writer, puts := newOracleWriter(t, ctx, dbConn, host, project, pubDir)
			uc.Permission.InvalidateAll()

			// Naming the secret chunks without sending them is refused.
			_, copyOfSecret := oracleFile(t, pubDir+"/copy.bin", secret)
			_, err = writer.Push(ctx, e2eOrgSlug, e2eProjectSlug, "main", "", "copy", []*serverDomain.PushFile{copyOfSecret}, nil, "", mainHead(t, dbConn, project))
			require.Error(t, err)
			require.Contains(t, err.Error(), "missing chunk data for "+hash.String())

			// The secret chunks need an upload, through the server.
			uploaded, skipped, err := writer.UploadChunks(ctx, scope, secretChunks)
			require.NoError(t, err)
			require.Equal(t, len(secretChunks), uploaded)
			require.Zero(t, skipped)
			for _, put := range puts.take() {
				require.True(t, strings.Contains(put, "/api/chunk-bundles/"), "a restricted writer never PUTs to the bucket: %s", put)
			}

			count, packAfter := chunkRowOf(t, dbConn, project, hash)
			require.Equal(t, 1, count, "no second row")
			require.Equal(t, packBefore, packAfter, "the row keeps its location")
			if !tc.packs {
				require.Len(t, objectKeys(t, minio, e2eBucket, storage.ChunkKey(project, hash)), 1, "one object at the key")
			}

			// Having sent the bytes, the writer holds them.
			uploaded, skipped, err = writer.UploadChunks(ctx, scope, secretChunks)
			require.NoError(t, err)
			require.Zero(t, uploaded)
			require.Equal(t, len(secretChunks), skipped)
			_, err = writer.Push(ctx, e2eOrgSlug, e2eProjectSlug, "main", "", "copy", []*serverDomain.PushFile{copyOfSecret}, nil, "", mainHead(t, dbConn, project))
			require.NoError(t, err)

			// The administrator's dedup is unchanged.
			uploaded, skipped, err = admin.UploadChunks(ctx, scope, secretChunks)
			require.NoError(t, err)
			require.Zero(t, uploaded)
			require.Equal(t, len(secretChunks), skipped)
		})
	}
}

// newOracleAdmin logs the super administrator in.
func newOracleAdmin(t *testing.T, ctx context.Context, host string) (*clientgrpc.Client, *memoryStore) {
	t.Helper()
	tokens := newMemoryStore()
	transport := clientgrpc.NewTransport()
	session := clientusecase.NewSession(tokens, transport, failPrompt{})
	client := clientgrpc.NewClient(transport, session)
	require.NoError(t, client.Connect(ctx, host))
	login, err := client.LoginWithUsernamePassword(ctx, host, e2eSuperAdmin, e2eSuperPass)
	require.NoError(t, err)
	require.NoError(t, tokens.SaveToken(login))
	return client, tokens
}
