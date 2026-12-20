package e2e

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/client/domain"
	clientgrpc "github.com/nipalab/nipa/internal/client/grpc"
	"github.com/nipalab/nipa/internal/client/localrepo"
	clientusecase "github.com/nipalab/nipa/internal/client/usecase"
	serverDomain "github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/hasher"
	"github.com/nipalab/nipa/internal/repository/sqlite"
	"github.com/nipalab/nipa/internal/snow"
)

func writeBinaryFile(t *testing.T, target, path string) {
	t.Helper()
	writeBinaryContent(t, target, path, []byte{0x89, 'P', 'N', 'G', 0x00, 0x01, 0x02, 0x03})
}

func writeBinaryContent(t *testing.T, target, path string, content []byte) {
	t.Helper()
	full := filepath.Join(target, filepath.FromSlash(path))
	require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
	require.NoError(t, os.WriteFile(full, content, 0o644))
}

func projectIDFromDB(t *testing.T, dbConn *sql.DB) snow.ID {
	t.Helper()
	ctx := context.Background()
	org, err := sqlite.NewOrgRepository(dbConn).GetBySlug(ctx, e2eOrgSlug)
	require.NoError(t, err)
	project, err := sqlite.NewProjectRepository(dbConn).GetByOrgIDAndSlug(ctx, org.ID, e2eProjectSlug)
	require.NoError(t, err)
	return project.ID
}

func seedOtherUserLock(t *testing.T, dbConn *sql.DB, path string) {
	t.Helper()
	ctx := context.Background()
	_, err := dbConn.ExecContext(ctx,
		`INSERT INTO users (id, name, email, password) VALUES (9001, 'bob', 'bob@example.com', 'x')`)
	require.NoError(t, err)
	_, err = dbConn.ExecContext(ctx,
		`INSERT INTO file_locks (id, project_id, branch_id, path, held_by) VALUES (9100, ?, NULL, ?, 9001)`,
		projectIDFromDB(t, dbConn).Int64(), path)
	require.NoError(t, err)
}

func setProjectLockScope(t *testing.T, dbConn *sql.DB, scope string) {
	t.Helper()
	_, err := dbConn.ExecContext(context.Background(),
		`UPDATE projects SET settings = json_set(settings, '$.lock_scope', ?)`, scope)
	require.NoError(t, err)
}

func TestEndToEnd_FileLockPushLifecycle(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	host := startTestServer(t, openTestDB(t))
	grpcClient, auth := newLoggedInClient(t, host)
	pusher := clientusecase.NewPush(auth, grpcClient, localrepo.NewLocalRepo())
	locks := clientusecase.NewFileLock(auth, grpcClient, localrepo.NewLocalRepo())

	dir := cloneWorktree(t, grpcClient, auth, host, "main")
	writeBinaryFile(t, dir, "art/tex.png")
	stagePath(t, dir, "art/tex.png")

	require.NoError(t, pusher.Run(ctx, dir, "new binary needs no lock"),
		"adding a brand-new binary file must not require a lock")

	writeBinaryContent(t, dir, "art/tex.png", []byte{0x89, 'P', 'N', 'G', 0x00, 0x09, 0x08, 0x07})
	stagePath(t, dir, "art/tex.png")

	err := pusher.Run(ctx, dir, "unlocked edit")
	require.Error(t, err, "editing a tracked binary without a lock must be rejected")
	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 409, domErr.Code)
	require.Contains(t, domErr.Message, "requires a lock")

	lock, err := locks.Lock(ctx, dir, "art/tex.png", clientusecase.LockOptions{})
	require.NoError(t, err)
	require.True(t, lock.Global, "the default branch gets a project-global lock")

	require.NoError(t, pusher.Run(ctx, dir, "locked binary"))

	list, err := listLocks(ctx, locks, dir)
	require.NoError(t, err)
	require.Empty(t, list, "landing a push releases the owner's exact-path lock")
}

func TestEndToEnd_FileLockConflictAndBranchScope(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dbConn := openTestDB(t)
	setProjectLockScope(t, dbConn, "branch")
	host := startTestServer(t, dbConn)
	grpcClient, auth := newLoggedInClient(t, host)
	pusher := clientusecase.NewPush(auth, grpcClient, localrepo.NewLocalRepo())
	locks := clientusecase.NewFileLock(auth, grpcClient, localrepo.NewLocalRepo())

	mainDir := cloneWorktree(t, grpcClient, auth, host, "main")
	writeFile(t, mainDir, "readme.txt", "base\n")
	stagePath(t, mainDir, "readme.txt")
	require.NoError(t, pusher.Run(ctx, mainDir, "seed main"))

	seedOtherUserLock(t, dbConn, "tex.png")

	writeBinaryFile(t, mainDir, "tex.png")
	stagePath(t, mainDir, "tex.png")

	err := pusher.Run(ctx, mainDir, "blocked by bob")
	require.Error(t, err)
	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 409, domErr.Code)
	require.Contains(t, domErr.Message, "bob")

	_, err = locks.Lock(ctx, mainDir, "tex.png", clientusecase.LockOptions{})
	require.Error(t, err, "the mainline lock is already held by another user")

	_, err = grpcClient.CreateBranch(ctx, e2eOrgSlug, e2eProjectSlug, "artwork", "main", "", "")
	require.NoError(t, err)
	artDir := cloneWorktree(t, grpcClient, auth, host, "artwork")

	devLock, err := locks.Lock(ctx, artDir, "tex.png", clientusecase.LockOptions{})
	require.NoError(t, err, "a development branch has its own lock scope")
	require.False(t, devLock.Global)
	require.Equal(t, "artwork", devLock.Branch)

	writeBinaryFile(t, artDir, "tex.png")
	stagePath(t, artDir, "tex.png")
	require.NoError(t, pusher.Run(ctx, artDir, "dev branch edit"))

	list, err := listLocks(ctx, locks, artDir)
	require.NoError(t, err)
	require.Len(t, list, 1, "only bob's mainline lock remains; the branch lock landed")
	require.Equal(t, "bob", list[0].HeldByName)

	dirDir := cloneWorktree(t, grpcClient, auth, host, "main")
	dirLock, err := locks.Lock(ctx, dirDir, "assets/", clientusecase.LockOptions{})
	require.NoError(t, err)
	require.Equal(t, "assets", dirLock.Path)
	writeBinaryFile(t, dirDir, "assets/orc.png")
	stagePath(t, dirDir, "assets/orc.png")
	require.NoError(t, pusher.Run(ctx, dirDir, "directory lock covers new binaries"))

	_, err = locks.Lock(ctx, artDir, "wip.png", clientusecase.LockOptions{})
	require.NoError(t, err)
	require.NoError(t, grpcClient.DeleteBranch(ctx, e2eOrgSlug, e2eProjectSlug, "artwork"))

	list, err = listLocks(ctx, locks, mainDir)
	require.NoError(t, err)
	require.Len(t, list, 2, "deleting the branch releases its scoped locks")
	for _, lock := range list {
		require.NotEqual(t, "wip.png", lock.Path)
	}
}

func TestEndToEnd_FileLockMergeRequest(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dbConn := openTestDB(t)
	setProjectLockScope(t, dbConn, "branch")
	host := startTestServer(t, dbConn)
	grpcClient, auth := newLoggedInClient(t, host)
	pusher := clientusecase.NewPush(auth, grpcClient, localrepo.NewLocalRepo())
	locks := clientusecase.NewFileLock(auth, grpcClient, localrepo.NewLocalRepo())
	requests := clientusecase.NewMergeRequest(auth, grpcClient, localrepo.NewLocalRepo())

	mainDir := cloneWorktree(t, grpcClient, auth, host, "main")
	writeFile(t, mainDir, "a.txt", "base\n")
	stagePath(t, mainDir, "a.txt")
	require.NoError(t, pusher.Run(ctx, mainDir, "seed main"))

	_, err := grpcClient.CreateBranch(ctx, e2eOrgSlug, e2eProjectSlug, "hero", "main", "", "")
	require.NoError(t, err)
	heroDir := cloneWorktree(t, grpcClient, auth, host, "hero")

	writeBinaryFile(t, heroDir, "hero.png")
	stagePath(t, heroDir, "hero.png")
	_, err = locks.Lock(ctx, heroDir, "hero.png", clientusecase.LockOptions{})
	require.NoError(t, err)
	require.NoError(t, pusher.Run(ctx, heroDir, "add hero art"))

	seedOtherUserLock(t, dbConn, "blocked.png")
	writeBinaryFile(t, heroDir, "blocked.png")
	stagePath(t, heroDir, "blocked.png")
	_, err = locks.Lock(ctx, heroDir, "blocked.png", clientusecase.LockOptions{})
	require.NoError(t, err)
	require.NoError(t, pusher.Run(ctx, heroDir, "add blocked art"))

	_, err = requests.Create(ctx, heroDir, clientusecase.CreateMergeRequestOptions{Title: "Hero art"})
	require.Error(t, err, "a binary path locked on the target scope must block the request")
	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 409, domErr.Code)
	require.Contains(t, domErr.Message, "bob")

	list, err := listLocks(ctx, locks, mainDir)
	require.NoError(t, err)
	require.Len(t, list, 1, "a failed request must not leave partial locks behind")

	require.NoError(t, locks.Unlock(ctx, mainDir, "blocked.png", ""))

	mr, err := requests.Create(ctx, heroDir, clientusecase.CreateMergeRequestOptions{Title: "Hero art"})
	require.NoError(t, err)

	list, err = listLocks(ctx, locks, mainDir)
	require.NoError(t, err)
	require.Len(t, list, 2, "the request owns both binary paths on the mainline scope")
	for _, lock := range list {
		require.True(t, lock.Global)
		require.NotNil(t, lock.MergeRequestNumber)
		require.Equal(t, mr.Number, *lock.MergeRequestNumber)
	}

	merged, info, err := requests.Merge(ctx, mainDir, strconv.FormatInt(mr.Number, 10), "", false)
	require.NoError(t, err)
	require.Equal(t, domain.MergeRequestMerged, merged.Status)
	require.Equal(t, "mergeable", info.Status)

	list, err = listLocks(ctx, locks, mainDir)
	require.NoError(t, err)
	require.Empty(t, list, "merging the request releases its locks")
}

func seedUserWithPassword(t *testing.T, dbConn *sql.DB, id int64, name, email, password string) {
	t.Helper()
	h := hasher.NewHasher(1)
	defer h.Close()
	hash, err := h.Hash(password)
	require.NoError(t, err)
	_, err = dbConn.ExecContext(context.Background(),
		`INSERT INTO users (id, name, email, password) VALUES (?, ?, ?, ?)`, id, name, email, hash)
	require.NoError(t, err)
}

func newClientWithPassword(t *testing.T, host, email, password string) (*clientgrpc.Client, *clientusecase.Auth) {
	t.Helper()
	store := newMemoryStore()
	transport := clientgrpc.NewTransport()
	session := clientusecase.NewSession(store, transport, failPrompt{})
	grpcClient := clientgrpc.NewClient(transport, session)
	require.NoError(t, grpcClient.Connect(context.Background(), host))

	loginResult, err := grpcClient.LoginWithUsernamePassword(context.Background(), host, email, password)
	require.NoError(t, err)
	require.NoError(t, store.SaveToken(loginResult))
	return grpcClient, clientusecase.NewAuth(grpcClient, store, failPrompt{})
}

func TestEndToEnd_FileLockAdminMergesAuthorRequest(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dbConn := openTestDB(t)
	host := startTestServer(t, dbConn)
	adminClient, adminAuth := newLoggedInClient(t, host)

	seedUserWithPassword(t, dbConn, 9100, "author", "author@example.com", "password123")
	_, err := adminClient.CreatePBACRule(ctx, e2eOrgSlug, e2eProjectSlug,
		snow.ID(9100).Base36(), "", "", uint64(serverDomain.PermissionRead|serverDomain.PermissionWrite))
	require.NoError(t, err)

	adminPusher := clientusecase.NewPush(adminAuth, adminClient, localrepo.NewLocalRepo())
	mainDir := cloneWorktree(t, adminClient, adminAuth, host, "main")
	writeFile(t, mainDir, "a.txt", "base\n")
	stagePath(t, mainDir, "a.txt")
	require.NoError(t, adminPusher.Run(ctx, mainDir, "seed main"))

	_, err = adminClient.CreateBranch(ctx, e2eOrgSlug, e2eProjectSlug, "author-art", "main", "", "")
	require.NoError(t, err)

	authorClient, authorAuth := newClientWithPassword(t, host, "author@example.com", "password123")
	authorDir := cloneWorktree(t, authorClient, authorAuth, host, "author-art")
	authorPusher := clientusecase.NewPush(authorAuth, authorClient, localrepo.NewLocalRepo())
	authorLocks := clientusecase.NewFileLock(authorAuth, authorClient, localrepo.NewLocalRepo())

	writeBinaryFile(t, authorDir, "hero.png")
	stagePath(t, authorDir, "hero.png")
	_, err = authorLocks.Lock(ctx, authorDir, "hero.png", clientusecase.LockOptions{})
	require.NoError(t, err)
	require.NoError(t, authorPusher.Run(ctx, authorDir, "author art"))

	authorRequests := clientusecase.NewMergeRequest(authorAuth, authorClient, localrepo.NewLocalRepo())
	mr, err := authorRequests.Create(ctx, authorDir, clientusecase.CreateMergeRequestOptions{Title: "Hero art"})
	require.NoError(t, err)

	list, err := listLocks(ctx, authorLocks, authorDir)
	require.NoError(t, err)
	require.Len(t, list, 1)
	require.Equal(t, snow.ID(9100).Base36(), list[0].HeldBy)

	adminRequests := clientusecase.NewMergeRequest(adminAuth, adminClient, localrepo.NewLocalRepo())
	merged, info, err := adminRequests.Merge(ctx, mainDir, strconv.FormatInt(mr.Number, 10), "", false)
	require.NoError(t, err, "an admin must be able to merge an author's request while the author holds its locks")
	require.Equal(t, domain.MergeRequestMerged, merged.Status)
	require.Equal(t, "mergeable", info.Status)

	list, err = listLocks(ctx, authorLocks, authorDir)
	require.NoError(t, err)
	require.Empty(t, list)
}

func TestEndToEnd_FileLockExpiry(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dbConn := openTestDB(t)
	host, uc := startTestServerWithUsecases(t, dbConn)
	var clock atomic.Int64
	clock.Store(time.Now().UnixNano())
	now := func() time.Time { return time.Unix(0, clock.Load()) }
	advance := func(d time.Duration) { clock.Add(int64(d)) }
	uc.FileLock.WithClock(now)

	grpcClient, auth := newLoggedInClient(t, host)
	locks := clientusecase.NewFileLock(auth, grpcClient, localrepo.NewLocalRepo())
	dir := cloneWorktree(t, grpcClient, auth, host, "main")

	_, err := dbConn.ExecContext(ctx,
		`INSERT INTO users (id, name, email, password) VALUES (9001, 'bob', 'bob@example.com', 'x')`)
	require.NoError(t, err)
	bobExpiry := now().Add(2 * time.Minute)
	_, err = sqlite.NewFileLockRepository(dbConn).Create(ctx, serverDomain.FileLock{
		ID: 9100, ProjectID: projectIDFromDB(t, dbConn), Path: "tex.png", HeldBy: 9001, ExpiresAt: &bobExpiry,
	})
	require.NoError(t, err)

	_, err = locks.Lock(ctx, dir, "tex.png", clientusecase.LockOptions{})
	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 409, domErr.Code)
	require.Contains(t, domErr.Message, "bob")
	require.Contains(t, domErr.Message, "expires")

	advance(3 * time.Minute)
	taken, err := locks.Lock(ctx, dir, "tex.png", clientusecase.LockOptions{})
	require.NoError(t, err, "an expired lock no longer blocks anyone")
	require.Nil(t, taken.ExpiresAt)

	_, err = locks.Lock(ctx, dir, "mine.png", clientusecase.LockOptions{TTL: time.Second})
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 400, domErr.Code)

	mine, err := locks.Lock(ctx, dir, "mine.png", clientusecase.LockOptions{TTL: time.Minute})
	require.NoError(t, err)
	require.WithinDuration(t, now().Add(time.Minute), *mine.ExpiresAt, time.Second)

	renewed, err := locks.Lock(ctx, dir, "mine.png", clientusecase.LockOptions{TTL: 10 * time.Minute})
	require.NoError(t, err)
	require.WithinDuration(t, now().Add(10*time.Minute), *renewed.ExpiresAt, time.Second)

	kept, err := locks.Lock(ctx, dir, "mine.png", clientusecase.LockOptions{})
	require.NoError(t, err)
	require.WithinDuration(t, *renewed.ExpiresAt, *kept.ExpiresAt, time.Second, "a re-lock without a ttl keeps the expiry")

	list, err := listLocks(ctx, locks, dir)
	require.NoError(t, err)
	require.Len(t, list, 2)

	advance(11 * time.Minute)
	list, err = listLocks(ctx, locks, dir)
	require.NoError(t, err)
	require.Len(t, list, 1)
	require.Equal(t, "tex.png", list[0].Path)
}

// In the default global scope a lock taken for work on a branch is project-wide
// and survives pushes to that branch; it is released when the work lands on
// the default branch.
func TestEndToEnd_FileLockGlobalScope(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dbConn := openTestDB(t)
	host := startTestServer(t, dbConn)
	grpcClient, auth := newLoggedInClient(t, host)
	pusher := clientusecase.NewPush(auth, grpcClient, localrepo.NewLocalRepo())
	locks := clientusecase.NewFileLock(auth, grpcClient, localrepo.NewLocalRepo())
	requests := clientusecase.NewMergeRequest(auth, grpcClient, localrepo.NewLocalRepo())

	mainDir := cloneWorktree(t, grpcClient, auth, host, "main")
	writeFile(t, mainDir, "a.txt", "base\n")
	stagePath(t, mainDir, "a.txt")
	require.NoError(t, pusher.Run(ctx, mainDir, "seed main"))
	writeBinaryFile(t, mainDir, "tex.png")
	stagePath(t, mainDir, "tex.png")
	require.NoError(t, pusher.Run(ctx, mainDir, "seed binary"))

	_, err := grpcClient.CreateBranch(ctx, e2eOrgSlug, e2eProjectSlug, "artwork", "main", "", "")
	require.NoError(t, err)
	artDir := cloneWorktree(t, grpcClient, auth, host, "artwork")

	lock, err := locks.Lock(ctx, artDir, "tex.png", clientusecase.LockOptions{})
	require.NoError(t, err)
	require.True(t, lock.Global)
	require.Empty(t, lock.Branch)

	writeBinaryContent(t, artDir, "tex.png", []byte{0x89, 'P', 'N', 'G', 0x00, 0x09, 0x08, 0x07})
	stagePath(t, artDir, "tex.png")
	require.NoError(t, pusher.Run(ctx, artDir, "edit on the branch"))

	list, err := listLocks(ctx, locks, mainDir)
	require.NoError(t, err)
	require.Len(t, list, 1, "a push to a non-default branch keeps the pusher's lock")
	require.True(t, list[0].Global)

	mr, err := requests.Create(ctx, artDir, clientusecase.CreateMergeRequestOptions{Title: "Art"})
	require.NoError(t, err)
	merged, _, err := requests.Merge(ctx, mainDir, strconv.FormatInt(mr.Number, 10), "", false)
	require.NoError(t, err)
	require.Equal(t, domain.MergeRequestMerged, merged.Status)

	list, err = listLocks(ctx, locks, mainDir)
	require.NoError(t, err)
	require.Empty(t, list, "merging into the default branch releases the author's lock and the request's")
}

// Switching the scope to global converts branch locks, refuses clashes and
// audits the change.
func TestEndToEnd_FileLockScopeSwitch(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dbConn := openTestDB(t)
	setProjectLockScope(t, dbConn, "branch")
	host, uc := startTestServerWithUsecases(t, dbConn)
	grpcClient, auth := newLoggedInClient(t, host)
	pusher := clientusecase.NewPush(auth, grpcClient, localrepo.NewLocalRepo())
	locks := clientusecase.NewFileLock(auth, grpcClient, localrepo.NewLocalRepo())
	projectID := projectIDFromDB(t, dbConn)

	mainDir := cloneWorktree(t, grpcClient, auth, host, "main")
	writeFile(t, mainDir, "base.txt", "base\n")
	stagePath(t, mainDir, "base.txt")
	require.NoError(t, pusher.Run(ctx, mainDir, "seed main"))
	_, err := grpcClient.CreateBranch(ctx, e2eOrgSlug, e2eProjectSlug, "artwork", "main", "", "")
	require.NoError(t, err)
	artDir := cloneWorktree(t, grpcClient, auth, host, "artwork")

	_, err = locks.Lock(ctx, artDir, "dev.png", clientusecase.LockOptions{})
	require.NoError(t, err)
	_, err = locks.Lock(ctx, mainDir, "clash.png", clientusecase.LockOptions{})
	require.NoError(t, err)
	_, err = locks.Lock(ctx, artDir, "clash.png", clientusecase.LockOptions{})
	require.NoError(t, err)

	adminCtx := serverDomain.ContextWithClaim(ctx, serverDomain.Claims{UserID: 1, IsAdmin: true, IsSuperAdmin: true})
	_, err = uc.Project.SetLockScope(adminCtx, projectID, "global")
	var domErr *serverDomain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 409, domErr.Code)
	require.Contains(t, domErr.Message, "clash.png")

	require.NoError(t, locks.Unlock(ctx, artDir, "clash.png", ""))
	project, err := uc.Project.SetLockScope(adminCtx, projectID, "global")
	require.NoError(t, err)
	require.Equal(t, serverDomain.LockScopeGlobal, project.Settings.EffectiveLockScope())

	list, err := listLocks(ctx, locks, mainDir)
	require.NoError(t, err)
	require.Len(t, list, 2)
	for _, l := range list {
		require.True(t, l.Global, "%s is project-global after the switch", l.Path)
	}

	var count int
	require.NoError(t, dbConn.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM audit_log WHERE action = ? AND metadata LIKE '%"to":"global"%'`,
		serverDomain.AuditProjectLockScopeChanged).Scan(&count))
	require.Equal(t, 1, count)
}

// listLocks returns the lock rows of the project's lock list.
func listLocks(ctx context.Context, locks *clientusecase.FileLock, root string) ([]*domain.FileLock, error) {
	list, err := locks.List(ctx, root)
	if err != nil {
		return nil, err
	}
	return list.Locks, nil
}
