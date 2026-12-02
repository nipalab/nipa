package e2e

import (
	"context"
	"database/sql"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	_ "modernc.org/sqlite"

	"github.com/nipalab/nipa/db/dbtest"
	"github.com/nipalab/nipa/internal/chunker"
	"github.com/nipalab/nipa/internal/client/domain"
	clientgrpc "github.com/nipalab/nipa/internal/client/grpc"
	"github.com/nipalab/nipa/internal/client/localrepo"
	clientusecase "github.com/nipalab/nipa/internal/client/usecase"
	"github.com/nipalab/nipa/internal/config"
	serverDomain "github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/grpc/pb"
	servergrpc "github.com/nipalab/nipa/internal/grpc/server"
	"github.com/nipalab/nipa/internal/hasher"
	"github.com/nipalab/nipa/internal/http/api"
	"github.com/nipalab/nipa/internal/repository/sqlite"
	"github.com/nipalab/nipa/internal/repository/treecache"
	"github.com/nipalab/nipa/internal/serverapp"
	"github.com/nipalab/nipa/internal/snow"
	"github.com/nipalab/nipa/internal/storage"
	serverusecase "github.com/nipalab/nipa/internal/usecase"
	"github.com/nipalab/nipa/internal/webhook"
)

const (
	e2eJWTSecret       = "test-secret"
	e2eOrgSlug         = "default"
	e2eProjectSlug     = "default"
	e2eSuperAdminEmail = "nipa"
	e2eSuperAdminPass  = "nipa"
)

type memoryStore struct {
	mu   sync.Mutex
	data map[string]*domain.LoginResult
}

func newMemoryStore() *memoryStore {
	return &memoryStore{data: map[string]*domain.LoginResult{}}
}

func (s *memoryStore) SaveToken(data *domain.LoginResult) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data[data.Host] = data
	return nil
}

func (s *memoryStore) LoadToken(host string) (*domain.LoginResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if data, ok := s.data[host]; ok {
		return data, nil
	}
	return nil, errors.New("no token stored for host " + host)
}

type failPrompt struct{}

func (failPrompt) PromptUsernameAndPassword() (string, string, error) {
	return "", "", errors.New("unexpected interactive prompt in e2e test")
}

type scriptedPrompt struct {
	username string
	password string
	calls    int
}

func (p *scriptedPrompt) PromptUsernameAndPassword() (string, string, error) {
	p.calls++
	return p.username, p.password, nil
}

func expiredAccessToken(t *testing.T) string {
	t.Helper()
	claims := serverDomain.Claims{
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   snow.ID(42).Base36(),
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(-time.Hour)),
		},
		UserID: snow.ID(42),
	}
	signed, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(e2eJWTSecret))
	require.NoError(t, err)
	return signed
}

func startTestServer(t *testing.T, dbConn *sql.DB) string {
	t.Helper()
	host, _ := startTestServerWithUsecases(t, dbConn)
	return host
}

// startTestServerWithUsecases starts an in-process server over dbConn. Each
// test owns its server (~30ms) and database (a dbtest copy), so tests call
// t.Parallel(); only tests that use t.Setenv/t.Chdir or measure memory and
// throughput (bench_test.go) stay serial.
func startTestServerWithUsecases(t *testing.T, dbConn *sql.DB, opts ...func(*serverapp.UsecaseDeps)) (string, serverapp.Usecases) {
	t.Helper()
	return startTestServerWithRepos(t, dbConn, nil, opts...)
}

// startTestServerWithRepos is startTestServerWithUsecases with a hook that may
// replace repositories (e.g. wrap one to count its calls) before the usecases
// are wired.
// e2eTreeCacheBytes is the tree cache budget of the suite's servers:
// NIPA_TEST_TREE_CACHE_BYTES, or the server default.
func e2eTreeCacheBytes() int64 {
	if v := strings.TrimSpace(os.Getenv("NIPA_TEST_TREE_CACHE_BYTES")); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			return n
		}
	}
	return config.DefaultTreeCacheBytes
}

func startTestServerWithRepos(t *testing.T, dbConn *sql.DB, wrap func(*serverusecase.Repositories), opts ...func(*serverapp.UsecaseDeps)) (string, serverapp.Usecases) {
	t.Helper()

	passwordHasher := hasher.NewHasher(2)
	t.Cleanup(passwordHasher.Close)

	node, err := snow.NewNode(0)
	require.NoError(t, err)

	chunkStore, err := storage.NewLocalStore(t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = chunkStore.Close() })

	webhookRepo := sqlite.NewWebhookRepository(dbConn)
	maintenanceRepo := sqlite.NewMaintenanceRepository(dbConn)
	maintenanceSvc, maintenancePoller := serverapp.NewMaintenance(&config.Config{}, maintenanceRepo, nil)
	require.NoError(t, maintenancePoller.Poll(context.Background()))
	deps := serverapp.UsecaseDeps{
		Config: &config.Config{
			JWTKey:                      e2eJWTSecret,
			ChunkURLSigningKey:          "e2e-chunk-signing-key",
			ChunkPresignTTLSeconds:      3600,
			ChunkMaxPageSize:            1000,
			IntegrationsEncryptionKey:   e2eIntegrationsKey,
			IssueTrackerEgressAllowlist: "127.0.0.1",
		},
		DB:                dbConn,
		Snow:              node,
		Hasher:            passwordHasher,
		ChunkStore:        chunkStore,
		WebhookDispatcher: webhook.NewDispatcher(webhookRepo, webhook.NewClient(webhook.ClientConfig{}), node, webhook.Config{}),
		Maintenance:       maintenanceSvc,
		IssueDispatch:     serverusecase.IssueDispatchConfig{PollInterval: 50 * time.Millisecond, InitialBackoff: 50 * time.Millisecond, MinInterval: time.Millisecond},
	}
	for _, opt := range opts {
		opt(&deps)
	}
	// Every server of the suite reads through a tree cache, as nipad does
	// (NIPA_TEST_TREE_CACHE_BYTES overrides the budget; 0 runs uncached).
	treeCache := treecache.New(e2eTreeCacheBytes())
	repos := serverusecase.Repositories{
		Org:                sqlite.NewOrgRepository(dbConn),
		OrgInvitation:      sqlite.NewOrgInvitationRepository(dbConn),
		Project:            sqlite.NewProjectRepository(dbConn),
		Auth:               sqlite.NewAuthRepository(dbConn),
		SSHKey:             sqlite.NewSSHKeyRepository(dbConn),
		MFA:                sqlite.NewMFARepository(dbConn),
		User:               sqlite.NewUserRepository(dbConn),
		Branch:             sqlite.NewBranchRepository(dbConn).WithTreeCache(treeCache),
		Push:               sqlite.NewPushRepository(dbConn).WithTreeCache(treeCache),
		PBAC:               sqlite.NewPBACRepository(dbConn),
		Group:              sqlite.NewGroupRepository(dbConn),
		FileLock:           sqlite.NewFileLockRepository(dbConn),
		MergeRequest:       sqlite.NewMergeRequestRepository(dbConn),
		MergeRequestReview: sqlite.NewMergeRequestReviewRepository(dbConn),
		MergeRequestCheck:  sqlite.NewMergeRequestCheckRepository(dbConn),
		Tag:                sqlite.NewTagRepository(dbConn),
		Webhook:            webhookRepo,
		Email:              sqlite.NewEmailRepository(dbConn),
		Audit:              sqlite.NewAuditRepository(dbConn),
		ServiceToken:       sqlite.NewServiceTokenRepository(dbConn),
		Maintenance:        maintenanceRepo,
		IssueTracker:       sqlite.NewIssueTrackerRepository(dbConn),
	}
	if wrap != nil {
		wrap(&repos)
	}
	uc := serverapp.BuildUsecases(repos, deps)
	reg := serverapp.NewRegistry(uc)
	authUc, chunkUc := uc.Auth, uc.Chunk
	for _, d := range reg.Dispatchers() {
		d.Start()
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = d.Stop(ctx)
		})
	}

	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	interceptor := servergrpc.NewInterceptor(authUc)
	maintenanceInterceptor := servergrpc.NewMaintenance(maintenanceSvc, nil)
	grpcServer := grpc.NewServer(
		grpc.ChainUnaryInterceptor(interceptor.JWTUnary(), maintenanceInterceptor.Unary()),
		grpc.ChainStreamInterceptor(interceptor.JWTStream(), maintenanceInterceptor.Stream()),
	)
	pb.RegisterNipaServiceServer(grpcServer, servergrpc.New(reg))

	chunkHandler := api.NewChunkTransferHandler(chunkUc, uc.Common, maintenanceSvc)
	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	protocols.SetUnencryptedHTTP2(true)
	httpServer := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.ProtoMajor == 2 && strings.HasPrefix(r.Header.Get("Content-Type"), "application/grpc") {
				grpcServer.ServeHTTP(w, r)
				return
			}
			chunkHandler.ServeHTTP(w, r)
		}),
		Protocols: protocols,
	}
	go func() { _ = httpServer.Serve(lis) }()
	t.Cleanup(func() {
		_ = httpServer.Close()
		grpcServer.Stop()
	})

	return lis.Addr().String(), uc
}

// openTestDB returns a migrated database of the test's own. Under TestMain
// its statements are traced (suiteTracer), so the suite can prove which
// tables its flows touched.
func openTestDB(t *testing.T) *sql.DB {
	t.Helper()
	if suiteTracer == nil {
		return dbtest.SQLite(t)
	}
	path := filepath.Join(t.TempDir(), "nipa.db")
	require.NoError(t, dbtest.WriteMigrated(path))
	conn := suiteTracer.Open(path)
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func snapshotOf(t *testing.T, target string) *domain.Snapshot {
	t.Helper()
	lr := localrepo.NewLocalRepo()
	require.NoError(t, lr.Init(target))
	defer func() { _ = lr.Close() }()
	snap, err := lr.Snapshot()
	require.NoError(t, err)
	return snap
}

func assertStagedEmpty(t *testing.T, target string) {
	t.Helper()
	lr := localrepo.NewLocalRepo()
	require.NoError(t, lr.Init(target))
	defer func() { _ = lr.Close() }()
	paths, err := lr.ListStaged()
	require.NoError(t, err)
	require.Empty(t, paths)
}

func stagePath(t *testing.T, target, path string) {
	t.Helper()
	lr := localrepo.NewLocalRepo()
	require.NoError(t, lr.Init(target))
	defer func() { _ = lr.Close() }()
	require.NoError(t, lr.StageAdd(path))
}

func writeFile(t *testing.T, target, path, content string) {
	t.Helper()
	fp := filepath.Join(target, filepath.FromSlash(path))
	require.NoError(t, os.MkdirAll(filepath.Dir(fp), 0o755))
	require.NoError(t, os.WriteFile(fp, []byte(content), 0o644))
}

func assertFileContent(t *testing.T, target, path, want string) {
	t.Helper()
	got, err := os.ReadFile(filepath.Join(target, filepath.FromSlash(path)))
	require.NoError(t, err)
	require.Equal(t, want, string(got))
}

func TestEndToEnd_CloneAddPushFetch(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	host := startTestServer(t, openTestDB(t))

	store := newMemoryStore()
	transport := clientgrpc.NewTransport()
	session := clientusecase.NewSession(store, transport, failPrompt{})
	grpcClient := clientgrpc.NewClient(transport, session)
	auth := clientusecase.NewAuth(grpcClient, store, failPrompt{})

	require.NoError(t, grpcClient.Connect(ctx, host))

	loginResult, err := grpcClient.LoginWithUsernamePassword(ctx, host, e2eSuperAdminEmail, e2eSuperAdminPass)
	require.NoError(t, err)
	require.NotEmpty(t, loginResult.AccessToken)
	require.NotEmpty(t, loginResult.RefreshToken)
	require.NoError(t, store.SaveToken(loginResult))

	repo := clientusecase.NewRepo(auth, grpcClient, localrepo.NewLocalRepo())
	url := "http://" + host + "/" + e2eOrgSlug + "/" + e2eProjectSlug

	target := filepath.Join(t.TempDir(), "work")
	require.NoError(t, repo.Clone(ctx, url, host, e2eOrgSlug, e2eProjectSlug, "", nil, target))

	snap0 := snapshotOf(t, target)
	require.Empty(t, snap0.TreeHash, "cloning an empty branch must produce an empty tree")
	require.Empty(t, snap0.Files)

	const contentA = "hello e2e with the real stack\n"
	writeFile(t, target, "a.txt", contentA)
	stagePath(t, target, "a.txt")

	pusher := clientusecase.NewPush(auth, grpcClient, localrepo.NewLocalRepo())
	require.NoError(t, pusher.Run(ctx, target, "add a.txt"))

	assertStagedEmpty(t, target)
	snap1 := snapshotOf(t, target)
	require.Len(t, snap1.Files, 1)
	require.Equal(t, "a.txt", snap1.Files[0].Path)
	require.False(t, snap1.Files[0].IsBinary)
	require.Equal(t, chunker.EncodingZstd, snap1.Files[0].Encoding)
	require.EqualValues(t, len(contentA), snap1.Files[0].SizeBytes)
	require.NotEmpty(t, snap1.TreeHash, "after push the local tree hash must track the server head")

	encoding, chunked, err := chunker.EncodeBytes([]byte(contentA), "a.txt", false, "")
	require.NoError(t, err)
	hashes := make([]serverDomain.Hash, 0, len(chunked))
	for _, c := range chunked {
		hashes = append(hashes, c.Hash)
	}
	branchInfo, err := grpcClient.GetBranchByName(ctx, e2eOrgSlug, e2eProjectSlug, "main")
	require.NoError(t, err)
	require.NotNil(t, branchInfo.CommitID)
	scope := domain.ChunkScope{
		Org:       e2eOrgSlug,
		Project:   e2eProjectSlug,
		CommitIDs: []string{branchInfo.CommitID.Base36()},
	}
	downloaded := make(map[serverDomain.Hash][]byte, len(hashes))
	err = grpcClient.DownloadChunks(ctx, scope, hashes, func(h serverDomain.Hash, data []byte) error {
		downloaded[h] = data
		return nil
	})
	require.NoError(t, err)
	require.Len(t, downloaded, len(hashes))
	var blob []byte
	for h, data := range downloaded {
		require.Equal(t, h, chunker.Sum(data), "downloaded chunk must match its hash")
		decoded, err := chunker.Decode(encoding, data)
		require.NoError(t, err)
		blob = append(blob, decoded...)
	}
	require.Equal(t, contentA, string(blob))

	checkout := filepath.Join(t.TempDir(), "checkout")
	require.NoError(t, repo.Clone(ctx, url, host, e2eOrgSlug, e2eProjectSlug, "", nil, checkout))
	snapCheckout := snapshotOf(t, checkout)
	require.Len(t, snapCheckout.Files, 1)
	require.Equal(t, "a.txt", snapCheckout.Files[0].Path)
	require.EqualValues(t, len(contentA), snapCheckout.Files[0].SizeBytes)
	assertFileContent(t, checkout, "a.txt", contentA)

	const contentB = "second file content\n"
	writeFile(t, target, "a.txt", contentA+"extra line\n")
	writeFile(t, target, "b.txt", contentB)
	stagePath(t, target, "a.txt")
	stagePath(t, target, "b.txt")
	require.NoError(t, pusher.Run(ctx, target, "update a, add b"))

	materialized := filepath.Join(t.TempDir(), "materialized")
	require.NoError(t, repo.Clone(ctx, url, host, e2eOrgSlug, e2eProjectSlug, "", nil, materialized))
	updater := clientusecase.NewUpdate(auth, grpcClient, localrepo.NewLocalRepo())
	require.NoError(t, updater.Run(ctx, materialized), "update must materialize the working copy from the server tree")
	assertFileContent(t, materialized, "a.txt", contentA+"extra line\n")
	assertFileContent(t, materialized, "b.txt", contentB)
	require.Len(t, snapshotOf(t, materialized).Files, 2, "update must refresh the local snapshot")

	require.NoError(t, os.Remove(filepath.Join(target, "a.txt")))
	stagePath(t, target, "a.txt")
	require.NoError(t, pusher.Run(ctx, target, "remove a"))

	require.NoError(t, updater.Run(ctx, materialized), "update must apply server removals")
	require.FileExists(t, filepath.Join(materialized, "b.txt"))
	require.NoFileExists(t, filepath.Join(materialized, "a.txt"), "a file removed on the server must leave the working copy")
	assertFileContent(t, materialized, "b.txt", contentB)

	checkoutAfter := filepath.Join(t.TempDir(), "checkout-after")
	require.NoError(t, repo.Clone(ctx, url, host, e2eOrgSlug, e2eProjectSlug, "", nil, checkoutAfter))
	snapAfter := snapshotOf(t, checkoutAfter)
	require.Len(t, snapAfter.Files, 1)
	require.Equal(t, "b.txt", snapAfter.Files[0].Path)
	require.EqualValues(t, len(contentB), snapAfter.Files[0].SizeBytes)
	assertFileContent(t, checkoutAfter, "b.txt", contentB)
	require.NoFileExists(t, filepath.Join(checkoutAfter, "a.txt"), "a fresh clone must only materialize files that still exist on the server")
}

func TestEndToEnd_RefreshTokenRevoked_FallsBackToPasswordLogin(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	host := startTestServer(t, openTestDB(t))

	store := newMemoryStore()
	transport := clientgrpc.NewTransport()
	prompt := &scriptedPrompt{username: e2eSuperAdminEmail, password: e2eSuperAdminPass}
	session := clientusecase.NewSession(store, transport, prompt)
	grpcClient := clientgrpc.NewClient(transport, session)

	require.NoError(t, grpcClient.Connect(ctx, host))

	loginResult, err := grpcClient.LoginWithUsernamePassword(ctx, host, e2eSuperAdminEmail, e2eSuperAdminPass)
	require.NoError(t, err)
	require.NoError(t, store.SaveToken(loginResult))

	require.NoError(t, store.SaveToken(&domain.LoginResult{
		AccessToken:  expiredAccessToken(t),
		RefreshToken: "revoked-refresh-token",
		Host:         host,
	}))

	branch, err := grpcClient.GetDefaultBranch(ctx, e2eOrgSlug, e2eProjectSlug)
	require.NoError(t, err, "an expired access token with a revoked refresh token must re-prompt for credentials instead of failing")
	require.Equal(t, "main", branch.Name)
	require.Equal(t, 1, prompt.calls, "exactly one credential prompt is expected during re-authentication")

	branch, err = grpcClient.GetDefaultBranch(ctx, e2eOrgSlug, e2eProjectSlug)
	require.NoError(t, err, "the session must keep working after re-authentication")
	require.Equal(t, "main", branch.Name)

	refreshed, err := store.LoadToken(host)
	require.NoError(t, err)
	require.NotEqual(t, "revoked-refresh-token", refreshed.RefreshToken, "the re-authenticated session must persist the fresh refresh token")
}

func TestEndToEnd_CreateBranch(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	host := startTestServer(t, openTestDB(t))

	store := newMemoryStore()
	transport := clientgrpc.NewTransport()
	grpcClient := clientgrpc.NewClient(transport, clientusecase.NewSession(store, transport, failPrompt{}))
	require.NoError(t, grpcClient.Connect(ctx, host))

	loginResult, err := grpcClient.LoginWithUsernamePassword(ctx, host, e2eSuperAdminEmail, e2eSuperAdminPass)
	require.NoError(t, err)
	require.NoError(t, store.SaveToken(loginResult))

	auth := clientusecase.NewAuth(grpcClient, store, failPrompt{})
	repo := clientusecase.NewRepo(auth, grpcClient, localrepo.NewLocalRepo())
	pusher := clientusecase.NewPush(auth, grpcClient, localrepo.NewLocalRepo())
	url := "http://" + host + "/" + e2eOrgSlug + "/" + e2eProjectSlug

	target := filepath.Join(t.TempDir(), "work")
	require.NoError(t, repo.Clone(ctx, url, host, e2eOrgSlug, e2eProjectSlug, "", nil, target))
	writeFile(t, target, "a.txt", "branch base content\n")
	stagePath(t, target, "a.txt")
	require.NoError(t, pusher.Run(ctx, target, "seed main"))

	mainManifest, err := grpcClient.GetTreeNodeManifest(ctx, e2eOrgSlug, e2eProjectSlug, "main", nil)
	require.NoError(t, err)
	require.NotNil(t, mainManifest)

	pinned := localrepo.NewLocalRepo()
	require.NoError(t, pinned.Init(target))
	defer func() { _ = pinned.Close() }()
	localCommit, err := pinned.LoadCommit()
	require.NoError(t, err)
	require.NotEmpty(t, localCommit.CommitID, "the push must pin the created commit locally")
	require.NotEmpty(t, localCommit.CommitHash)

	created, err := grpcClient.CreateBranch(ctx, e2eOrgSlug, e2eProjectSlug, "feature", "main", localCommit.CommitID, localCommit.CommitHash)
	require.NoError(t, err)
	require.Equal(t, "feature", created.Name)
	require.False(t, created.IsDefault)
	require.NotNil(t, created.CommitID)
	pinnedID, err := snow.ParseBase36(localCommit.CommitID)
	require.NoError(t, err)
	require.Equal(t, pinnedID, *created.CommitID, "a branch created with commit+branch must fork at the exact pinned commit")

	featureManifest, err := grpcClient.GetTreeNodeManifest(ctx, e2eOrgSlug, e2eProjectSlug, "feature", nil)
	require.NoError(t, err)
	require.NotNil(t, featureManifest)
	require.Equal(t, mainManifest.Hash, featureManifest.Hash, "a forked branch must expose the same tree as its source")

	branches, err := grpcClient.ListBranches(ctx, e2eOrgSlug, e2eProjectSlug)
	require.NoError(t, err)
	names := make([]string, 0, len(branches))
	for _, b := range branches {
		names = append(names, b.Name)
	}
	require.Contains(t, names, "feature")

	_, err = grpcClient.CreateBranch(ctx, e2eOrgSlug, e2eProjectSlug, "feature", "main", "", "")
	require.Error(t, err)

	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 409, domErr.Code)
	require.Equal(t, `branch "feature" already exists`, domErr.Message)

	require.NoError(t, grpcClient.DeleteBranch(ctx, e2eOrgSlug, e2eProjectSlug, "feature"))
	_, err = grpcClient.GetBranchByName(ctx, e2eOrgSlug, e2eProjectSlug, "feature")
	require.Error(t, err)

	recreated, err := grpcClient.CreateBranch(ctx, e2eOrgSlug, e2eProjectSlug, "feature", "main", "", "")
	require.NoError(t, err, "a deleted branch name must be reusable")
	require.Equal(t, "feature", recreated.Name)
	require.NotEqual(t, created.ID, recreated.ID)

	empty, err := grpcClient.CreateBranch(ctx, e2eOrgSlug, e2eProjectSlug, "empty", "does-not-exist", "", "")
	require.Error(t, err)
	require.Nil(t, empty)

	var notFound *domain.Error
	require.ErrorAs(t, err, &notFound)
	require.Equal(t, 404, notFound.Code)
}

func TestEndToEnd_SwitchBranch(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	host := startTestServer(t, openTestDB(t))

	store := newMemoryStore()
	transport := clientgrpc.NewTransport()
	grpcClient := clientgrpc.NewClient(transport, clientusecase.NewSession(store, transport, failPrompt{}))
	require.NoError(t, grpcClient.Connect(ctx, host))

	loginResult, err := grpcClient.LoginWithUsernamePassword(ctx, host, e2eSuperAdminEmail, e2eSuperAdminPass)
	require.NoError(t, err)
	require.NoError(t, store.SaveToken(loginResult))

	auth := clientusecase.NewAuth(grpcClient, store, failPrompt{})
	repo := clientusecase.NewRepo(auth, grpcClient, localrepo.NewLocalRepo())
	pusher := clientusecase.NewPush(auth, grpcClient, localrepo.NewLocalRepo())
	updater := clientusecase.NewUpdate(auth, grpcClient, localrepo.NewLocalRepo())
	url := "http://" + host + "/" + e2eOrgSlug + "/" + e2eProjectSlug

	target := filepath.Join(t.TempDir(), "work")
	require.NoError(t, repo.Clone(ctx, url, host, e2eOrgSlug, e2eProjectSlug, "", nil, target))
	writeFile(t, target, "a.txt", "base content\n")
	stagePath(t, target, "a.txt")
	require.NoError(t, pusher.Run(ctx, target, "seed main"))

	created, err := grpcClient.CreateBranch(ctx, e2eOrgSlug, e2eProjectSlug, "feature", "main", "", "")
	require.NoError(t, err)
	require.Equal(t, "feature", created.Name)

	featureManifest, err := grpcClient.GetTreeNodeManifest(ctx, e2eOrgSlug, e2eProjectSlug, "feature", nil)
	require.NoError(t, err)
	require.NotNil(t, featureManifest)

	checkout := filepath.Join(t.TempDir(), "checkout")
	require.NoError(t, repo.Clone(ctx, url, host, e2eOrgSlug, e2eProjectSlug, "", nil, checkout))
	assertFileContent(t, checkout, "a.txt", "base content\n")
	require.Equal(t, "main", loadBranchConfig(t, checkout))

	require.NoError(t, updater.Switch(ctx, checkout, "feature"))
	require.Equal(t, "feature", loadBranchConfig(t, checkout), "switch must point the local repository at the new branch")
	assertFileContent(t, checkout, "a.txt", "base content\n")
	snap := snapshotOf(t, checkout)
	require.Equal(t, featureManifest.Hash.String(), snap.TreeHash, "the snapshot must match the switched-to branch's tree")

	pinned := localrepo.NewLocalRepo()
	require.NoError(t, pinned.Init(checkout))
	defer func() { _ = pinned.Close() }()
	featureBranch, err := grpcClient.GetBranchByName(ctx, e2eOrgSlug, e2eProjectSlug, "feature")
	require.NoError(t, err)
	require.NotNil(t, featureBranch.CommitID)
	gotPinned, err := pinned.LoadCommit()
	require.NoError(t, err)
	require.Equal(t, featureBranch.CommitID.Base36(), gotPinned.CommitID, "a switch must pin the new branch head")
	require.Empty(t, gotPinned.CommitHash)

	err = updater.Switch(ctx, checkout, "does-not-exist")
	require.Error(t, err, "switching to a missing branch must fail")
	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 404, domErr.Code)
	require.Equal(t, "feature", loadBranchConfig(t, checkout), "a failed switch must not change the branch")
}

func loadBranchConfig(t *testing.T, target string) string {
	t.Helper()
	lr := localrepo.NewLocalRepo()
	require.NoError(t, lr.Init(target))
	defer func() { _ = lr.Close() }()
	cfg, err := lr.LoadConfig()
	require.NoError(t, err)
	return cfg.Branch
}
