package usecase

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/nipalab/nipa/internal/diff"
	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/externals"
	"github.com/nipalab/nipa/internal/snow"
)

type stubExternalProjects struct {
	projects map[string]*domain.Project
	err      error
}

func (s stubExternalProjects) ResolveBySlug(_ context.Context, org, project string) (*domain.Organization, *domain.Project, error) {
	if s.err != nil {
		return nil, nil, s.err
	}
	p, ok := s.projects[org+"/"+project]
	if !ok {
		return nil, nil, domain.NewErrorNotFound("project not found")
	}
	return &domain.Organization{Slug: org}, p, nil
}

type stubTagLookup map[string]snow.ID

func (s stubTagLookup) GetTagByName(_ context.Context, _ snow.ID, name string) (*domain.Tag, error) {
	id, ok := s[name]
	if !ok {
		return nil, domain.NewErrorNotFound("tag not found")
	}
	return &domain.Tag{Name: name, CommitID: id}, nil
}

func TestBranch_ExternalTarget(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := NewMockpermissionUsecase(ctrl)
	repo := NewMockbranchRepository(ctrl)
	engine := &domain.Project{ID: 7, Slug: "engine"}
	uc := NewBranchWithChunks(perm, repo, newTestBranchNode(t), &stubChunkReader{}).
		WithTags(stubTagLookup{"v1": 77}).
		WithServerHosts(" Nipa.Example.com ", "").
		WithExternalProjects(stubExternalProjects{projects: map[string]*domain.Project{"acme/engine": engine}})
	perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(7), domain.PermissionRead).Return(true).AnyTimes()
	origin := ExternalsOrigin{Org: "acme", Project: "game", Host: "localhost:8080"}
	target := func(e externals.Entry) ExternalTarget {
		return uc.externalTarget(context.Background(), e, origin, map[string]*domain.Project{})
	}

	got := target(externals.Entry{URL: "https://nipa.example.com/acme/engine/src", Tag: "v1"})
	require.Equal(t, snow.ID(7), got.ProjectID, "a configured server host is this server")
	require.Equal(t, snow.ID(77).Base36(), got.Rev, "a followed tag browses its commit")
	require.Equal(t, "src", got.Path, "the URL path is the target folder")

	require.Equal(t, "", target(externals.Entry{URL: "../engine", Tag: "gone"}).Rev)
	require.Equal(t, "dev", target(externals.Entry{URL: "../engine", Branch: "dev", Float: true}).Rev)
	require.Zero(t, target(externals.Entry{URL: "other.example/acme/engine"}).ProjectID, "another host")
	require.Zero(t, target(externals.Entry{URL: "../missing"}).ProjectID)
	require.Zero(t, target(externals.Entry{URL: "not a url"}).ProjectID)

	// Without a project lookup nothing resolves; a lookup failure only logs.
	bare := NewBranch(perm, repo, newTestBranchNode(t))
	require.Zero(t, bare.externalTarget(context.Background(), externals.Entry{URL: "../engine"}, origin, map[string]*domain.Project{}).ProjectID)
	failing := NewBranch(perm, repo, newTestBranchNode(t)).WithExternalProjects(stubExternalProjects{err: errors.New("db down")})
	require.Zero(t, failing.externalTarget(context.Background(), externals.Entry{URL: "../engine"}, ExternalsOrigin{Org: "acme"}, map[string]*domain.Project{}).ProjectID)
}

func TestBranch_PinCommits(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := NewMockpermissionUsecase(ctrl)
	repo := NewMockbranchRepository(ctrl)
	uc := NewBranch(perm, repo, newTestBranchNode(t))
	ctx := context.Background()
	project := snow.ID(7)
	commit := func(id snow.ID) *domain.Commit { return &domain.Commit{ID: id, ProjectID: project} }
	repo.EXPECT().GetCommit(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, id snow.ID) (*domain.Commit, error) {
		if id == 404 {
			return nil, domain.NewErrorRecordNotFound()
		}
		return commit(id), nil
	}).AnyTimes()

	// More than the limit: the first ExternalCommitsLimit, truncated.
	rows := make([]*domain.CommitLogEntry, ExternalCommitsLimit+1)
	for i := range rows {
		parent := snow.ID(1000 - i - 1)
		rows[i] = &domain.CommitLogEntry{Commit: domain.Commit{ID: snow.ID(1000 - i), Parent1ID: &parent}}
	}
	repo.EXPECT().CommitLogUntil(gomock.Any(), project, snow.ID(1000), snow.ID(10), ExternalCommitsLimit+1).Return(rows, nil)
	got, truncated := uc.pinCommits(ctx, project, snow.ID(10).Base36(), snow.ID(1000).Base36())
	require.Len(t, got, ExternalCommitsLimit)
	require.True(t, truncated)

	// The chain ends without reaching the old pin: not a descendant.
	root := &domain.CommitLogEntry{Commit: domain.Commit{ID: 30}}
	repo.EXPECT().CommitLogUntil(gomock.Any(), project, snow.ID(30), snow.ID(20), ExternalCommitsLimit+1).Return([]*domain.CommitLogEntry{root}, nil)
	got, _ = uc.pinCommits(ctx, project, snow.ID(20).Base36(), snow.ID(30).Base36())
	require.Nil(t, got)

	repo.EXPECT().CommitLogUntil(gomock.Any(), project, snow.ID(31), snow.ID(20), ExternalCommitsLimit+1).Return(nil, nil)
	got, _ = uc.pinCommits(ctx, project, snow.ID(20).Base36(), snow.ID(31).Base36())
	require.Nil(t, got)

	repo.EXPECT().CommitLogUntil(gomock.Any(), project, snow.ID(32), snow.ID(20), ExternalCommitsLimit+1).Return(nil, errors.New("db down"))
	got, _ = uc.pinCommits(ctx, project, snow.ID(20).Base36(), snow.ID(32).Base36())
	require.Nil(t, got)

	// Unknown pins and downgrades read no log.
	for _, pins := range [][2]string{
		{snow.ID(404).Base36(), snow.ID(30).Base36()},
		{snow.ID(20).Base36(), snow.ID(404).Base36()},
		{snow.ID(30).Base36(), snow.ID(20).Base36()},
		{"!!", snow.ID(30).Base36()},
	} {
		got, _ = uc.pinCommits(ctx, project, pins[0], pins[1])
		require.Nil(t, got, pins)
	}
	hash := domain.Hash{1}
	repo.EXPECT().GetCommitByHash(gomock.Any(), project, hash).Return(nil, domain.NewErrorRecordNotFound()).Times(2)
	_, ok := uc.pinCommitID(ctx, project, hash.String())
	require.False(t, ok)
	rev, ok := uc.externalRev(ctx, project, externals.Entry{Commit: hash.String()})
	require.False(t, ok, "an unknown pin has no revision to browse")
	require.Empty(t, rev)
}

func TestBranch_ExternalsChanges_ReadsUnloadedSides(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := NewMockpermissionUsecase(ctrl)
	repo := NewMockbranchRepository(ctrl)
	newer := []byte("vendor/ext ../engine commit=4fz1k9q2ab\n")
	chunk := domain.Hash{5}
	uc := NewBranchWithChunks(perm, repo, newTestBranchNode(t), &stubChunkReader{data: map[domain.Hash][]byte{chunk: newer}})

	change := diff.FileDiff{
		Change: diff.Change{Path: externals.FileName, Status: diff.Modified,
			Old: diff.Entry{Path: externals.FileName, Hash: domain.Hash{2}, IsBinary: true},
			New: diff.Entry{Path: externals.FileName, Hash: domain.Hash{3}, SizeBytes: int64(len(newer)), ChunkHashes: []domain.Hash{chunk}},
		},
		NewUnavailable: true,
	}
	got := uc.ExternalsChanges(context.Background(), 1, []diff.FileDiff{change}, ExternalsOrigin{})
	require.Len(t, got, 1, "a binary old side declares nothing; the new side is read from its chunks")
	require.Equal(t, ExternalChange{Path: "vendor/ext", URL: "../engine", New: "4fz1k9q2ab"}, got[0].ExternalChange)
	require.Zero(t, got[0].Target.ProjectID)

	// Unchanged declarations and unreadable sides list nothing.
	same := change
	same.Change.Old = change.Change.New
	same.Change.Old.Hash = domain.Hash{4}
	same.OldUnavailable = true
	require.Nil(t, uc.ExternalsChanges(context.Background(), 1, []diff.FileDiff{same}, ExternalsOrigin{}))
	broken := change
	broken.Change.New.Hash = domain.Hash{6}
	broken.Change.New.ChunkHashes = []domain.Hash{{9}}
	require.Nil(t, uc.ExternalsChanges(context.Background(), 1, []diff.FileDiff{broken}, ExternalsOrigin{}))
	oversized := change
	oversized.Change.New.Hash = domain.Hash{7}
	oversized.Change.New.SizeBytes = MaxExternalsFileSize + 1
	require.Nil(t, uc.ExternalsChanges(context.Background(), 1, []diff.FileDiff{oversized}, ExternalsOrigin{}))
}

func TestBranch_ParseExternalsCache(t *testing.T) {
	uc := NewBranch(nil, nil, newTestBranchNode(t))
	loads := 0
	load := func(data string, err error) func() ([]byte, error) {
		return func() ([]byte, error) {
			loads++
			return []byte(data), err
		}
	}
	require.NotNil(t, uc.parseExternals(domain.Hash{1}, "", 10, load("a ../b\n", nil)))
	require.NotNil(t, uc.parseExternals(domain.Hash{1}, "", 10, load("", errors.New("not read"))))
	require.Equal(t, 1, loads, "a parsed content is read once")
	require.Nil(t, uc.parseExternals(domain.Hash{2}, "", 10, load("<<<<<<< ours\n", nil)))
	require.Nil(t, uc.parseExternals(domain.Hash{2}, "", 10, load("a ../b\n", nil)), "a malformed content stays empty")
	require.Nil(t, uc.parseExternals(domain.Hash{3}, "", 10, load("", errExternalsTooLarge)))
	require.Nil(t, uc.parseExternals(domain.Hash{4}, "", 10, load("", errors.New("store down"))))
	require.NotNil(t, uc.parseExternals(domain.Hash{4}, "", 10, load("a ../b\n", nil)), "a failed read is retried")
	require.Equal(t, 5, loads)

	for i := 0; i <= externalsCacheSize; i++ {
		uc.externalsFiles.put(string(rune(i)), nil)
	}
	require.LessOrEqual(t, len(uc.externalsFiles.files), externalsCacheSize)
	var none *externalsCache
	none.put("x", nil)
	_, ok := none.get("x")
	require.False(t, ok)
}

func TestBranch_TreeListing_ReadErrors(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := NewMockpermissionUsecase(ctrl)
	repo := NewMockbranchRepository(ctrl)
	uc := NewBranchWithChunks(perm, repo, newTestBranchNode(t), &stubChunkReader{})
	commitID := snow.ID(11)
	perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionRead).Return(true).AnyTimes()
	perm.EXPECT().CompileFilter(gomock.Any(), snow.ID(1), domain.PermissionRead).Return(AllowAllFilter(), nil).AnyTimes()
	repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "main").Return(&domain.Branch{Name: "main", CommitID: &commitID}, nil).AnyTimes()
	boom := errors.New("db down")

	repo.EXPECT().GetCommit(gomock.Any(), commitID).Return(nil, boom)
	_, err := uc.TreeListing(context.Background(), 1, "main", "a", false, ExternalsOrigin{})
	require.ErrorIs(t, err, boom)

	repo.EXPECT().GetCommit(gomock.Any(), commitID).Return(&domain.Commit{ID: commitID, ProjectID: 1, TreeID: 101}, nil).AnyTimes()
	repo.EXPECT().GetTreeNode(gomock.Any(), int64(101)).Return(nil, boom)
	_, err = uc.TreeListing(context.Background(), 1, "main", "a", false, ExternalsOrigin{})
	require.ErrorIs(t, err, boom)

	repo.EXPECT().GetTreeNode(gomock.Any(), int64(101)).Return(&domain.TreeNode{ID: 101}, nil).AnyTimes()
	repo.EXPECT().ListTreeEntries(gomock.Any(), int64(101)).Return(nil, boom)
	_, err = uc.TreeListing(context.Background(), 1, "main", "a", false, ExternalsOrigin{})
	require.ErrorIs(t, err, boom)

	repo.EXPECT().ListTreeEntries(gomock.Any(), int64(101)).Return([]domain.TreeEntry{{Name: "a", IsDir: true, ID: 102}}, nil).AnyTimes()
	repo.EXPECT().GetTreeChildByName(gomock.Any(), int64(102), "b").Return(nil, boom)
	_, err = uc.TreeListing(context.Background(), 1, "main", "a/b", false, ExternalsOrigin{})
	require.ErrorIs(t, err, boom)

	repo.EXPECT().GetTreeChildByName(gomock.Any(), int64(102), "c").Return(nil, domain.NewErrorRecordNotFound())
	_, err = uc.TreeListing(context.Background(), 1, "main", "a/c", false, ExternalsOrigin{})
	require.True(t, domain.IsErrorNotFound(err))

	repo.EXPECT().ListFilesByTree(gomock.Any(), int64(101)).Return(nil, boom)
	_, err = uc.TreeListing(context.Background(), 1, "main", "", false, ExternalsOrigin{})
	require.ErrorIs(t, err, boom)
}
