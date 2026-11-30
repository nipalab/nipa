package usecase

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/nipalab/nipa/internal/chunker"
	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/snow"
	"github.com/nipalab/nipa/internal/treehash"
)

// fakeVisibleChunks stands in for the download visibility rule.
type fakeVisibleChunks struct {
	hashes  []domain.Hash
	err     error
	calls   int
	commits []string
}

func (v *fakeVisibleChunks) visibleChunksUnder(_ context.Context, _ snow.ID, commitIDs []string, _ *PathFilter) ([]domain.Hash, error) {
	v.calls++
	v.commits = commitIDs
	if v.err != nil {
		return nil, v.err
	}
	return sortedHashes(v.hashes), nil
}

func sortedHashes(hashes []domain.Hash) []domain.Hash {
	out := slices.Clone(hashes)
	slices.SortFunc(out, func(a, b domain.Hash) int { return bytes.Compare(a[:], b[:]) })
	return out
}

func pushFileOf(path string, hashes ...domain.Hash) *domain.PushFile {
	return &domain.PushFile{Path: path, ChunkHashes: hashes}
}

type pushAccessFixture struct {
	push    *Push
	grants  *fakeChunkGrants
	visible *fakeVisibleChunks
	rows    *fakeChunkRepo
}

func newPushAccessFixture(t *testing.T, perm permissionUsecase) *pushAccessFixture {
	t.Helper()
	rows := newFakeChunkRepo()
	f := &pushAccessFixture{grants: newFakeChunkGrants(rows), visible: &fakeVisibleChunks{}, rows: rows}
	f.push = NewPush(perm, nil, nil, nil).WithChunkAccess(f.grants, f.visible)
	return f
}

// A path-restricted writer may not name, in a file of their own, the hash of
// content stored only in paths they cannot read: the push is refused with the
// error of a chunk the project does not hold at all.
func TestPush_CheckChunkAccess_RestrictedCannotReferenceHiddenChunks(t *testing.T) {
	ctx := context.Background()
	perm := restrictedPerm(gomock.NewController(t), []*domain.PBACRule{{PathPrefix: "pub", Permission: domain.PermissionRead | domain.PermissionWrite}}, nil)
	f := newPushAccessFixture(t, perm)
	hidden := chunker.Sum([]byte("secret content"))
	absent := chunker.Sum([]byte("never stored"))
	f.rows.record(1, hidden, 14)
	head := &domain.Commit{ID: 7}

	err := f.push.checkChunkAccess(ctx, 1, restrictedUserID, []*domain.PushFile{pushFileOf("pub/copy.bin", hidden)}, head)
	require.Equal(t, domain.NewErrorUser("missing chunk data for "+hidden.String()), err)

	err = f.push.checkChunkAccess(ctx, 1, restrictedUserID, []*domain.PushFile{pushFileOf("pub/copy.bin", absent)}, head)
	require.Equal(t, domain.NewErrorUser("missing chunk data for "+absent.String()), err, "same refusal as for content the project lacks")
	require.Equal(t, []string{snow.ID(7).Base36()}, f.visible.commits)
}

// Chunks granted to the writer (they uploaded them) need no tree walk;
// chunks visible to them in the commits the push builds on are accepted too;
// the first offending hash in file order is named.
func TestPush_CheckChunkAccess_GrantedOrVisible(t *testing.T) {
	ctx := context.Background()
	perm := restrictedPerm(gomock.NewController(t), []*domain.PBACRule{{PathPrefix: "pub", Permission: domain.PermissionRead}}, nil)
	f := newPushAccessFixture(t, perm)
	own := chunker.Sum([]byte("own upload"))
	visible := chunker.Sum([]byte("public file"))
	hidden := chunker.Sum([]byte("secret file"))
	for _, hash := range []domain.Hash{own, visible, hidden} {
		f.rows.record(1, hash, 10)
	}
	f.grants.grant(1, restrictedUserID, own)
	f.visible.hashes = []domain.Hash{visible}
	head, second := &domain.Commit{ID: 7}, &domain.Commit{ID: 9}

	require.NoError(t, f.push.checkChunkAccess(ctx, 1, restrictedUserID, []*domain.PushFile{pushFileOf("pub/a", own, own)}, head))
	require.Zero(t, f.visible.calls, "granted chunks need no visibility walk")

	require.NoError(t, f.push.checkChunkAccess(ctx, 1, restrictedUserID, []*domain.PushFile{pushFileOf("pub/a", own), pushFileOf("pub/b", visible)}, head, second))
	require.Equal(t, []string{snow.ID(7).Base36(), snow.ID(9).Base36()}, f.visible.commits)

	err := f.push.checkChunkAccess(ctx, 1, restrictedUserID, []*domain.PushFile{pushFileOf("pub/a", visible, hidden), pushFileOf("pub/b", own)}, head, nil)
	require.Equal(t, domain.NewErrorUser("missing chunk data for "+hidden.String()), err)

	// A branch without commits has nothing visible: only grants count.
	f.visible.calls = 0
	err = f.push.checkChunkAccess(ctx, 1, restrictedUserID, []*domain.PushFile{pushFileOf("pub/b", visible)}, nil, nil)
	require.Equal(t, domain.NewErrorUser("missing chunk data for "+visible.String()), err)
	require.Zero(t, f.visible.calls)

	require.NoError(t, f.push.checkChunkAccess(ctx, 1, restrictedUserID, []*domain.PushFile{pushFileOf("pub/empty")}, head))
}

// A whole-project writer may reference any chunk the project holds; the
// check reads neither grants nor trees.
func TestPush_CheckChunkAccess_WholeProjectIsFree(t *testing.T) {
	f := newPushAccessFixture(t, newAllowAllPerm(gomock.NewController(t)))
	hash := chunker.Sum([]byte("anything"))
	require.NoError(t, f.push.checkChunkAccess(context.Background(), 1, 1, []*domain.PushFile{pushFileOf("a", hash)}, &domain.Commit{ID: 7}))
	require.Zero(t, f.grants.lookups)
	require.Zero(t, f.visible.calls)

	unchecked := NewPush(newAllowAllPerm(gomock.NewController(t)), nil, nil, nil)
	require.NoError(t, unchecked.checkChunkAccess(context.Background(), 1, 1, []*domain.PushFile{pushFileOf("a", hash)}))
}

func TestPush_CheckChunkAccess_Errors(t *testing.T) {
	ctx := context.Background()
	hash := chunker.Sum([]byte("content"))
	files := []*domain.PushFile{pushFileOf("pub/a", hash)}
	head := &domain.Commit{ID: 7}

	ctrl := gomock.NewController(t)
	broken := NewMockpermissionUsecase(ctrl)
	rules := errors.New("rules unavailable")
	broken.EXPECT().CompileFilter(gomock.Any(), gomock.Any(), domain.PermissionRead).Return(nil, rules)
	require.ErrorIs(t, newPushAccessFixture(t, broken).push.checkChunkAccess(ctx, 1, restrictedUserID, files, head), rules)

	perm := restrictedPerm(ctrl, []*domain.PBACRule{{PathPrefix: "pub", Permission: domain.PermissionRead}}, nil)
	f := newPushAccessFixture(t, perm)
	f.grants.lookErr = errors.New("grants down")
	require.ErrorContains(t, f.push.checkChunkAccess(ctx, 1, restrictedUserID, files, head), "grants down")

	f.grants.lookErr = nil
	f.visible.err = errors.New("walk timed out")
	require.ErrorContains(t, f.push.checkChunkAccess(ctx, 1, restrictedUserID, files, head), "walk timed out")
}

// Push.Push runs the check before it builds anything: a refused push writes
// nothing.
func TestPush_RefusesHiddenChunkBeforeWriting(t *testing.T) {
	ctrl := gomock.NewController(t)
	perm := restrictedPerm(ctrl, []*domain.PBACRule{{PathPrefix: "pub", Permission: domain.PermissionRead | domain.PermissionWrite}}, nil)
	perm.EXPECT().HasProjectAccess(gomock.Any(), gomock.Any(), domain.PermissionWrite).Return(true).AnyTimes()
	perm.EXPECT().HasPathAccess(gomock.Any(), gomock.Any(), gomock.Any(), domain.PermissionWrite).Return(true).AnyTimes()
	branchRepo := NewMockbranchRepository(ctrl)
	head := snow.ID(7)
	branchRepo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "main").Return(&domain.Branch{ID: 3, Name: "main", CommitID: &head}, nil)
	branchRepo.EXPECT().GetCommit(gomock.Any(), head).Return(&domain.Commit{ID: head, ProjectID: 1}, nil)
	pushRepo := NewMockpushRepository(ctrl)
	f := newPushAccessFixture(t, perm)
	f.push.branchRepo, f.push.pushRepo = branchRepo, pushRepo

	hidden := []byte("secret bytes")
	hash := chunker.Sum(hidden)
	file := &domain.PushFile{
		Path: "pub/copy.bin", Mode: 0o644, SizeBytes: int64(len(hidden)), IsBinary: true, Encoding: "raw",
		FileHash: treehash.FileHash([]domain.Hash{hash}), ChunkHashes: []domain.Hash{hash},
	}
	ctx := domain.ContextWithClaim(context.Background(), domain.Claims{UserID: restrictedUserID})
	_, err := f.push.Push(ctx, 1, "main", "", "copy", []*domain.PushFile{file}, nil, "", head.Base36())
	require.Equal(t, domain.NewErrorUser("missing chunk data for "+hash.String()), err)
}

func TestBranch_ChunkUploader(t *testing.T) {
	ctrl := gomock.NewController(t)
	ctx := domain.ContextWithClaim(context.Background(), domain.Claims{UserID: restrictedUserID})
	head := snow.ID(7).Base36()

	_, err := NewBranch(newAllowAllPerm(ctrl), nil, nil).ChunkUploader(context.Background(), 1, nil)
	require.True(t, domain.IsErrorNoPermission(err), "no caller, no uploader")

	// A whole-project caller's commits are not even looked at.
	whole, err := NewBranch(newAllowAllPerm(ctrl), nil, nil).ChunkUploader(ctx, 1, []string{"not a commit"})
	require.NoError(t, err)
	require.Equal(t, ChunkUploader{UserID: restrictedUserID, Scope: ChunkReadProject}, whole)

	rules := []*domain.PBACRule{{PathPrefix: "pub", Permission: domain.PermissionRead}}
	perm := restrictedPerm(ctrl, rules, nil)
	perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionRead).Return(true).AnyTimes()
	repo := NewMockbranchRepository(ctrl)
	branch := NewBranch(perm, repo, nil)

	grantsOnly, err := branch.ChunkUploader(ctx, 1, nil)
	require.NoError(t, err)
	require.Equal(t, restrictedUploader, grantsOnly, "no commits: grants only")

	repo.EXPECT().GetCommit(gomock.Any(), snow.ID(7)).Return(&domain.Commit{ID: 7, ProjectID: 1}, nil)
	scoped, err := branch.ChunkUploader(ctx, 1, []string{head, head})
	require.NoError(t, err)
	require.Equal(t, []string{head}, scoped.commitIDs)
	require.NotNil(t, scoped.visible)
	require.NotNil(t, scoped.filter)

	// A commit of another project, or no commit at all, fails the call.
	repo.EXPECT().GetCommit(gomock.Any(), snow.ID(9)).Return(&domain.Commit{ID: 9, ProjectID: 2}, nil)
	_, err = branch.ChunkUploader(ctx, 1, []string{snow.ID(9).Base36()})
	require.True(t, domain.IsErrorNotFound(err))
	_, err = branch.ChunkUploader(ctx, 1, []string{"!"})
	require.Error(t, err)

	// Without read access to the project the commits widen nothing.
	noRead := restrictedPerm(ctrl, nil, nil)
	noRead.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionRead).Return(false)
	blind, err := NewBranch(noRead, nil, nil).ChunkUploader(ctx, 1, []string{head})
	require.NoError(t, err)
	require.Nil(t, blind.commitIDs)

	broken := NewMockpermissionUsecase(ctrl)
	broken.EXPECT().CompileFilter(gomock.Any(), snow.ID(1), domain.PermissionRead).Return(nil, errors.New("rules unavailable"))
	_, err = NewBranch(broken, nil, nil).ChunkUploader(ctx, 1, nil)
	require.ErrorContains(t, err, "rules unavailable")
}
