package usecase

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/chunker"
	"github.com/nipalab/nipa/internal/client/domain"
	serverDomain "github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/snow"
)

type stubRepoInterface struct {
	manifestPaths   []string
	defaultBranch   *serverDomain.Branch
	defaultErr      error
	branch          *serverDomain.Branch
	branchErr       error
	branchName      string
	manifest        *serverDomain.TreeNode
	manifestErr     error
	listBranches    []*serverDomain.Branch
	listErr         error
	createdBranch   *serverDomain.Branch
	createErr       error
	created         string
	createdFrom     string
	createdFromID   string
	createdFromHash string
	deletedBranch   string
	deleteErr       error
	download        map[serverDomain.Hash][]byte
	downloadErr     error
	downloaded      []serverDomain.Hash
	commitLogFn     func(ctx context.Context, org, project, branch string, startCommitID *snow.ID, limit int) ([]*serverDomain.CommitLogEntry, error)
}

func (s *stubRepoInterface) GetDefaultBranch(_ context.Context, _, _ string) (*serverDomain.Branch, error) {
	return s.defaultBranch, s.defaultErr
}

func (s *stubRepoInterface) GetBranchByName(_ context.Context, _, _, name string) (*serverDomain.Branch, error) {
	s.branchName = name
	return s.branch, s.branchErr
}

func (s *stubRepoInterface) GetTreeNodeManifest(_ context.Context, _, _, _ string, paths []string) (*serverDomain.TreeNode, error) {
	s.manifestPaths = append(s.manifestPaths, paths...)
	return s.manifest, s.manifestErr
}

func (s *stubRepoInterface) ListBranches(_ context.Context, _, _ string) ([]*serverDomain.Branch, error) {
	return s.listBranches, s.listErr
}

func (s *stubRepoInterface) CreateBranch(_ context.Context, _, _, name, fromBranch, fromCommitID, fromCommitHash string) (*serverDomain.Branch, error) {
	s.created = name
	s.createdFrom = fromBranch
	s.createdFromID = fromCommitID
	s.createdFromHash = fromCommitHash
	return s.createdBranch, s.createErr
}

func (s *stubRepoInterface) DeleteBranch(_ context.Context, _, _, name string) error {
	s.deletedBranch = name
	return s.deleteErr
}

func (s *stubRepoInterface) DownloadChunks(_ context.Context, _ domain.ChunkScope, hashes []serverDomain.Hash, onChunk func(h serverDomain.Hash, data []byte) error) error {
	s.downloaded = append(s.downloaded, hashes...)
	if s.downloadErr != nil {
		return s.downloadErr
	}
	for _, h := range hashes {
		data, ok := s.download[h]
		if !ok {
			continue
		}
		if err := onChunk(h, data); err != nil {
			return err
		}
	}
	return nil
}

func (s *stubRepoInterface) GetCommitLog(ctx context.Context, org, project, branch string, startCommitID *snow.ID, limit int) ([]*serverDomain.CommitLogEntry, error) {
	if s.commitLogFn != nil {
		return s.commitLogFn(ctx, org, project, branch, startCommitID, limit)
	}
	return nil, nil
}

type stubLocalRepo struct {
	initTarget     string
	config         domain.Config
	loadConfig     *domain.Config
	tree           *serverDomain.TreeNode
	snapshot       *domain.Snapshot
	snapshotCalls  int
	snapshotErrOn  int
	staged         []string
	initErr        error
	configErr      error
	configLoadErr  error
	treeErr        error
	snapshotErr    error
	stagedErr      error
	stageAdd       []string
	stageAddErr    error
	stageRemove    []string
	stageRemoveErr error

	loadCommit      *domain.LocalCommit
	loadCommitErr   error
	syncedTree      *domain.SyncedTree
	syncedTreeErr   error
	treeSaves       int
	applyPushErr    error
	appliedPushes   []domain.PushApply
	savedCommitID   string
	savedCommitHash string
	saveCommitErr   error

	missingChunks      []serverDomain.Hash
	missingChunksErr   error
	missingChunksInput []serverDomain.Hash
	clearedStaged      bool
	clearStagedErr     error

	mergeState    *domain.MergeState
	mergeStateErr error
	savedMerge    *domain.MergeState
	saveMergeErr  error
	clearedMerge  bool
	clearMergeErr error

	revertState    *domain.RevertState
	revertStateErr error
	savedRevert    *domain.RevertState
	saveRevertErr  error
	clearedRevert  bool
	clearRevertErr error

	storedChunks  map[serverDomain.Hash][]byte
	storeCalls    int
	storeChunkErr error
	loadChunkErr  error
	storeMu       sync.Mutex

	statCache    map[string]domain.StatEntry
	statCacheErr error
	savedStats   map[string]domain.StatEntry
	saveStatsErr error
	lockErr      error
	pins         []string
	pinsErr      error
	pinErr       error
	unpinned     []string
	unpinErr     error
}

func (s *stubLocalRepo) ListPins() ([]string, error) {
	return s.pins, s.pinsErr
}

func (s *stubLocalRepo) PinPaths(paths []string) error {
	if s.pinErr != nil {
		return s.pinErr
	}
	s.pins = append(s.pins, paths...)
	return nil
}

func (s *stubLocalRepo) UnpinPaths(paths []string) error {
	s.unpinned = append(s.unpinned, paths...)
	return s.unpinErr
}

func (s *stubLocalRepo) LockShared() (func(), error) {
	return func() {}, s.lockErr
}

func (s *stubLocalRepo) Init(target string) error {
	s.initTarget = target
	return s.initErr
}

func (s *stubLocalRepo) SaveConfig(cfg domain.Config) error {
	s.config = cfg
	return s.configErr
}

func (s *stubLocalRepo) LoadConfig() (*domain.Config, error) {
	if s.configLoadErr != nil {
		return nil, s.configLoadErr
	}
	if s.loadConfig != nil {
		return s.loadConfig, nil
	}
	cfg := s.config
	return &cfg, nil
}

func (s *stubLocalRepo) SaveTree(root *serverDomain.TreeNode) error {
	s.tree = root
	s.treeSaves++
	if s.treeErr == nil {
		s.syncedTree = nil
	}
	return s.treeErr
}

func (s *stubLocalRepo) SaveSyncedTree(root *serverDomain.TreeNode, commitID string, sparse []string) error {
	s.tree = root
	s.treeSaves++
	if s.treeErr != nil {
		return s.treeErr
	}
	s.syncedTree = nil
	if commitID != "" {
		s.syncedTree = &domain.SyncedTree{CommitID: commitID, Sparse: append([]string{}, sparse...)}
	}
	return nil
}

// ApplyPush records the push and succeeds unless applyPushErr is set, in which
// case the caller is expected to fall back to saving the fetched manifest.
func (s *stubLocalRepo) ApplyPush(in domain.PushApply) error {
	s.appliedPushes = append(s.appliedPushes, in)
	if s.applyPushErr != nil {
		return s.applyPushErr
	}
	s.syncedTree = &domain.SyncedTree{CommitID: in.CommitID, Sparse: []string{}}
	return nil
}

func (s *stubLocalRepo) LoadSyncedTree() (*domain.SyncedTree, error) {
	return s.syncedTree, s.syncedTreeErr
}

func (s *stubLocalRepo) Snapshot() (*domain.Snapshot, error) {
	s.snapshotCalls++
	err := s.snapshotErr
	if s.snapshotErrOn > 0 && s.snapshotCalls != s.snapshotErrOn {
		err = nil
	}
	if s.snapshot != nil {
		return s.snapshot, err
	}
	return &domain.Snapshot{}, err
}

func (s *stubLocalRepo) ListStaged() ([]string, error) {
	return s.staged, s.stagedErr
}

func (s *stubLocalRepo) StageAdd(path string) error {
	s.stageAdd = append(s.stageAdd, path)
	s.staged = append(s.staged, path)
	return s.stageAddErr
}

func (s *stubLocalRepo) StageAddMany(paths []string) error {
	s.stageAdd = append(s.stageAdd, paths...)
	s.staged = append(s.staged, paths...)
	return s.stageAddErr
}

func (s *stubLocalRepo) StageRemove(paths []string) error {
	s.stageRemove = append(s.stageRemove, paths...)
	return s.stageRemoveErr
}

func (s *stubLocalRepo) MissingChunks(hashes []serverDomain.Hash) ([]serverDomain.Hash, error) {
	s.missingChunksInput = hashes
	return s.missingChunks, s.missingChunksErr
}

func (s *stubLocalRepo) ClearStaged() error {
	s.clearedStaged = true
	return s.clearStagedErr
}

func (s *stubLocalRepo) LoadStatCache() (map[string]domain.StatEntry, error) {
	if s.statCacheErr != nil {
		return nil, s.statCacheErr
	}
	if s.statCache == nil {
		return map[string]domain.StatEntry{}, nil
	}
	return s.statCache, nil
}

func (s *stubLocalRepo) SaveStatEntries(entries map[string]domain.StatEntry) error {
	if s.saveStatsErr != nil {
		return s.saveStatsErr
	}
	if s.savedStats == nil {
		s.savedStats = make(map[string]domain.StatEntry)
	}
	if s.statCache == nil {
		s.statCache = make(map[string]domain.StatEntry)
	}
	for path, entry := range entries {
		s.savedStats[path] = entry
		s.statCache[path] = entry
	}
	return nil
}

func (s *stubLocalRepo) LoadMergeState() (*domain.MergeState, error) {
	return s.mergeState, s.mergeStateErr
}

func (s *stubLocalRepo) SaveMergeState(state *domain.MergeState) error {
	s.savedMerge = state
	s.mergeState = state
	return s.saveMergeErr
}

func (s *stubLocalRepo) ClearMergeState() error {
	s.clearedMerge = true
	return s.clearMergeErr
}

func (s *stubLocalRepo) LoadRevertState() (*domain.RevertState, error) {
	return s.revertState, s.revertStateErr
}

func (s *stubLocalRepo) SaveRevertState(state *domain.RevertState) error {
	s.savedRevert = state
	s.revertState = state
	return s.saveRevertErr
}

func (s *stubLocalRepo) ClearRevertState() error {
	s.clearedRevert = true
	return s.clearRevertErr
}

func (s *stubLocalRepo) SaveCommit(commitID, commitHash string) error {
	s.savedCommitID = commitID
	s.savedCommitHash = commitHash
	return s.saveCommitErr
}

func (s *stubLocalRepo) LoadCommit() (*domain.LocalCommit, error) {
	if s.loadCommitErr != nil {
		return nil, s.loadCommitErr
	}
	if s.loadCommit != nil {
		return s.loadCommit, nil
	}
	return &domain.LocalCommit{}, nil
}

func (s *stubLocalRepo) StoreChunks(chunks []*serverDomain.ChunkData) error {
	s.storeMu.Lock()
	defer s.storeMu.Unlock()
	s.storeCalls++
	if s.storeChunkErr != nil {
		return s.storeChunkErr
	}
	if s.storedChunks == nil {
		s.storedChunks = make(map[serverDomain.Hash][]byte)
	}
	for _, c := range chunks {
		s.storedChunks[c.Hash] = c.Data
	}
	return nil
}

func (s *stubLocalRepo) OpenChunk(hash serverDomain.Hash) (io.ReadCloser, error) {
	if s.loadChunkErr != nil {
		return nil, s.loadChunkErr
	}
	s.storeMu.Lock()
	data, ok := s.storedChunks[hash]
	s.storeMu.Unlock()
	if !ok {
		return nil, errors.New("chunk not found in cache")
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

func (s *stubLocalRepo) LoadChunk(hash serverDomain.Hash) ([]byte, error) {
	if s.loadChunkErr != nil {
		return nil, s.loadChunkErr
	}
	s.storeMu.Lock()
	data, ok := s.storedChunks[hash]
	s.storeMu.Unlock()
	if !ok {
		return nil, errors.New("chunk not found")
	}
	return data, nil
}

func TestNewRepo(t *testing.T) {
	auth := NewAuth(nil, nil, nil)
	repo := NewRepo(auth, &stubRepoInterface{}, &stubLocalRepo{})
	require.Equal(t, auth, repo.auth)
}

func TestRepo_Clone_Success(t *testing.T) {
	token := signTestToken(t, "secret")
	storage := &stubSecureStorage{loadResult: &domain.LoginResult{AccessToken: token}}
	auth := NewAuth(nil, storage, nil)
	local := &stubLocalRepo{}
	target := t.TempDir()
	repo := NewRepo(auth, &stubRepoInterface{
		defaultBranch: &serverDomain.Branch{Name: "main"},
		manifest:      &serverDomain.TreeNode{},
	}, local)

	err := repo.Clone(context.Background(), "http://example.com/org/project", "example.com", "org", "project", "main", []string{"/src"}, target)
	require.NoError(t, err)
	require.Equal(t, target, local.initTarget)
	require.Equal(t, domain.Config{Url: "http://example.com/org/project", Branch: "main", Sparse: []string{"src"}}, local.config)
	require.NotNil(t, local.tree)
}

func TestRepo_Clone_PinsHeadCommit(t *testing.T) {
	token := signTestToken(t, "secret")
	storage := &stubSecureStorage{loadResult: &domain.LoginResult{AccessToken: token}}
	auth := NewAuth(nil, storage, nil)
	local := &stubLocalRepo{}
	head := snow.ID(7)
	repo := NewRepo(auth, &stubRepoInterface{
		branch:   &serverDomain.Branch{Name: "main", CommitID: &head},
		manifest: &serverDomain.TreeNode{},
	}, local)

	err := repo.Clone(context.Background(), "http://example.com/org/project", "example.com", "org", "project", "main", nil, t.TempDir())
	require.NoError(t, err)
	require.Equal(t, "main", local.config.Branch)
	require.Equal(t, head.Base36(), local.savedCommitID, "clone must pin the branch head commit locally")
	require.Empty(t, local.savedCommitHash)
}

func TestRepo_Clone_Success_DefaultBranch(t *testing.T) {
	token := signTestToken(t, "secret")
	storage := &stubSecureStorage{loadResult: &domain.LoginResult{AccessToken: token}}
	auth := NewAuth(nil, storage, nil)
	local := &stubLocalRepo{}
	remote := &stubRepoInterface{
		defaultBranch: &serverDomain.Branch{Name: "dev"},
		manifest:      &serverDomain.TreeNode{},
	}
	repo := NewRepo(auth, remote, local)

	err := repo.Clone(context.Background(), "http://example.com/org/project", "example.com", "org", "project", "", []string{"/src"}, t.TempDir())
	require.NoError(t, err)
	require.Equal(t, domain.Config{Url: "http://example.com/org/project", Branch: "dev", Sparse: []string{"src"}}, local.config)
	require.Empty(t, remote.branchName, "an empty branch must resolve through GetDefaultBranch")
}

func TestRepo_Clone_Success_NeedLogin(t *testing.T) {
	token := signTestToken(t, "secret")
	storage := &stubSecureStorage{loadErr: errors.New("not found")}
	input := &stubUserInput{username: "apin", password: "secret"}
	executor := &stubLoginExecutor{usernameResult: &domain.LoginResult{
		AccessToken: token,
		Host:        "example.com",
	}}
	auth := NewAuth(executor, storage, input)
	repo := NewRepo(auth, &stubRepoInterface{
		defaultBranch: &serverDomain.Branch{Name: "main"},
		manifest:      &serverDomain.TreeNode{},
	}, &stubLocalRepo{})

	err := repo.Clone(context.Background(), "http://example.com/org/project", "example.com", "org", "project", "main", []string{"/src"}, t.TempDir())
	require.NoError(t, err)
	require.Equal(t, "apin", executor.lastUsername)
	require.Equal(t, "secret", executor.lastPassword)
}

func TestRepo_Clone_Error_PromptFailed(t *testing.T) {
	wantErr := errors.New("prompt interrupted")
	storage := &stubSecureStorage{loadErr: errors.New("not found")}
	input := &stubUserInput{err: wantErr}
	auth := NewAuth(nil, storage, input)
	repo := NewRepo(auth, &stubRepoInterface{}, &stubLocalRepo{})

	err := repo.Clone(context.Background(), "http://example.com/org/project", "example.com", "org", "project", "main", []string{"/src"}, t.TempDir())
	require.ErrorIs(t, err, wantErr)
}

func TestRepo_Clone_Error_LoginFailed(t *testing.T) {
	wantErr := errors.New("login failed")
	storage := &stubSecureStorage{loadErr: errors.New("not found")}
	input := &stubUserInput{username: "apin", password: "secret"}
	executor := &stubLoginExecutor{usernameErr: wantErr}
	auth := NewAuth(executor, storage, input)
	repo := NewRepo(auth, &stubRepoInterface{}, &stubLocalRepo{})

	err := repo.Clone(context.Background(), "http://example.com/org/project", "example.com", "org", "project", "main", []string{"/src"}, t.TempDir())
	require.ErrorIs(t, err, wantErr)
}

func TestRepo_Clone_MalformedToken(t *testing.T) {
	storage := &stubSecureStorage{loadResult: &domain.LoginResult{AccessToken: "not-a-jwt"}}
	input := &stubUserInput{username: "apin", password: "secret"}
	executor := &stubLoginExecutor{usernameResult: &domain.LoginResult{
		AccessToken: "fresh-token",
		Host:        "example.com",
	}}
	auth := NewAuth(executor, storage, input)
	repo := NewRepo(auth, &stubRepoInterface{
		defaultBranch: &serverDomain.Branch{Name: "main"},
		manifest:      &serverDomain.TreeNode{},
	}, &stubLocalRepo{})

	err := repo.Clone(context.Background(), "http://example.com/org/project", "example.com", "org", "project", "main", []string{"/src"}, t.TempDir())
	require.NoError(t, err)
	require.Equal(t, "apin", executor.lastUsername)
	require.Equal(t, "secret", executor.lastPassword)
}

func TestRepo_Clone_EmptyRepo(t *testing.T) {
	token := signTestToken(t, "secret")
	storage := &stubSecureStorage{loadResult: &domain.LoginResult{AccessToken: token}}
	auth := NewAuth(nil, storage, nil)
	local := &stubLocalRepo{}
	repo := NewRepo(auth, &stubRepoInterface{
		defaultBranch: &serverDomain.Branch{Name: "main"},
		manifest:      nil,
	}, local)

	err := repo.Clone(context.Background(), "http://example.com/org/project", "example.com", "org", "project", "main", []string{"/src"}, t.TempDir())
	require.NoError(t, err)
	require.Equal(t, domain.Config{Url: "http://example.com/org/project", Branch: "main", Sparse: []string{"src"}}, local.config)
	require.Nil(t, local.tree)
}

func TestRepo_Clone_Error_GetDefaultBranchFailed(t *testing.T) {
	wantErr := errors.New("get default branch failed")
	token := signTestToken(t, "secret")
	storage := &stubSecureStorage{loadResult: &domain.LoginResult{AccessToken: token}}
	auth := NewAuth(nil, storage, nil)
	repo := NewRepo(auth, &stubRepoInterface{defaultErr: wantErr}, &stubLocalRepo{})

	err := repo.Clone(context.Background(), "http://example.com/org/project", "example.com", "org", "project", "", []string{"/src"}, t.TempDir())
	require.ErrorIs(t, err, wantErr)
}

func TestRepo_Clone_Error_GetManifestFailed(t *testing.T) {
	wantErr := errors.New("get manifest failed")
	token := signTestToken(t, "secret")
	storage := &stubSecureStorage{loadResult: &domain.LoginResult{AccessToken: token}}
	auth := NewAuth(nil, storage, nil)
	repo := NewRepo(auth, &stubRepoInterface{
		defaultBranch: &serverDomain.Branch{Name: "main"},
		manifestErr:   wantErr,
	}, &stubLocalRepo{})

	err := repo.Clone(context.Background(), "http://example.com/org/project", "example.com", "org", "project", "main", []string{"/src"}, t.TempDir())
	require.ErrorIs(t, err, wantErr)
}

func TestRepo_Clone_Error_LocalInitFailed(t *testing.T) {
	wantErr := errors.New("init failed")
	token := signTestToken(t, "secret")
	storage := &stubSecureStorage{loadResult: &domain.LoginResult{AccessToken: token}}
	auth := NewAuth(nil, storage, nil)
	repo := NewRepo(auth, &stubRepoInterface{
		manifest: &serverDomain.TreeNode{},
	}, &stubLocalRepo{initErr: wantErr})

	err := repo.Clone(context.Background(), "http://example.com/org/project", "example.com", "org", "project", "main", []string{"/src"}, t.TempDir())
	require.ErrorIs(t, err, wantErr)
}

func TestRepo_Clone_Error_SaveConfigFailed(t *testing.T) {
	wantErr := errors.New("save config failed")
	token := signTestToken(t, "secret")
	storage := &stubSecureStorage{loadResult: &domain.LoginResult{AccessToken: token}}
	auth := NewAuth(nil, storage, nil)
	repo := NewRepo(auth, &stubRepoInterface{
		manifest: &serverDomain.TreeNode{},
	}, &stubLocalRepo{configErr: wantErr})

	err := repo.Clone(context.Background(), "http://example.com/org/project", "example.com", "org", "project", "main", []string{"/src"}, t.TempDir())
	require.ErrorIs(t, err, wantErr)
}

func TestRepo_Clone_Error_TargetNotEmpty(t *testing.T) {
	token := signTestToken(t, "secret")
	storage := &stubSecureStorage{loadResult: &domain.LoginResult{AccessToken: token}}
	auth := NewAuth(nil, storage, nil)
	repo := NewRepo(auth, &stubRepoInterface{
		defaultBranch: &serverDomain.Branch{Name: "main"},
		manifest:      &serverDomain.TreeNode{},
	}, &stubLocalRepo{})

	target := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(target, "existing.txt"), []byte("x"), 0o644))

	err := repo.Clone(context.Background(), "http://example.com/org/project", "example.com", "org", "project", "main", []string{"/src"}, target)
	require.Error(t, err)
	require.Contains(t, err.Error(), "not empty")
}

func TestRepo_Clone_Error_TargetIsFile(t *testing.T) {
	token := signTestToken(t, "secret")
	storage := &stubSecureStorage{loadResult: &domain.LoginResult{AccessToken: token}}
	auth := NewAuth(nil, storage, nil)
	repo := NewRepo(auth, &stubRepoInterface{
		defaultBranch: &serverDomain.Branch{Name: "main"},
		manifest:      &serverDomain.TreeNode{},
	}, &stubLocalRepo{})

	target := filepath.Join(t.TempDir(), "file.txt")
	require.NoError(t, os.WriteFile(target, []byte("x"), 0o644))

	err := repo.Clone(context.Background(), "http://example.com/org/project", "example.com", "org", "project", "main", []string{"/src"}, target)
	require.Error(t, err)
	require.Contains(t, err.Error(), "not a directory")
}

func TestRepo_Clone_Error_SaveTreeFailed(t *testing.T) {
	wantErr := errors.New("save tree failed")
	token := signTestToken(t, "secret")
	storage := &stubSecureStorage{loadResult: &domain.LoginResult{AccessToken: token}}
	auth := NewAuth(nil, storage, nil)
	repo := NewRepo(auth, &stubRepoInterface{
		manifest: &serverDomain.TreeNode{},
	}, &stubLocalRepo{treeErr: wantErr})

	err := repo.Clone(context.Background(), "http://example.com/org/project", "example.com", "org", "project", "main", []string{"/src"}, t.TempDir())
	require.ErrorIs(t, err, wantErr)
}

func TestRepo_Clone_MaterializesWorkingCopy(t *testing.T) {
	content := "real file bytes"
	chunked, err := chunker.ChunkAll([]byte(content))
	require.NoError(t, err)
	chunkHash := chunked[0].Hash
	fileHash := chunker.FileHash([]serverDomain.Hash{chunkHash})

	manifest := &serverDomain.TreeNode{
		Name: "root",
		FileChildren: []*serverDomain.File{{
			Name:      "hello.txt",
			Mode:      2,
			SizeBytes: int64(len(content)),
			Hash:      fileHash,
			Chunks:    []serverDomain.Chunk{{Hash: chunkHash, SizeBytes: int64(len(content))}},
		}},
	}
	token := signTestToken(t, "secret")
	storage := &stubSecureStorage{loadResult: &domain.LoginResult{AccessToken: token}}
	auth := NewAuth(nil, storage, nil)
	local := &stubLocalRepo{missingChunks: []serverDomain.Hash{chunkHash}}
	target := t.TempDir()
	repo := NewRepo(auth, &stubRepoInterface{
		defaultBranch: &serverDomain.Branch{Name: "main"},
		manifest:      manifest,
		download:      map[serverDomain.Hash][]byte{chunkHash: []byte(content)},
	}, local)

	require.NoError(t, repo.Clone(context.Background(), "http://example.com/org/project", "example.com", "org", "project", "main", nil, target))

	data, err := os.ReadFile(filepath.Join(target, "hello.txt"))
	require.NoError(t, err)
	require.Equal(t, content, string(data), "clone must download the real file content into the working copy")
	require.NotContains(t, local.storedChunks, chunkHash, "raw unpinned content is written straight into the working file")
	require.NotNil(t, local.tree)
}

func TestRepo_Clone_NestedFilesMaterialized(t *testing.T) {
	content := "nested"
	chunked, err := chunker.ChunkAll([]byte(content))
	require.NoError(t, err)
	chunkHash := chunked[0].Hash

	manifest := &serverDomain.TreeNode{
		Name: "root",
		TreeChildren: []*serverDomain.TreeNode{{
			Name: "assets",
			FileChildren: []*serverDomain.File{{
				Name:      "logo.png",
				Mode:      2,
				SizeBytes: int64(len(content)),
				Chunks:    []serverDomain.Chunk{{Hash: chunkHash, SizeBytes: int64(len(content))}},
			}},
		}},
	}
	token := signTestToken(t, "secret")
	storage := &stubSecureStorage{loadResult: &domain.LoginResult{AccessToken: token}}
	auth := NewAuth(nil, storage, nil)
	local := &stubLocalRepo{missingChunks: []serverDomain.Hash{chunkHash}}
	repo := NewRepo(auth, &stubRepoInterface{
		defaultBranch: &serverDomain.Branch{Name: "main"},
		manifest:      manifest,
		download:      map[serverDomain.Hash][]byte{chunkHash: []byte(content)},
	}, local)

	target := t.TempDir()
	require.NoError(t, repo.Clone(context.Background(), "http://example.com/org/project", "example.com", "org", "project", "main", nil, target))

	data, err := os.ReadFile(filepath.Join(target, "assets", "logo.png"))
	require.NoError(t, err)
	require.Equal(t, content, string(data), "nested files must be flattened into their directory path")
}

func TestRepo_Clone_SparseMaterializesSubdir(t *testing.T) {
	fileHash := chunker.FileHash(nil)
	token := signTestToken(t, "secret")
	storage := &stubSecureStorage{loadResult: &domain.LoginResult{AccessToken: token}}
	auth := NewAuth(nil, storage, nil)
	local := &stubLocalRepo{}
	clientStub := &stubRepoInterface{
		defaultBranch: &serverDomain.Branch{Name: "main"},
		manifest: &serverDomain.TreeNode{
			Name: "root",
			TreeChildren: []*serverDomain.TreeNode{{
				Name:         "src",
				FileChildren: []*serverDomain.File{{Name: "main.go", Mode: 2, Hash: fileHash}},
			}},
		},
	}
	repo := NewRepo(auth, clientStub, local)
	target := t.TempDir()

	require.NoError(t, repo.Clone(context.Background(), "http://example.com/org/project/src", "example.com", "org", "project", "main", []string{"/src"}, target))

	require.Equal(t, []string{"src"}, clientStub.manifestPaths, "the sparse prefixes must reach the manifest request")
	require.Equal(t, []string{"src"}, local.config.Sparse)
	_, err := os.Stat(filepath.Join(target, "src", "main.go"))
	require.NoError(t, err, "sparse clones materialize the requested subtree at its repo-relative path")
	require.NotNil(t, local.tree)
}

func TestRepo_Clone_Error_DownloadFails(t *testing.T) {
	content := "bytes"
	chunked, err := chunker.ChunkAll([]byte(content))
	require.NoError(t, err)
	chunkHash := chunked[0].Hash
	manifest := &serverDomain.TreeNode{
		Name: "root",
		FileChildren: []*serverDomain.File{{
			Name:      "a.txt",
			Mode:      2,
			SizeBytes: int64(len(content)),
			Chunks:    []serverDomain.Chunk{{Hash: chunkHash, SizeBytes: int64(len(content))}},
		}},
	}
	wantErr := errors.New("download failed")
	token := signTestToken(t, "secret")
	storage := &stubSecureStorage{loadResult: &domain.LoginResult{AccessToken: token}}
	auth := NewAuth(nil, storage, nil)
	repo := NewRepo(auth, &stubRepoInterface{
		defaultBranch: &serverDomain.Branch{Name: "main"},
		manifest:      manifest,
		downloadErr:   wantErr,
	}, &stubLocalRepo{missingChunks: []serverDomain.Hash{chunkHash}})

	err = repo.Clone(context.Background(), "http://example.com/org/project", "example.com", "org", "project", "main", nil, t.TempDir())
	require.ErrorIs(t, err, wantErr)
}

func TestRepo_Clone_Error_ChunkHashMismatch(t *testing.T) {
	content := "bytes"
	chunked, err := chunker.ChunkAll([]byte(content))
	require.NoError(t, err)
	chunkHash := chunked[0].Hash
	manifest := &serverDomain.TreeNode{
		Name: "root",
		FileChildren: []*serverDomain.File{{
			Name:      "a.txt",
			Mode:      2,
			SizeBytes: int64(len(content)),
			Chunks:    []serverDomain.Chunk{{Hash: chunkHash, SizeBytes: int64(len(content))}},
		}},
	}
	token := signTestToken(t, "secret")
	storage := &stubSecureStorage{loadResult: &domain.LoginResult{AccessToken: token}}
	auth := NewAuth(nil, storage, nil)
	repo := NewRepo(auth, &stubRepoInterface{
		defaultBranch: &serverDomain.Branch{Name: "main"},
		manifest:      manifest,
		download:      map[serverDomain.Hash][]byte{chunkHash: []byte("corrupted")},
	}, &stubLocalRepo{missingChunks: []serverDomain.Hash{chunkHash}})

	err = repo.Clone(context.Background(), "http://example.com/org/project", "example.com", "org", "project", "main", nil, t.TempDir())
	require.Error(t, err)
	require.Contains(t, err.Error(), "hash mismatch")
}

func TestRepo_ListBranches_Success(t *testing.T) {
	token := signTestToken(t, "secret")
	storage := &stubSecureStorage{loadResult: &domain.LoginResult{AccessToken: token}}
	auth := NewAuth(nil, storage, nil)
	stub := &stubRepoInterface{listBranches: []*serverDomain.Branch{
		{Name: "main", IsDefault: true},
		{Name: "dev"},
	}}
	repo := NewRepo(auth, stub, &stubLocalRepo{})

	got, err := repo.ListBranches(context.Background(), "example.com", "org", "project")
	require.NoError(t, err)
	require.Len(t, got, 2)
	require.Equal(t, "main", got[0].Name)
	require.True(t, got[0].IsDefault)
	require.Equal(t, "dev", got[1].Name)
}

func TestRepo_ListBranches_LoginFailed(t *testing.T) {
	wantErr := errors.New("login failed")
	storage := &stubSecureStorage{loadErr: errors.New("not found")}
	input := &stubUserInput{username: "apin", password: "secret"}
	executor := &stubLoginExecutor{usernameErr: wantErr}
	auth := NewAuth(executor, storage, input)
	repo := NewRepo(auth, &stubRepoInterface{}, &stubLocalRepo{})

	_, err := repo.ListBranches(context.Background(), "example.com", "org", "project")
	require.ErrorIs(t, err, wantErr)
}

func TestRepo_ListBranches_ServerError(t *testing.T) {
	wantErr := errors.New("list failed")
	token := signTestToken(t, "secret")
	storage := &stubSecureStorage{loadResult: &domain.LoginResult{AccessToken: token}}
	auth := NewAuth(nil, storage, nil)
	repo := NewRepo(auth, &stubRepoInterface{listErr: wantErr}, &stubLocalRepo{})

	_, err := repo.ListBranches(context.Background(), "example.com", "org", "project")
	require.ErrorIs(t, err, wantErr)
}

func TestRepo_CreateBranch_Success(t *testing.T) {
	token := signTestToken(t, "secret")
	storage := &stubSecureStorage{loadResult: &domain.LoginResult{AccessToken: token}}
	auth := NewAuth(nil, storage, nil)
	local := &stubLocalRepo{loadConfig: &domain.Config{Url: "http://example.com/org/project", Branch: "main"}}
	stub := &stubRepoInterface{createdBranch: &serverDomain.Branch{Name: "feature"}}
	repo := NewRepo(auth, stub, local)
	root := t.TempDir()

	created, err := repo.CreateBranch(context.Background(), root, "example.com", "org", "project", "feature")
	require.NoError(t, err)
	require.Equal(t, "feature", created.Name)
	require.Equal(t, "feature", stub.created)
	require.Equal(t, "main", stub.createdFrom, "must fork from the current local branch")
	require.Empty(t, stub.createdFromID, "no pinned commit on record yet")
	require.Empty(t, stub.createdFromHash, "no pinned commit on record yet")
	require.Equal(t, root, local.initTarget)
	require.Equal(t, domain.Config{Url: "http://example.com/org/project", Branch: "feature"}, local.config)
}

func TestRepo_CreateBranch_FromPinnedCommit(t *testing.T) {
	token := signTestToken(t, "secret")
	storage := &stubSecureStorage{loadResult: &domain.LoginResult{AccessToken: token}}
	auth := NewAuth(nil, storage, nil)
	local := &stubLocalRepo{
		loadConfig: &domain.Config{Url: "http://example.com/org/project", Branch: "main"},
		loadCommit: &domain.LocalCommit{CommitID: "abc123", CommitHash: "beef"},
	}
	stub := &stubRepoInterface{createdBranch: &serverDomain.Branch{Name: "feature"}}
	repo := NewRepo(auth, stub, local)

	created, err := repo.CreateBranch(context.Background(), t.TempDir(), "example.com", "org", "project", "feature")
	require.NoError(t, err)
	require.Equal(t, "feature", created.Name)
	require.Equal(t, "main", stub.createdFrom, "branch name must still be sent as the fallback source")
	require.Equal(t, "abc123", stub.createdFromID, "the pinned commit id must accompany the branch name")
	require.Equal(t, "beef", stub.createdFromHash, "the pinned commit hash must accompany the branch name")
}

func TestRepo_CreateBranch_LoadCommitFailed(t *testing.T) {
	wantErr := errors.New("meta unreadable")
	token := signTestToken(t, "secret")
	storage := &stubSecureStorage{loadResult: &domain.LoginResult{AccessToken: token}}
	auth := NewAuth(nil, storage, nil)
	stub := &stubRepoInterface{}
	repo := NewRepo(auth, stub, &stubLocalRepo{
		loadConfig:    &domain.Config{Url: "http://example.com/org/project", Branch: "main"},
		loadCommitErr: wantErr,
	})

	_, err := repo.CreateBranch(context.Background(), t.TempDir(), "example.com", "org", "project", "feature")
	require.ErrorIs(t, err, wantErr)
	require.Empty(t, stub.created, "create must not run without knowing the fork source")
}

func TestRepo_CreateBranch_EmptyName(t *testing.T) {
	token := signTestToken(t, "secret")
	storage := &stubSecureStorage{loadResult: &domain.LoginResult{AccessToken: token}}
	auth := NewAuth(nil, storage, nil)
	repo := NewRepo(auth, &stubRepoInterface{}, &stubLocalRepo{})

	_, err := repo.CreateBranch(context.Background(), t.TempDir(), "example.com", "org", "project", "  ")
	require.Error(t, err)

	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 400, domErr.Code)
	require.Equal(t, "branch name is required", domErr.Message)
}

func TestRepo_CreateBranch_LoginFailed(t *testing.T) {
	wantErr := errors.New("login failed")
	storage := &stubSecureStorage{loadErr: errors.New("not found")}
	input := &stubUserInput{username: "apin", password: "secret"}
	executor := &stubLoginExecutor{usernameErr: wantErr}
	auth := NewAuth(executor, storage, input)
	repo := NewRepo(auth, &stubRepoInterface{}, &stubLocalRepo{})

	_, err := repo.CreateBranch(context.Background(), t.TempDir(), "example.com", "org", "project", "feature")
	require.ErrorIs(t, err, wantErr)
}

func TestRepo_CreateBranch_InitFailed(t *testing.T) {
	wantErr := errors.New("init failed")
	token := signTestToken(t, "secret")
	storage := &stubSecureStorage{loadResult: &domain.LoginResult{AccessToken: token}}
	auth := NewAuth(nil, storage, nil)
	repo := NewRepo(auth, &stubRepoInterface{}, &stubLocalRepo{initErr: wantErr})

	_, err := repo.CreateBranch(context.Background(), t.TempDir(), "example.com", "org", "project", "feature")
	require.ErrorIs(t, err, wantErr)
}

func TestRepo_CreateBranch_LoadConfigFailed(t *testing.T) {
	wantErr := errors.New("config missing")
	token := signTestToken(t, "secret")
	storage := &stubSecureStorage{loadResult: &domain.LoginResult{AccessToken: token}}
	auth := NewAuth(nil, storage, nil)
	stub := &stubRepoInterface{}
	repo := NewRepo(auth, stub, &stubLocalRepo{configLoadErr: wantErr})

	_, err := repo.CreateBranch(context.Background(), t.TempDir(), "example.com", "org", "project", "feature")
	require.ErrorIs(t, err, wantErr)
	require.Empty(t, stub.created, "create must not be called when config can't be loaded")
}

func TestRepo_CreateBranch_ServerError(t *testing.T) {
	wantErr := domain.NewUserError(`branch "denied" already exists`)
	token := signTestToken(t, "secret")
	storage := &stubSecureStorage{loadResult: &domain.LoginResult{AccessToken: token}}
	auth := NewAuth(nil, storage, nil)
	local := &stubLocalRepo{loadConfig: &domain.Config{Url: "http://example.com/org/project", Branch: "main"}}
	repo := NewRepo(auth, &stubRepoInterface{createErr: wantErr}, local)

	_, err := repo.CreateBranch(context.Background(), t.TempDir(), "example.com", "org", "project", "denied")
	require.ErrorIs(t, err, wantErr)
	require.Empty(t, local.config, "config must not be switched when creation fails on the server")
}

func TestRepo_CreateBranch_SaveConfigFailed(t *testing.T) {
	wantErr := errors.New("save config failed")
	token := signTestToken(t, "secret")
	storage := &stubSecureStorage{loadResult: &domain.LoginResult{AccessToken: token}}
	auth := NewAuth(nil, storage, nil)
	local := &stubLocalRepo{
		loadConfig: &domain.Config{Url: "http://example.com/org/project", Branch: "main"},
		configErr:  wantErr,
	}
	stub := &stubRepoInterface{createdBranch: &serverDomain.Branch{Name: "feature"}}
	repo := NewRepo(auth, stub, local)

	_, err := repo.CreateBranch(context.Background(), t.TempDir(), "example.com", "org", "project", "feature")
	require.ErrorIs(t, err, wantErr)
	require.Equal(t, "feature", stub.created, "server creation must have happened before the local switch")
}

func TestRepo_DeleteBranch_Success(t *testing.T) {
	token := signTestToken(t, "secret")
	storage := &stubSecureStorage{loadResult: &domain.LoginResult{AccessToken: token}}
	auth := NewAuth(nil, storage, nil)
	local := &stubLocalRepo{loadConfig: &domain.Config{Url: "http://example.com/org/project", Branch: "main"}}
	stub := &stubRepoInterface{}
	repo := NewRepo(auth, stub, local)
	root := t.TempDir()

	require.NoError(t, repo.DeleteBranch(context.Background(), root, "example.com", "org", "project", "feature"))
	require.Equal(t, "feature", stub.deletedBranch)
	require.Equal(t, root, local.initTarget)
}

func TestRepo_DeleteBranch_CurrentBranch(t *testing.T) {
	token := signTestToken(t, "secret")
	storage := &stubSecureStorage{loadResult: &domain.LoginResult{AccessToken: token}}
	auth := NewAuth(nil, storage, nil)
	local := &stubLocalRepo{loadConfig: &domain.Config{Url: "http://example.com/org/project", Branch: "main"}}
	stub := &stubRepoInterface{}
	repo := NewRepo(auth, stub, local)

	err := repo.DeleteBranch(context.Background(), t.TempDir(), "example.com", "org", "project", "main")
	require.Error(t, err)

	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 400, domErr.Code)
	require.Contains(t, domErr.Message, "current branch")
	require.Empty(t, stub.deletedBranch, "the server must not be asked to delete the checked-out branch")
}

func TestRepo_DeleteBranch_EmptyName(t *testing.T) {
	token := signTestToken(t, "secret")
	storage := &stubSecureStorage{loadResult: &domain.LoginResult{AccessToken: token}}
	auth := NewAuth(nil, storage, nil)
	repo := NewRepo(auth, &stubRepoInterface{}, &stubLocalRepo{})

	err := repo.DeleteBranch(context.Background(), t.TempDir(), "example.com", "org", "project", "  ")
	require.Error(t, err)

	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 400, domErr.Code)
	require.Equal(t, "branch name is required", domErr.Message)
}

func TestRepo_DeleteBranch_ServerError(t *testing.T) {
	wantErr := domain.NewUserError("protected branch")
	token := signTestToken(t, "secret")
	storage := &stubSecureStorage{loadResult: &domain.LoginResult{AccessToken: token}}
	auth := NewAuth(nil, storage, nil)
	local := &stubLocalRepo{loadConfig: &domain.Config{Url: "http://example.com/org/project", Branch: "main"}}
	stub := &stubRepoInterface{deleteErr: wantErr}
	repo := NewRepo(auth, stub, local)

	err := repo.DeleteBranch(context.Background(), t.TempDir(), "example.com", "org", "project", "feature")
	require.ErrorIs(t, err, wantErr)
	require.Equal(t, "feature", stub.deletedBranch)
}

func TestRepo_DeleteBranch_LoginFailed(t *testing.T) {
	wantErr := errors.New("login failed")
	storage := &stubSecureStorage{loadErr: errors.New("not found")}
	input := &stubUserInput{username: "apin", password: "secret"}
	executor := &stubLoginExecutor{usernameErr: wantErr}
	auth := NewAuth(executor, storage, input)
	repo := NewRepo(auth, &stubRepoInterface{}, &stubLocalRepo{})

	err := repo.DeleteBranch(context.Background(), t.TempDir(), "example.com", "org", "project", "feature")
	require.ErrorIs(t, err, wantErr)
}

func TestRepo_DeleteBranch_InitFailed(t *testing.T) {
	wantErr := errors.New("init failed")
	token := signTestToken(t, "secret")
	storage := &stubSecureStorage{loadResult: &domain.LoginResult{AccessToken: token}}
	auth := NewAuth(nil, storage, nil)
	repo := NewRepo(auth, &stubRepoInterface{}, &stubLocalRepo{initErr: wantErr})

	err := repo.DeleteBranch(context.Background(), t.TempDir(), "example.com", "org", "project", "feature")
	require.ErrorIs(t, err, wantErr)
}

func TestRepo_DeleteBranch_LoadConfigFailed(t *testing.T) {
	wantErr := errors.New("config missing")
	token := signTestToken(t, "secret")
	storage := &stubSecureStorage{loadResult: &domain.LoginResult{AccessToken: token}}
	auth := NewAuth(nil, storage, nil)
	stub := &stubRepoInterface{}
	repo := NewRepo(auth, stub, &stubLocalRepo{configLoadErr: wantErr})

	err := repo.DeleteBranch(context.Background(), t.TempDir(), "example.com", "org", "project", "feature")
	require.ErrorIs(t, err, wantErr)
	require.Empty(t, stub.deletedBranch, "delete must not be called when config can't be loaded")
}

func commitLogStub(entries []*serverDomain.CommitLogEntry) *stubRepoInterface {
	return &stubRepoInterface{
		commitLogFn: func(_ context.Context, _, _, _ string, _ *snow.ID, _ int) ([]*serverDomain.CommitLogEntry, error) {
			return entries, nil
		},
	}
}

func TestRepo_Log_LoginFailed(t *testing.T) {
	wantErr := errors.New("login failed")
	storage := &stubSecureStorage{loadErr: errors.New("not found")}
	input := &stubUserInput{username: "apin", password: "secret"}
	executor := &stubLoginExecutor{usernameErr: wantErr}
	auth := NewAuth(executor, storage, input)
	repo := NewRepo(auth, &stubRepoInterface{}, &stubLocalRepo{})

	_, err := repo.Log(context.Background(), "example.com", "org", "project", "main")
	require.ErrorIs(t, err, wantErr)
}

func TestRepo_Log_SinglePage(t *testing.T) {
	token := signTestToken(t, "secret")
	storage := &stubSecureStorage{loadResult: &domain.LoginResult{AccessToken: token}}
	auth := NewAuth(nil, storage, nil)
	entries := []*serverDomain.CommitLogEntry{
		{Commit: serverDomain.Commit{ID: 1, Message: "one"}},
		{Commit: serverDomain.Commit{ID: 2, Message: "two"}},
	}
	repo := NewRepo(auth, commitLogStub(entries), &stubLocalRepo{})

	got, err := repo.Log(context.Background(), "example.com", "org", "project", "main")
	require.NoError(t, err)
	require.Len(t, got, 2)
	require.Equal(t, snow.ID(1), got[0].ID)
	require.Equal(t, "two", got[1].Message)
}

func TestRepo_Log_WithStart(t *testing.T) {
	token := signTestToken(t, "secret")
	storage := &stubSecureStorage{loadResult: &domain.LoginResult{AccessToken: token}}
	auth := NewAuth(nil, storage, nil)
	stub := &stubRepoInterface{
		commitLogFn: func(_ context.Context, _, _, _ string, startCommitID *snow.ID, _ int) ([]*serverDomain.CommitLogEntry, error) {
			require.NotNil(t, startCommitID, "the pinned start must be sent on the first page")
			require.Equal(t, snow.ID(42), *startCommitID)
			return []*serverDomain.CommitLogEntry{{Commit: serverDomain.Commit{ID: snow.ID(42), Message: "pinned"}}}, nil
		},
	}
	repo := NewRepo(auth, stub, &stubLocalRepo{})

	got, err := repo.Log(context.Background(), "example.com", "org", "project", "main", WithCommitLogStart(snow.ID(42)))
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, snow.ID(42), got[0].ID)
}

// chainServer serves a linear history of n commits (ids n..1, each one's
// first parent the id below it) like the server's CommitLog walk, and records
// every request's start and limit.
type chainServer struct {
	n      int
	starts []*snow.ID
	limits []int
}

func (c *chainServer) stub() *stubRepoInterface {
	return &stubRepoInterface{
		commitLogFn: func(_ context.Context, _, _, _ string, start *snow.ID, limit int) ([]*serverDomain.CommitLogEntry, error) {
			c.starts = append(c.starts, start)
			c.limits = append(c.limits, limit)
			top := c.n
			if start != nil {
				top = int(*start)
			}
			var out []*serverDomain.CommitLogEntry
			for id := top; id >= 1 && len(out) < limit; id-- {
				e := &serverDomain.CommitLogEntry{Commit: serverDomain.Commit{ID: snow.ID(id)}}
				if id > 1 {
					p := snow.ID(id - 1)
					e.Parent1ID = &p
				}
				out = append(out, e)
			}
			return out, nil
		},
	}
}

func loggedInAuth(t *testing.T) *Auth {
	t.Helper()
	token := signTestToken(t, "secret")
	return NewAuth(nil, &stubSecureStorage{loadResult: &domain.LoginResult{AccessToken: token}}, nil)
}

func TestRepo_Log_Paginates(t *testing.T) {
	srv := &chainServer{n: 2*commitLogPageSize + 7}
	repo := NewRepo(loggedInAuth(t), srv.stub(), &stubLocalRepo{})

	got, err := repo.Log(context.Background(), "example.com", "org", "project", "main")
	require.NoError(t, err)
	require.Len(t, got, srv.n)
	for i, e := range got {
		require.Equal(t, snow.ID(srv.n-i), e.ID, "pages must not overlap or skip")
	}
	require.Equal(t, []int{commitLogPageSize, commitLogPageSize, commitLogPageSize}, srv.limits)
	require.Nil(t, srv.starts[0])
	require.Equal(t, snow.ID(srv.n-commitLogPageSize), *srv.starts[1], "the next page starts at the first parent of the last commit")
}

func TestRepo_Log_StopsAtRootWithoutExtraRequest(t *testing.T) {
	srv := &chainServer{n: commitLogPageSize}
	repo := NewRepo(loggedInAuth(t), srv.stub(), &stubLocalRepo{})

	got, err := repo.Log(context.Background(), "example.com", "org", "project", "main")
	require.NoError(t, err)
	require.Len(t, got, commitLogPageSize)
	require.Len(t, srv.limits, 1, "a page ending at the root commit ends the walk")
}

func TestRepo_Log_ServerError(t *testing.T) {
	wantErr := errors.New("log failed")
	token := signTestToken(t, "secret")
	storage := &stubSecureStorage{loadResult: &domain.LoginResult{AccessToken: token}}
	auth := NewAuth(nil, storage, nil)
	stub := &stubRepoInterface{
		commitLogFn: func(_ context.Context, _, _, _ string, _ *snow.ID, _ int) ([]*serverDomain.CommitLogEntry, error) {
			return nil, wantErr
		},
	}
	repo := NewRepo(auth, stub, &stubLocalRepo{})

	_, err := repo.Log(context.Background(), "example.com", "org", "project", "main")
	require.ErrorIs(t, err, wantErr)
}

func TestRepo_Log_WithMaxCap(t *testing.T) {
	srv := &chainServer{n: 5000}
	repo := NewRepo(loggedInAuth(t), srv.stub(), &stubLocalRepo{})

	got, err := repo.Log(context.Background(), "example.com", "org", "project", "main", WithCommitLogMax(10))
	require.NoError(t, err)
	require.Len(t, got, 10)
	require.Equal(t, []int{10}, srv.limits, "a capped log asks for only what it shows")
}

func TestRepo_Log_MaxAcrossPages(t *testing.T) {
	srv := &chainServer{n: 5000}
	repo := NewRepo(loggedInAuth(t), srv.stub(), &stubLocalRepo{})

	got, err := repo.Log(context.Background(), "example.com", "org", "project", "main", WithCommitLogMax(commitLogPageSize+20))
	require.NoError(t, err)
	require.Len(t, got, commitLogPageSize+20)
	require.Equal(t, []int{commitLogPageSize, 20}, srv.limits)
}

func TestRepo_OpenLog_LoginFailed(t *testing.T) {
	wantErr := errors.New("login failed")
	auth := NewAuth(&stubLoginExecutor{usernameErr: wantErr}, &stubSecureStorage{loadErr: errors.New("not found")}, &stubUserInput{username: "apin", password: "secret"})
	repo := NewRepo(auth, &stubRepoInterface{}, &stubLocalRepo{})

	_, err := repo.OpenLog(context.Background(), "example.com", "org", "project", "main")
	require.ErrorIs(t, err, wantErr)
}

func TestCommitLogPager_MoreOnlyWhenCutByMax(t *testing.T) {
	for _, tc := range []struct {
		name string
		n    int
		max  int
		more bool
	}{
		{"more history", 150, 100, true},
		{"exactly max", 100, 100, false},
		{"fewer than max", 40, 100, false},
		{"no max", 150, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := &chainServer{n: tc.n}
			repo := NewRepo(loggedInAuth(t), srv.stub(), &stubLocalRepo{})
			opts := []CommitLogOption{}
			if tc.max > 0 {
				opts = append(opts, WithCommitLogMax(tc.max))
			}
			pager, err := repo.OpenLog(context.Background(), "example.com", "org", "project", "main", opts...)
			require.NoError(t, err)
			require.False(t, pager.Done())
			total := 0
			for {
				page, err := pager.Next(context.Background())
				require.NoError(t, err)
				if len(page) == 0 {
					break
				}
				total += len(page)
			}
			require.True(t, pager.Done())
			require.Equal(t, tc.more, pager.More())
			want := tc.n
			if tc.max > 0 {
				want = min(tc.n, tc.max)
			}
			require.Equal(t, want, total)
			require.Len(t, srv.limits, 1, "one request answers a history that fits one page")
		})
	}
}

func TestCommitLogPager_StopsWhenServerIgnoresCursor(t *testing.T) {
	calls := 0
	page := make([]*serverDomain.CommitLogEntry, 0, 3)
	for id := 3; id >= 1; id-- {
		p := snow.ID(id + 100)
		page = append(page, &serverDomain.CommitLogEntry{Commit: serverDomain.Commit{ID: snow.ID(id), Parent1ID: &p}})
	}
	stub := &stubRepoInterface{commitLogFn: func(context.Context, string, string, string, *snow.ID, int) ([]*serverDomain.CommitLogEntry, error) {
		calls++
		return page, nil
	}}
	repo := NewRepo(loggedInAuth(t), stub, &stubLocalRepo{})
	_, err := repo.Log(context.Background(), "example.com", "org", "project", "main", WithCommitLogPageSize(3))
	require.NoError(t, err)
	require.Equal(t, 2, calls)
}

func TestCommitLogPager_TrimsOversizedPage(t *testing.T) {
	srv := &chainServer{n: 50}
	inner := srv.stub()
	stub := &stubRepoInterface{commitLogFn: func(ctx context.Context, o, p, b string, start *snow.ID, _ int) ([]*serverDomain.CommitLogEntry, error) {
		return inner.commitLogFn(ctx, o, p, b, start, 50)
	}}
	repo := NewRepo(loggedInAuth(t), stub, &stubLocalRepo{})
	got, err := repo.Log(context.Background(), "example.com", "org", "project", "main", WithCommitLogMax(5), WithCommitLogPageSize(0))
	require.NoError(t, err)
	require.Len(t, got, 5)
}
