// Package e2e is the Nipa Enterprise Edition smoke suite: postgres and minio
// run in testcontainers, the server graph is built on the ee repositories and
// the S3 chunk store, and the real client performs a clone/push/tag round trip.
//
// Enterprise Edition: see ee/LICENSE.
package e2e

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	tcminio "github.com/testcontainers/testcontainers-go/modules/minio"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	"google.golang.org/grpc"

	eedb "github.com/nipalab/nipa/ee/db"
	"github.com/nipalab/nipa/ee/nodelease"
	"github.com/nipalab/nipa/ee/repository/postgres"
	s3store "github.com/nipalab/nipa/ee/storage/s3"
	"github.com/nipalab/nipa/ee/storageusage"
	"github.com/nipalab/nipa/ee/treeconvert"
	clientdomain "github.com/nipalab/nipa/internal/client/domain"
	clientgrpc "github.com/nipalab/nipa/internal/client/grpc"
	"github.com/nipalab/nipa/internal/client/localrepo"
	clientusecase "github.com/nipalab/nipa/internal/client/usecase"
	"github.com/nipalab/nipa/internal/config"
	"github.com/nipalab/nipa/internal/grpc/pb"
	servergrpc "github.com/nipalab/nipa/internal/grpc/server"
	"github.com/nipalab/nipa/internal/hasher"
	"github.com/nipalab/nipa/internal/http/api"
	"github.com/nipalab/nipa/internal/repository/treecache"
	"github.com/nipalab/nipa/internal/serverapp"
	"github.com/nipalab/nipa/internal/snow"
	"github.com/nipalab/nipa/internal/storage"
	serverusecase "github.com/nipalab/nipa/internal/usecase"
	"github.com/nipalab/nipa/internal/webhook"
)

const (
	e2eJWTSecret   = "ee-e2e-secret"
	e2eOrgSlug     = "default"
	e2eProjectSlug = "default"
	e2eSuperAdmin  = "nipa"
	e2eSuperPass   = "nipa"
	e2eBucket      = "nipa"
	e2eMinioUser   = "minioadmin"
	e2eMinioPass   = "minioadmin"
)

var (
	testPGDSN      string
	testS3Endpoint string
)

func TestMain(m *testing.M) {
	ctx := context.Background()

	var pgContainer *tcpostgres.PostgresContainer
	if dsn := os.Getenv("NIPA_TEST_POSTGRES_DSN"); dsn != "" {
		testPGDSN = dsn
	} else {
		container, err := tcpostgres.Run(ctx, "postgres:17",
			tcpostgres.WithDatabase("nipa"),
			tcpostgres.WithUsername("nipa"),
			tcpostgres.WithPassword("nipa"),
			tcpostgres.BasicWaitStrategies(),
		)
		if err != nil {
			fmt.Fprintln(os.Stderr, "start postgres container:", err)
			os.Exit(1)
		}
		pgContainer = container
		dsn, err := container.ConnectionString(ctx, "sslmode=disable")
		if err != nil {
			fmt.Fprintln(os.Stderr, "postgres connection string:", err)
			os.Exit(1)
		}
		testPGDSN = dsn
	}

	var minioContainer *tcminio.MinioContainer
	if endpoint := os.Getenv("NIPA_TEST_S3_ENDPOINT"); endpoint != "" {
		testS3Endpoint = endpoint
	} else {
		image := os.Getenv("NIPA_TEST_S3_IMAGE")
		if image == "" {
			image = "docker.io/pgsty/minio:latest"
		}
		container, err := tcminio.Run(ctx, image)
		if err != nil {
			fmt.Fprintln(os.Stderr, "start minio container:", err)
			if pgContainer != nil {
				_ = testcontainers.TerminateContainer(pgContainer)
			}
			os.Exit(1)
		}
		minioContainer = container
		endpoint, err := container.ConnectionString(ctx)
		if err != nil {
			fmt.Fprintln(os.Stderr, "minio connection string:", err)
			os.Exit(1)
		}
		testS3Endpoint = endpoint
	}

	// Every test migrates the database (eedb.MigrateUp) and runs on the final
	// schema: check once that it has none of the tables the tree redesign
	// dropped.
	code := 1
	if err := checkFinalSchema(ctx, testPGDSN); err != nil {
		fmt.Fprintln(os.Stderr, "FAIL:", err)
	} else {
		code = m.Run()
	}
	if pgContainer != nil {
		_ = testcontainers.TerminateContainer(pgContainer)
	}
	if minioContainer != nil {
		_ = testcontainers.TerminateContainer(minioContainer)
	}
	os.Exit(code)
}

type memoryStore struct {
	mu   sync.Mutex
	data map[string]*clientdomain.LoginResult
}

func newMemoryStore() *memoryStore {
	return &memoryStore{data: map[string]*clientdomain.LoginResult{}}
}

func (s *memoryStore) SaveToken(data *clientdomain.LoginResult) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data[data.Host] = data
	return nil
}

func (s *memoryStore) LoadToken(host string) (*clientdomain.LoginResult, error) {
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

func startEnterpriseServer(t *testing.T, dbConn *sql.DB, chunkStore storage.ChunkStore, node snow.Node, ledger *storageusage.Ledger) string {
	t.Helper()
	host, _ := startEnterpriseServerWithUsecases(t, dbConn, chunkStore, node, ledger)
	return host
}

func startEnterpriseServerWithUsecases(t *testing.T, dbConn *sql.DB, chunkStore storage.ChunkStore, node snow.Node, ledger *storageusage.Ledger) (string, serverapp.Usecases) {
	t.Helper()
	return startEnterpriseServerWith(t, dbConn, chunkStore, node, serverOptions{ledger: ledger})
}

// serverOptions extends the smoke server: rest replaces the chunk-only HTTP
// handler with a full REST container built from the registry.
type serverOptions struct {
	ledger         *storageusage.Ledger
	seatGate       serverusecase.SeatGate
	chunkStores    serverusecase.ChunkStores
	projectStorage serverusecase.ProjectStorageAssigner
	gcGuard        serverusecase.ChunkGCGuard
	rest           func(reg *serverapp.Registry) http.Handler
	// integrations turns the issue tracker integration on, with remote links
	// pointing at https://nipa.example and trackers allowed on loopback.
	integrations bool
	// uploadMode is CHUNK_UPLOAD_MODE; empty is direct.
	uploadMode string
	// packs turns CHUNK_PACKS on (with uploadMode proxy).
	packs bool
	// verifyMode is CHUNK_VERIFY_MODE; empty is readback.
	verifyMode string
}

// lastTreeCache is the tree cache of the server started last (the everyday
// mix reports its size).
var lastTreeCache *treecache.Cache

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

func startEnterpriseServerWith(t *testing.T, dbConn *sql.DB, chunkStore storage.ChunkStore, node snow.Node, opts serverOptions) (string, serverapp.Usecases) {
	t.Helper()
	ledger := opts.ledger

	passwordHasher := hasher.NewHasher(2)
	t.Cleanup(passwordHasher.Close)

	webhookRepo := postgres.NewWebhookRepository(dbConn)
	fileLockRepo := postgres.NewFileLockRepository(dbConn)
	maintenanceRepo := postgres.NewMaintenanceRepository(dbConn)
	maintenanceSvc, maintenancePoller := serverapp.NewMaintenance(&config.Config{}, maintenanceRepo, nil)
	require.NoError(t, maintenancePoller.Poll(context.Background()))
	deps := serverapp.UsecaseDeps{
		Maintenance:         maintenanceSvc,
		MFAEnabledByDefault: true,
		Config: &config.Config{
			JWTKey:                 e2eJWTSecret,
			ChunkURLSigningKey:     "ee-e2e-chunk-signing-key",
			ChunkPresignTTLSeconds: 3600,
			ChunkMaxPageSize:       1000,
			ChunkUploadMode:        opts.uploadMode,
			ChunkPacks:             packsSetting(opts.packs),
			ChunkVerifyMode:        opts.verifyMode,
		},
		DB:                dbConn,
		Snow:              node,
		Hasher:            passwordHasher,
		ChunkStore:        chunkStore,
		WebhookDispatcher: webhook.NewDispatcher(webhookRepo, webhook.NewClient(webhook.ClientConfig{}), node, webhook.Config{}),
	}
	if ledger != nil {
		deps.StorageLedger = ledger
	}
	deps.SeatGate = opts.seatGate
	if opts.integrations {
		deps.Config.IntegrationsEncryptionKey = base64.StdEncoding.EncodeToString([]byte(strings.Repeat("e", 32)))
		deps.Config.IssueTrackerEgressAllowlist = "127.0.0.1"
		deps.Config.PublicBaseURL = "https://nipa.example"
		deps.IssueDispatch = serverusecase.IssueDispatchConfig{PollInterval: 50 * time.Millisecond, InitialBackoff: 50 * time.Millisecond, MinInterval: time.Millisecond}
	}
	deps.ChunkStores = opts.chunkStores
	deps.ProjectStorage = opts.projectStorage
	deps.ChunkGCGuard = opts.gcGuard
	// Every server of the suite reads through a tree cache, as nipad-ee does
	// (NIPA_TEST_TREE_CACHE_BYTES overrides the budget; 0 runs uncached).
	treeCache := treecache.New(e2eTreeCacheBytes())
	lastTreeCache = treeCache
	uc := serverapp.BuildUsecases(serverusecase.Repositories{
		Org:                postgres.NewOrgRepository(dbConn),
		OrgInvitation:      postgres.NewOrgInvitationRepository(dbConn),
		Project:            postgres.NewProjectRepository(dbConn),
		Auth:               postgres.NewAuthRepository(dbConn),
		SSHKey:             postgres.NewSSHKeyRepository(dbConn),
		MFA:                postgres.NewMFARepository(dbConn),
		User:               postgres.NewUserRepository(dbConn),
		Branch:             postgres.NewBranchRepository(dbConn).WithTreeCache(treeCache),
		Push:               postgres.NewPushRepository(dbConn).WithTreeCache(treeCache),
		PBAC:               postgres.NewPBACRepository(dbConn),
		Group:              postgres.NewGroupRepository(dbConn),
		FileLock:           fileLockRepo,
		FileLockSerializer: fileLockRepo,
		MergeRequest:       postgres.NewMergeRequestRepository(dbConn),
		MergeRequestReview: postgres.NewMergeRequestReviewRepository(dbConn),
		MergeRequestCheck:  postgres.NewMergeRequestCheckRepository(dbConn),
		Tag:                postgres.NewTagRepository(dbConn),
		Webhook:            webhookRepo,
		Email:              postgres.NewEmailRepository(dbConn),
		Audit:              postgres.NewAuditRepository(dbConn),
		ServiceToken:       postgres.NewServiceTokenRepository(dbConn),
		Maintenance:        maintenanceRepo,
		IssueTracker:       postgres.NewIssueTrackerRepository(dbConn),
	}, deps)
	reg := serverapp.NewRegistry(uc)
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

	interceptor := servergrpc.NewInterceptor(uc.Auth)
	maintenanceInterceptor := servergrpc.NewMaintenance(maintenanceSvc, nil)
	grpcServer := grpc.NewServer(
		grpc.ChainUnaryInterceptor(interceptor.JWTUnary(), maintenanceInterceptor.Unary()),
		grpc.ChainStreamInterceptor(interceptor.JWTStream(), maintenanceInterceptor.Stream()),
	)
	pb.RegisterNipaServiceServer(grpcServer, servergrpc.New(reg))

	var chunkHandler http.Handler
	if opts.rest != nil {
		chunkHandler = opts.rest(reg)
	} else {
		chunkHandler = api.NewChunkTransferHandler(uc.Chunk, uc.Common, maintenanceSvc)
	}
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

func packsSetting(on bool) string {
	if on {
		return config.ChunkPacksOn
	}
	return config.ChunkPacksOff
}

func newS3ChunkStore(t *testing.T) storage.ChunkStore {
	t.Helper()

	endpoint := testS3Endpoint
	if !strings.Contains(endpoint, "://") {
		endpoint = "http://" + endpoint
	}
	secure := strings.HasPrefix(endpoint, "https://")
	host := strings.TrimPrefix(strings.TrimPrefix(endpoint, "http://"), "https://")

	ctx := context.Background()
	admin, err := minio.New(host, &minio.Options{
		Creds:  credentials.NewStaticV4(e2eMinioUser, e2eMinioPass, ""),
		Secure: secure,
	})
	require.NoError(t, err)

	// The minio module's wait strategy can report the container ready before
	// the server accepts S3 calls ("Server not initialized yet, please try
	// again"), so retry until the bucket exists or can be created.
	require.Eventually(t, func() bool {
		exists, err := admin.BucketExists(ctx, e2eBucket)
		if err != nil {
			return false
		}
		if exists {
			return true
		}
		return admin.MakeBucket(ctx, e2eBucket, minio.MakeBucketOptions{}) == nil
	}, 30*time.Second, 250*time.Millisecond, "minio bucket %q must become ready", e2eBucket)

	store, err := s3store.New(ctx, s3store.Config{
		Endpoint:        endpoint,
		Bucket:          e2eBucket,
		AccessKeyID:     e2eMinioUser,
		SecretAccessKey: e2eMinioPass,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func writeFile(t *testing.T, target, path, content string) {
	t.Helper()
	fp := filepath.Join(target, filepath.FromSlash(path))
	require.NoError(t, os.MkdirAll(filepath.Dir(fp), 0o755))
	require.NoError(t, os.WriteFile(fp, []byte(content), 0o644))
}

func stagePath(t *testing.T, target, path string) {
	t.Helper()
	lr := localrepo.NewLocalRepo()
	require.NoError(t, lr.Init(target))
	defer func() { _ = lr.Close() }()
	require.NoError(t, lr.StageAdd(path))
}

func readFile(t *testing.T, target, path string) string {
	t.Helper()
	got, err := os.ReadFile(filepath.Join(target, filepath.FromSlash(path)))
	require.NoError(t, err)
	return string(got)
}

func mustSnowNode(t *testing.T, nodeID int64) snow.Node {
	t.Helper()
	node, err := snow.NewNode(nodeID)
	require.NoError(t, err)
	return node
}

func connectClient(t *testing.T, host string, opts ...clientgrpc.ClientOption) (*clientusecase.Repo, *clientusecase.Push) {
	t.Helper()

	ctx := context.Background()
	store := newMemoryStore()
	transport := clientgrpc.NewTransport()
	session := clientusecase.NewSession(store, transport, failPrompt{})
	grpcClient := clientgrpc.NewClient(transport, session, opts...)
	auth := clientusecase.NewAuth(grpcClient, store, failPrompt{})
	require.NoError(t, grpcClient.Connect(ctx, host))

	loginResult, err := grpcClient.LoginWithUsernamePassword(ctx, host, e2eSuperAdmin, e2eSuperPass)
	require.NoError(t, err)
	require.NoError(t, store.SaveToken(loginResult))

	return clientusecase.NewRepo(auth, grpcClient, localrepo.NewLocalRepo()),
		clientusecase.NewPush(auth, grpcClient, localrepo.NewLocalRepo())
}

func TestEnterpriseClonePushTag(t *testing.T) {
	ctx := context.Background()

	dbConn, err := eedb.Open(testPGDSN, eedb.PoolConfig{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = dbConn.Close() })
	require.NoError(t, eedb.MigrateUp(dbConn))

	host := startEnterpriseServer(t, dbConn, newS3ChunkStore(t), mustSnowNode(t, 0), nil)

	store := newMemoryStore()
	transport := clientgrpc.NewTransport()
	session := clientusecase.NewSession(store, transport, failPrompt{})
	grpcClient := clientgrpc.NewClient(transport, session)
	auth := clientusecase.NewAuth(grpcClient, store, failPrompt{})
	require.NoError(t, grpcClient.Connect(ctx, host))

	loginResult, err := grpcClient.LoginWithUsernamePassword(ctx, host, e2eSuperAdmin, e2eSuperPass)
	require.NoError(t, err)
	require.NotEmpty(t, loginResult.AccessToken)
	require.NoError(t, store.SaveToken(loginResult))

	repo := clientusecase.NewRepo(auth, grpcClient, localrepo.NewLocalRepo())
	url := "http://" + host + "/" + e2eOrgSlug + "/" + e2eProjectSlug

	target := filepath.Join(t.TempDir(), "work")
	require.NoError(t, repo.Clone(ctx, url, host, e2eOrgSlug, e2eProjectSlug, "", nil, target))

	const content = "enterprise e2e through s3\n"
	writeFile(t, target, "hello.txt", content)
	stagePath(t, target, "hello.txt")

	pusher := clientusecase.NewPush(auth, grpcClient, localrepo.NewLocalRepo())
	require.NoError(t, pusher.Run(ctx, target, "add hello"))

	checkout := filepath.Join(t.TempDir(), "checkout")
	require.NoError(t, repo.Clone(ctx, url, host, e2eOrgSlug, e2eProjectSlug, "", nil, checkout))
	require.Equal(t, content, readFile(t, checkout, "hello.txt"))

	tagUc := clientusecase.NewTag(auth, grpcClient, localrepo.NewLocalRepo())
	created, err := tagUc.Create(ctx, target, "v0.1.0", "first enterprise release", clientusecase.TagTarget{Branch: "main"})
	require.NoError(t, err)
	require.Equal(t, "v0.1.0", created.Name)

	tags, err := tagUc.List(ctx, target)
	require.NoError(t, err)
	require.Len(t, tags, 1)
	require.Equal(t, "v0.1.0", tags[0].Name)
	require.NotEmpty(t, tags[0].CommitID)
}

func TestEnterpriseTwoInstanceNodeLease(t *testing.T) {
	ctx := context.Background()

	dbConn, err := eedb.Open(testPGDSN, eedb.PoolConfig{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = dbConn.Close() })
	require.NoError(t, eedb.MigrateUp(dbConn))

	_, err = dbConn.ExecContext(ctx, "DELETE FROM snowflake_node_leases")
	require.NoError(t, err)

	newManager := func(holder string) *nodelease.Manager {
		t.Helper()
		manager, err := nodelease.New(nodelease.Config{DB: dbConn, Holder: holder, TTL: 30 * time.Second})
		require.NoError(t, err)
		t.Cleanup(func() { manager.Release(context.Background()) })
		return manager
	}

	mgrA := newManager("instance-a")
	nodeA, err := mgrA.Acquire(ctx)
	require.NoError(t, err)

	mgrB := newManager("instance-b")
	nodeB, err := mgrB.Acquire(ctx)
	require.NoError(t, err)

	mgrC := newManager("instance-c")
	_, err = mgrC.Acquire(ctx)
	require.NoError(t, err)

	require.NotEqual(t, mgrA.NodeID(), mgrB.NodeID())
	require.NotEqual(t, mgrA.NodeID(), mgrC.NodeID())
	require.NotEqual(t, mgrB.NodeID(), mgrC.NodeID())

	var leased int
	require.NoError(t, dbConn.QueryRowContext(ctx, "SELECT count(*) FROM snowflake_node_leases").Scan(&leased))
	require.Equal(t, 3, leased)

	chunkStore := newS3ChunkStore(t)
	hostA := startEnterpriseServer(t, dbConn, chunkStore, nodeA, nil)
	hostB := startEnterpriseServer(t, dbConn, chunkStore, nodeB, nil)

	repoA, pushA := connectClient(t, hostA)
	repoB, pushB := connectClient(t, hostB)

	urlA := "http://" + hostA + "/" + e2eOrgSlug + "/" + e2eProjectSlug
	urlB := "http://" + hostB + "/" + e2eOrgSlug + "/" + e2eProjectSlug

	targetA := filepath.Join(t.TempDir(), "work-a")
	require.NoError(t, repoA.Clone(ctx, urlA, hostA, e2eOrgSlug, e2eProjectSlug, "", nil, targetA))
	writeFile(t, targetA, "instance-a.txt", "written through instance a\n")
	stagePath(t, targetA, "instance-a.txt")
	require.NoError(t, pushA.Run(ctx, targetA, "add instance-a.txt"))

	targetB := filepath.Join(t.TempDir(), "work-b")
	require.NoError(t, repoB.Clone(ctx, urlB, hostB, e2eOrgSlug, e2eProjectSlug, "", nil, targetB))
	require.Equal(t, "written through instance a\n", readFile(t, targetB, "instance-a.txt"))
	writeFile(t, targetB, "instance-b.txt", "written through instance b\n")
	stagePath(t, targetB, "instance-b.txt")
	require.NoError(t, pushB.Run(ctx, targetB, "add instance-b.txt"))

	checkout := filepath.Join(t.TempDir(), "checkout")
	require.NoError(t, repoA.Clone(ctx, urlA, hostA, e2eOrgSlug, e2eProjectSlug, "", nil, checkout))
	require.Equal(t, "written through instance b\n", readFile(t, checkout, "instance-b.txt"))

	mgrA.Release(ctx)
	mgrB.Release(ctx)
	mgrC.Release(ctx)

	require.NoError(t, dbConn.QueryRowContext(ctx, "SELECT count(*) FROM snowflake_node_leases").Scan(&leased))
	require.Zero(t, leased)

	reacquired, err := newManager("instance-d").Acquire(ctx)
	require.NoError(t, err)
	require.NotNil(t, reacquired)
}

func TestEnterpriseStorageQuota(t *testing.T) {
	ctx := context.Background()

	dbConn, err := eedb.Open(testPGDSN, eedb.PoolConfig{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = dbConn.Close() })
	require.NoError(t, eedb.MigrateUp(dbConn))

	ledger := storageusage.NewLedger(dbConn, storageusage.Config{})
	quota := int64(64)
	require.NoError(t, ledger.SetComputedQuota(ctx, snow.ID(1), quota))

	host := startEnterpriseServer(t, dbConn, newS3ChunkStore(t), mustSnowNode(t, 0), ledger)

	repo, pusher := connectClient(t, host)
	url := "http://" + host + "/" + e2eOrgSlug + "/" + e2eProjectSlug

	target := filepath.Join(t.TempDir(), "work")
	require.NoError(t, repo.Clone(ctx, url, host, e2eOrgSlug, e2eProjectSlug, "", nil, target))

	raw := make([]byte, 4096)
	_, err = rand.Read(raw)
	require.NoError(t, err)
	writeFile(t, target, "big.txt", hex.EncodeToString(raw))
	stagePath(t, target, "big.txt")

	err = pusher.Run(ctx, target, "add big")
	require.Error(t, err)
	var clientErr *clientdomain.Error
	require.ErrorAs(t, err, &clientErr)
	require.Equal(t, 402, clientErr.Code, "push over quota: %v", err)

	bigger := int64(1 << 20)
	require.NoError(t, ledger.SetComputedQuota(ctx, snow.ID(1), bigger))
	require.NoError(t, pusher.Run(ctx, target, "add big"))

	summary, err := ledger.OrgStorage(ctx, snow.ID(1))
	require.NoError(t, err)
	require.Positive(t, summary.UsedBytes)
	require.NotNil(t, summary.QuotaBytes)
	require.Equal(t, bigger, *summary.QuotaBytes)
}

func TestEnterpriseS3Probe(t *testing.T) {
	store, ok := newS3ChunkStore(t).(*s3store.Store)
	require.True(t, ok)
	require.NoError(t, store.Probe(context.Background()))
}

// checkFinalSchema migrates the database and fails when any table the tree
// redesign dropped is still there.
func checkFinalSchema(ctx context.Context, dsn string) error {
	db, err := eedb.Open(dsn, eedb.AdminPoolConfig())
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	if err := eedb.MigrateUp(db); err != nil {
		return err
	}
	n, err := treeconvert.CountTables(ctx, db, treeconvert.DroppedTreeTables)
	if err != nil {
		return err
	}
	if n > 0 {
		return fmt.Errorf("%d of the tables the tree redesign dropped are still there", n)
	}
	return nil
}
