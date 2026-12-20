package cli

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/client/usecase"
)

type fakeUsecaseContainer struct {
	auth       *usecase.Auth
	repo       *usecase.Repo
	push       *usecase.Push
	update     *usecase.Update
	merge      *usecase.Merge
	revert     *usecase.Revert
	diff       *usecase.Diff
	permission *usecase.Permission
	mr         *usecase.MergeRequest
	issue      *usecase.Issue
	lock       *usecase.FileLock
	tag        *usecase.Tag
	version    *usecase.Version
	externals  *usecase.Externals
	blame      BlameRunner
	gitImport  GitImporter
}

func (f *fakeUsecaseContainer) Auth() *usecase.Auth     { return f.auth }
func (f *fakeUsecaseContainer) Repo() *usecase.Repo     { return f.repo }
func (f *fakeUsecaseContainer) Push() *usecase.Push     { return f.push }
func (f *fakeUsecaseContainer) Update() *usecase.Update { return f.update }
func (f *fakeUsecaseContainer) Merge() *usecase.Merge   { return f.merge }
func (f *fakeUsecaseContainer) Revert() *usecase.Revert { return f.revert }
func (f *fakeUsecaseContainer) Diff() *usecase.Diff     { return f.diff }
func (f *fakeUsecaseContainer) Permission() *usecase.Permission {
	return f.permission
}
func (f *fakeUsecaseContainer) MR() *usecase.MergeRequest { return f.mr }
func (f *fakeUsecaseContainer) Issue() *usecase.Issue     { return f.issue }
func (f *fakeUsecaseContainer) Lock() *usecase.FileLock   { return f.lock }
func (f *fakeUsecaseContainer) Tag() *usecase.Tag         { return f.tag }
func (f *fakeUsecaseContainer) Version() *usecase.Version { return f.version }
func (f *fakeUsecaseContainer) Externals() *usecase.Externals {
	return f.externals
}
func (f *fakeUsecaseContainer) Blame() BlameRunner     { return f.blame }
func (f *fakeUsecaseContainer) GitImport() GitImporter { return f.gitImport }

func TestNewCli(t *testing.T) {
	c := NewCli(&fakeUsecaseContainer{}, &fakeConnector{})
	require.NotNil(t, c)
	require.Equal(t, &fakeUsecaseContainer{}, c.useCase)
	require.Equal(t, &fakeConnector{}, c.connector)
}

func withArgs(t *testing.T, args []string, fn func()) {
	t.Helper()
	old := os.Args
	os.Args = args
	defer func() { os.Args = old }()
	fn()
}

func TestCli_Run_Success(t *testing.T) {
	repo, _ := helperAuth(t)
	cli := newCloneCli(repo)

	withArgs(t, []string{"nipa", "clone", "http://example.com/org/project", t.TempDir()}, func() {
		require.NoError(t, cli.Run())
	})
}

func TestCli_Run_CloneInvalidURL(t *testing.T) {
	repo, _ := helperAuth(t)
	cli := newCloneCli(repo)

	withArgs(t, []string{"nipa", "clone", "http://example.com/onlyone", t.TempDir()}, func() {
		require.Error(t, cli.Run())
	})
}

func TestCli_Run_NoArgs(t *testing.T) {
	auth := usecase.NewAuth(fakeExecutor{}, &fakeStorage{}, &fakeInput{})
	cli := newCloneCli(usecase.NewRepo(auth, fakeRepoInterface{}, fakeLocalRepo{}))

	withArgs(t, []string{"nipa"}, func() {
		require.NoError(t, cli.Run())
	})
}
