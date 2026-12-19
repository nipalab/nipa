package usecase

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/client/domain"
	serverDomain "github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/snow"
)

// walkingUpdateClient adds the optional WalkCommits capability used to look a
// commit hash up.
type walkingUpdateClient struct {
	*stubUpdateClient
	walk      []*domain.CommitWalkEntry
	walkErr   error
	walkStart string
	walkLimit int
}

func (w *walkingUpdateClient) WalkCommits(_ context.Context, _, _, start, _ string, limit int) ([]*domain.CommitWalkEntry, error) {
	w.walkStart, w.walkLimit = start, limit
	return w.walk, w.walkErr
}

func detachedLocal() *stubLocalRepo {
	return &stubLocalRepo{
		loadConfig: &domain.Config{Url: "http://example.com/org/project", Branch: "main", Sparse: []string{"src"}},
		snapshot:   &domain.Snapshot{},
	}
}

func TestSwitchCommit_ByID(t *testing.T) {
	local := detachedLocal()
	client := &stubUpdateClient{commitManifest: &serverDomain.TreeNode{Name: "root"}}

	require.NoError(t, newTestUpdate(t, local, client).SwitchCommit(context.Background(), t.TempDir(), " abc123 "))

	require.Equal(t, "abc123", client.commitTreeLookup)
	require.Equal(t, "src", client.treePath)
	require.Equal(t, "abc123", local.savedCommitID)
	require.Empty(t, local.savedCommitHash)
	require.Equal(t, domain.Config{
		Url: "http://example.com/org/project", Branch: "main", Sparse: []string{"src"},
		Head: &domain.HeadRef{Kind: domain.HeadKindCommit, Name: "abc123"},
	}, local.config)
}

func TestSwitchCommit_ByHashOfCheckedOutCommit(t *testing.T) {
	hash := strings.Repeat("ab", 32)
	local := detachedLocal()
	local.loadCommit = &domain.LocalCommit{CommitID: "zz9", CommitHash: hash}
	client := &stubUpdateClient{commitManifest: &serverDomain.TreeNode{Name: "root"}}

	require.NoError(t, newTestUpdate(t, local, client).SwitchCommit(context.Background(), t.TempDir(), strings.ToUpper(hash)))

	require.Equal(t, "zz9", client.commitTreeLookup)
	require.Equal(t, "zz9", local.savedCommitID)
	require.Equal(t, hash, local.savedCommitHash)
	require.Equal(t, "zz9", local.config.Head.Name)
}

func TestSwitchCommit_ByHashWalksBranch(t *testing.T) {
	hash := strings.Repeat("cd", 32)
	head := snow.ID(42)
	local := detachedLocal()
	client := &walkingUpdateClient{
		stubUpdateClient: &stubUpdateClient{
			branchInfo:     &serverDomain.Branch{CommitID: &head},
			commitManifest: &serverDomain.TreeNode{Name: "root"},
		},
		walk: []*domain.CommitWalkEntry{nil, {ID: "other", Hash: strings.Repeat("ee", 32)}, {ID: "found", Hash: hash}},
	}

	require.NoError(t, newTestUpdate(t, local, client).SwitchCommit(context.Background(), t.TempDir(), hash))

	require.Equal(t, "main", client.branchLookup)
	require.Equal(t, head.Base36(), client.walkStart)
	require.Equal(t, commitHashSearchLimit, client.walkLimit)
	require.Equal(t, "found", client.commitTreeLookup)
	require.Equal(t, &domain.HeadRef{Kind: domain.HeadKindCommit, Name: "found"}, local.config.Head)
}

func TestSwitchCommit_HashLookupFailures(t *testing.T) {
	hash := strings.Repeat("cd", 32)
	head := snow.ID(42)
	walkErr := errors.New("walk failed")
	branchErr := errors.New("branch failed")
	cases := map[string]struct {
		client  updateClient
		branch  string
		wantErr error
		wantMsg string
	}{
		"no walker":     {client: &stubUpdateClient{}, branch: "main", wantMsg: "not found in the last"},
		"no branch":     {client: &walkingUpdateClient{stubUpdateClient: &stubUpdateClient{}}, wantMsg: "not found"},
		"branch error":  {client: &walkingUpdateClient{stubUpdateClient: &stubUpdateClient{branchErr: branchErr}}, branch: "main", wantErr: branchErr},
		"empty branch":  {client: &walkingUpdateClient{stubUpdateClient: &stubUpdateClient{branchInfo: &serverDomain.Branch{}}}, branch: "main", wantMsg: "not found"},
		"walk error":    {client: &walkingUpdateClient{stubUpdateClient: &stubUpdateClient{branchInfo: &serverDomain.Branch{CommitID: &head}}, walkErr: walkErr}, branch: "main", wantErr: walkErr},
		"not in branch": {client: &walkingUpdateClient{stubUpdateClient: &stubUpdateClient{branchInfo: &serverDomain.Branch{CommitID: &head}}}, branch: "main", wantMsg: "not found"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			local := detachedLocal()
			local.loadConfig.Branch = tc.branch
			err := newTestUpdate(t, local, tc.client).SwitchCommit(context.Background(), t.TempDir(), hash)
			require.Error(t, err)
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
			} else {
				require.ErrorContains(t, err, tc.wantMsg)
				var de *domain.Error
				require.ErrorAs(t, err, &de)
				require.Contains(t, de.Hint, "base36")
			}
			require.Nil(t, local.config.Head)
		})
	}
}

func TestSwitchCommit_Refusals(t *testing.T) {
	updater := newTestUpdate(t, detachedLocal(), &stubUpdateClient{})
	require.EqualError(t, updater.SwitchCommit(context.Background(), t.TempDir(), " "), "commit is required")

	err := newTestUpdate(t, detachedLocal(), &stubUpdateClient{}).SwitchCommit(context.Background(), t.TempDir(), "-5")
	require.ErrorContains(t, err, `invalid commit "-5"`)

	local := detachedLocal()
	local.staged = []string{"a.txt"}
	client := &stubUpdateClient{}
	err = newTestUpdate(t, local, client).SwitchCommit(context.Background(), t.TempDir(), "abc")
	require.ErrorContains(t, err, "cannot switch to a commit with staged changes")
	require.Empty(t, client.connectHost)
}

func TestSwitchCommit_ManifestError(t *testing.T) {
	wantErr := errors.New("no such commit")
	local := detachedLocal()
	err := newTestUpdate(t, local, &stubUpdateClient{commitManifestErr: wantErr}).SwitchCommit(context.Background(), t.TempDir(), "abc")
	require.ErrorIs(t, err, wantErr)
	require.Nil(t, local.config.Head)
}

func TestSwitch_ClearsCommitHead(t *testing.T) {
	head := snow.ID(7)
	local := detachedLocal()
	local.loadConfig.Head = &domain.HeadRef{Kind: domain.HeadKindCommit, Name: "abc"}
	client := &stubUpdateClient{branchInfo: &serverDomain.Branch{CommitID: &head}, commitManifest: &serverDomain.TreeNode{Name: "root"}}

	require.NoError(t, newTestUpdate(t, local, client).Switch(context.Background(), t.TempDir(), "main"))
	require.Nil(t, local.config.Head)
	require.Equal(t, "main", local.config.Branch)
}

func TestTargetTree_Commit(t *testing.T) {
	local := detachedLocal()
	client := &stubUpdateClient{commitManifest: &serverDomain.TreeNode{Name: "root"}}
	tree, err := newTestUpdate(t, local, client).TargetTree(context.Background(), t.TempDir(), SyncTarget{Commit: "abc"})
	require.NoError(t, err)
	require.Equal(t, "root", tree.Name)
	require.Equal(t, "abc", client.commitTreeLookup)

	_, err = newTestUpdate(t, local, client).TargetTree(context.Background(), t.TempDir(), SyncTarget{Commit: "!"})
	require.ErrorContains(t, err, "invalid commit")
}

func TestHeadRefDescribe(t *testing.T) {
	var nilHead *domain.HeadRef
	require.Equal(t, "", nilHead.Describe())
	require.Equal(t, `tag "v1"`, (&domain.HeadRef{Kind: domain.HeadKindTag, Name: "v1"}).Describe())
	require.Equal(t, `tag "v1"`, (&domain.HeadRef{Name: "v1"}).Describe())
	require.Equal(t, "commit abc", (&domain.HeadRef{Kind: domain.HeadKindCommit, Name: "abc"}).Describe())
	require.Equal(t, `future "x"`, (&domain.HeadRef{Kind: "future", Name: "x"}).Describe())
}

func TestDetachedAtCommit_RefusalsNameTheCommit(t *testing.T) {
	commitLocal := func() *stubLocalRepo {
		return &stubLocalRepo{loadConfig: &domain.Config{
			Url: "http://example.com/org/project", Branch: "main",
			Head: &domain.HeadRef{Kind: domain.HeadKindCommit, Name: "abc123"},
		}}
	}
	_, err := newTestPush(t, commitLocal(), &stubPushClient{}).Plan(context.Background(), t.TempDir())
	require.ErrorContains(t, err, "HEAD is detached at commit abc123; push happens on a branch")
	err = newTestPush(t, commitLocal(), &stubPushClient{}).Run(context.Background(), t.TempDir(), "msg")
	require.ErrorContains(t, err, "HEAD is detached at commit abc123")

	reverter, _ := newTestRevert(t, &stubRevertClient{}, commitLocal())
	_, err = reverter.Run(context.Background(), t.TempDir(), "abc123", RevertOptions{})
	require.ErrorContains(t, err, "cannot revert while HEAD is detached at commit abc123")

	_, err = newTestMerge(t, &stubMergeClient{}, commitLocal(), nil).Run(context.Background(), t.TempDir(), "feature", MergeOptions{})
	require.ErrorContains(t, err, "cannot merge while HEAD is detached at commit abc123")
}
