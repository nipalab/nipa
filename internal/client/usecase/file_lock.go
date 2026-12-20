package usecase

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/nipalab/nipa/internal/client/domain"
	serverDomain "github.com/nipalab/nipa/internal/domain"
)

type lockClient interface {
	Connect(ctx context.Context, host string) error
	LockFile(ctx context.Context, org, project, path, branch string, ttl time.Duration) (*domain.FileLock, error)
	UnlockFile(ctx context.Context, org, project, path, branch string) error
	ListFileLocks(ctx context.Context, org, project string) (*domain.FileLockList, error)
}

type lockLocalRepo interface {
	Init(target string) error
	LoadConfig() (*domain.Config, error)
}

type FileLock struct {
	auth      *Auth
	client    lockClient
	localRepo lockLocalRepo
}

func NewFileLock(auth *Auth, client lockClient, localRepo lockLocalRepo) *FileLock {
	return &FileLock{
		auth:      auth,
		client:    client,
		localRepo: localRepo,
	}
}

// LockOptions scopes a lock to a branch (empty = the clone's branch) and makes
// it expire after TTL (zero = permanent). Re-locking with a TTL renews it.
type LockOptions struct {
	Branch string
	TTL    time.Duration
}

func (f *FileLock) Lock(ctx context.Context, root, path string, opts LockOptions) (*domain.FileLock, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, domain.NewUserError("a path is required")
	}
	// Opened first so the boundary check and the path mapping know the
	// clone's working root.
	if err := f.localRepo.Init(root); err != nil {
		return nil, err
	}
	if err := checkTargetsOutsideBoundaries(root, []string{path}); err != nil {
		return nil, err
	}
	url, cfg, err := f.connect(ctx, root)
	if err != nil {
		return nil, err
	}
	path = lockServerPath(root, path)
	branch := strings.TrimSpace(opts.Branch)
	if branch == "" {
		branch = cfg.Branch
	}
	lock, err := f.client.LockFile(ctx, url.Org, url.Project, path, branch, opts.TTL)
	if err != nil {
		return nil, serverMessageInRoot(root, err)
	}
	var scopeWarning string
	if lock != nil {
		lock.LockScope = domain.LockScopeBranch
		// Only a Global lock can belong to a global-scope project; branch
		// locks never do, so the project scope needs a lookup just for these.
		if lock.Global {
			if list, lerr := f.client.ListFileLocks(ctx, url.Org, url.Project); lerr == nil {
				lock.LockScope = list.Scope()
				lock.BranchIgnored = list.Global() && strings.TrimSpace(opts.Branch) != ""
			} else {
				scopeWarning = fmt.Sprintf("locked, but the project's lock scope could not be read: %v", lerr)
			}
		}
	}
	if lock != nil {
		lock.Warning = scopeWarning
	}
	if pins := f.pins(); pins != nil {
		pinned := path
		if lock != nil && lock.Path != "" {
			pinned = lock.Path
		}
		if err := pins.Pin(ctx, root, pinned); err != nil && lock != nil {
			pinWarning := fmt.Sprintf("locked, but the old version of %s was not kept locally: %v", displayPath(root, pinned), err)
			if lock.Warning != "" {
				pinWarning = lock.Warning + "; " + pinWarning
			}
			lock.Warning = pinWarning
		}
	}
	return lock, nil
}

func (f *FileLock) Unlock(ctx context.Context, root, path, branch string) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return domain.NewUserError("a path is required")
	}
	url, cfg, err := f.connect(ctx, root)
	if err != nil {
		return err
	}
	path = lockServerPath(root, path)
	branch = strings.TrimSpace(branch)
	if branch == "" {
		branch = cfg.Branch
	}
	if err := f.client.UnlockFile(ctx, url.Org, url.Project, path, branch); err != nil {
		return serverMessageInRoot(root, err)
	}
	if pins := f.pins(); pins != nil {
		if err := pins.Unpin(ctx, root, path); err != nil {
			slog.Warn("unlocked, but unpinning the local copy failed", "path", path, "error", err)
		}
	}
	return nil
}

// lockRequester is implemented by the gRPC client; it is optional so older
// stubs keep satisfying lockClient.
type lockRequester interface {
	RequestFileLockRelease(ctx context.Context, org, project, lockID, message string) (*domain.FileLockRequest, error)
}

// RequestRelease asks the holder of the lock covering path to release it. An
// empty branch means the clone's branch; a lock of that branch wins over the
// project-global one.
func (f *FileLock) RequestRelease(ctx context.Context, root, path, branch, message string) (*domain.FileLock, *domain.FileLockRequest, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, nil, domain.NewUserError("a path is required")
	}
	requester, ok := f.client.(lockRequester)
	if !ok {
		return nil, nil, domain.NewUserError("asking for a release is not supported by this client")
	}
	url, cfg, err := f.connect(ctx, root)
	if err != nil {
		return nil, nil, err
	}
	asked := path
	path = lockServerPath(root, path)
	branch = strings.TrimSpace(branch)
	if branch == "" {
		branch = cfg.Branch
	}
	list, err := f.client.ListFileLocks(ctx, url.Org, url.Project)
	if err != nil {
		return nil, nil, err
	}
	var locks []*domain.FileLock
	if list != nil {
		locks = list.Locks
	}
	lock := coveringLock(locks, path, branch, list.Global())
	if lock == nil {
		return nil, nil, domain.NewUserError(fmt.Sprintf("%s is not locked", asked))
	}
	request, err := requester.RequestFileLockRelease(ctx, url.Org, url.Project, lock.ID, strings.TrimSpace(message))
	if err != nil {
		return nil, nil, err
	}
	return lock, request, nil
}

// coveringLock picks the lock guarding path. In global scope any covering lock
// applies whatever the branch; in branch scope a lock of the branch wins over
// the project-global (default branch) one.
func coveringLock(locks []*domain.FileLock, path, branch string, globalScope bool) *domain.FileLock {
	var global *domain.FileLock
	for _, lock := range locks {
		if lock == nil || !serverDomain.PrefixCovers(lock.Path, path) {
			continue
		}
		if globalScope {
			return lock
		}
		if !lock.Global && lock.Branch == branch {
			return lock
		}
		if lock.Global && global == nil {
			global = lock
		}
	}
	return global
}

// lockServerPath maps a lock path the user gave (relative to the working-copy
// folder) to the server path locks are kept by. Without a working root the
// path goes to the server as typed, as before.
func lockServerPath(root, path string) string {
	wr := workingRootOf(root)
	if wr.IsIdentity() {
		return path
	}
	n, err := serverDomain.NormalizePathPrefix(path)
	if err != nil {
		return path
	}
	return wr.ToServer(n)
}

func (f *FileLock) pins() *LockPins {
	repo, ok := f.localRepo.(pinLocalRepo)
	if !ok {
		return nil
	}
	downloader, _ := f.client.(ContentDownloader)
	return NewLockPins(f.auth, downloader, repo)
}

func (f *FileLock) List(ctx context.Context, root string) (*domain.FileLockList, error) {
	url, _, err := f.connect(ctx, root)
	if err != nil {
		return nil, err
	}
	return f.client.ListFileLocks(ctx, url.Org, url.Project)
}

func (f *FileLock) connect(ctx context.Context, root string) (*domain.NipaUrl, *domain.Config, error) {
	if err := f.localRepo.Init(root); err != nil {
		return nil, nil, err
	}
	cfg, err := f.localRepo.LoadConfig()
	if err != nil {
		return nil, nil, err
	}
	url, err := domain.ParseNipaUrl(cfg.Url)
	if err != nil {
		return nil, nil, err
	}
	if err := f.client.Connect(ctx, url.Origin); err != nil {
		return nil, nil, err
	}
	if err := f.auth.MakeSureLoggedIn(ctx, url.Host); err != nil {
		return nil, nil, err
	}
	return url, cfg, nil
}
