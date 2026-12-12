package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/client/usecase"
)

func runInit(t *testing.T, args ...string) (*recordingRepoInterface, *fakeConnector, string, error) {
	t.Helper()
	storage := &fakeStorage{token: signTestJWT(t)}
	auth := usecase.NewAuth(fakeExecutor{}, storage, &fakeInput{})
	remote := &recordingRepoInterface{}
	connector := &fakeConnector{}
	cli := NewCli(&fakeUsecaseContainer{auth: auth, repo: usecase.NewRepo(auth, remote, fakeLocalRepo{})}, connector)
	cmd := cli.setupInitCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return remote, connector, out.String(), err
}

func TestSetupInitCmd_DefaultsToTheCurrentFolderAndDefaultBranch(t *testing.T) {
	t.Chdir(t.TempDir())
	remote, connector, out, err := runInit(t, "http://example.com/org/project")
	require.NoError(t, err)
	require.Equal(t, "http://example.com", connector.lastHost)
	require.Equal(t, 1, remote.defaultCalls)
	require.Empty(t, remote.byName)
	require.Equal(t, []string{"trunk"}, remote.manifest)
	require.Contains(t, out, "Initialized a nipa working copy of org/project in .")
	require.NotContains(t, out, "hint:")
}

func TestSetupInitCmd_DirAndBranch(t *testing.T) {
	dir := t.TempDir()
	remote, _, out, err := runInit(t, "http://example.com/org/project", dir, "-b", "feature")
	require.NoError(t, err)
	require.Zero(t, remote.defaultCalls)
	require.Equal(t, []string{"feature"}, remote.byName)
	require.Contains(t, out, "in "+dir)
}

func TestSetupInitCmd_BranchFlagDefault(t *testing.T) {
	repo, _ := helperAuth(t)
	cmd := newCloneCli(repo).setupInitCmd()
	flag := cmd.Flags().ShorthandLookup("b")
	require.NotNil(t, flag)
	require.Equal(t, "branch", flag.Name)
	require.Empty(t, flag.DefValue)
}

func TestSetupInitCmd_RejectsSubPathAndBadArgs(t *testing.T) {
	_, connector, _, err := runInit(t, "http://example.com/org/project/assets/ui", t.TempDir())
	var userErr *domain.Error
	require.ErrorAs(t, err, &userErr)
	require.Contains(t, err.Error(), `sub-path "assets/ui"`)
	require.Empty(t, connector.lastHost, "nothing is asked of the server")

	_, _, _, err = runInit(t, "http://example.com/onlyone")
	require.Error(t, err)

	_, _, _, err = runInit(t)
	require.Error(t, err)
	_, _, _, err = runInit(t, "http://example.com/org/project", "a", "b")
	require.Error(t, err)
}

func TestSetupInitCmd_Errors(t *testing.T) {
	wantErr := errors.New("connection refused")
	connector := &fakeConnector{err: wantErr}
	cmd := NewCli(&fakeUsecaseContainer{}, connector).setupInitCmd()
	cmd.SetArgs([]string{"http://example.com/org/project", t.TempDir()})
	require.ErrorIs(t, cmd.Execute(), wantErr)

	_, _, _, err := runInit(t, "http://example.com/org/project", filepath.Join(t.TempDir(), "missing"))
	require.ErrorContains(t, err, "does not exist")
}

func TestSetupInitCmd_GitHint(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, ".git"), 0o755))
	_, _, out, err := runInit(t, "http://example.com/org/project", dir)
	require.NoError(t, err)
	require.Contains(t, out, `add ".git/" to .nipaignore`)

	require.NoError(t, os.WriteFile(filepath.Join(dir, ".nipaignore"), []byte(".git/\n"), 0o644))
	var buf bytes.Buffer
	printGitHint(&buf, dir)
	require.Empty(t, buf.String(), "no hint once .git is ignored")

	file := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(file, ".git"), []byte("gitdir: elsewhere"), 0o644))
	printGitHint(&buf, file)
	require.Empty(t, buf.String(), "a .git file (worktree link) is not a checkout folder")
}
