package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/client/localrepo"
	"github.com/nipalab/nipa/internal/provenance"
)

func TestSetupCloneCmd_RootRefusesAURLPath(t *testing.T) {
	repo, _ := helperAuth(t)
	cmd := newCloneCli(repo).setupCloneCmd()
	cmd.SetArgs([]string{"--root", "src", "http://example.com/org/project/src", t.TempDir()})
	require.ErrorContains(t, cmd.Execute(), "--root cannot be combined with a path in the URL")
}

func TestSetupCloneCmd_RootNeedsALocalRepoThatHoldsIt(t *testing.T) {
	repo, _ := helperAuth(t)
	cmd := newCloneCli(repo).setupCloneCmd()
	cmd.SetArgs([]string{"--root", "src", "http://example.com/org/project", t.TempDir()})
	require.ErrorContains(t, cmd.Execute(), "cannot hold a working root", "the flag reaches the usecase")
}

func TestLockPathLabel(t *testing.T) {
	plain := t.TempDir()
	require.Equal(t, "src/a.png", lockPathLabel(plain, "src/a.png"))

	root := t.TempDir()
	wr, err := domain.NewWorkingRoot("src")
	require.NoError(t, err)
	domain.SetWorkingRoot(root, wr)
	t.Cleanup(func() { domain.SetWorkingRoot(root, domain.WorkingRoot{}) })
	require.Equal(t, "a.png (src/a.png)", lockPathLabel(root, "src/a.png"))
	require.Equal(t, ". (src)", lockPathLabel(root, "src"))
	require.Equal(t, "/docs/a.png", lockPathLabel(root, "docs/a.png"))
}

// setupRootedRepo is a clone of src/ (nipa clone --root src) with the server
// sparse prefixes given.
func setupRootedRepo(t *testing.T, sparse []string) string {
	t.Helper()
	root := t.TempDir()
	lr := localrepo.NewLocalRepo()
	require.NoError(t, lr.Init(root))
	wr, err := domain.NewWorkingRoot("src")
	require.NoError(t, err)
	require.NoError(t, lr.SetWorkingRoot(wr))
	require.NoError(t, lr.SaveConfig(domain.Config{Url: "http://example.com/org/project", Branch: "main", Sparse: sparse}))
	require.NoError(t, lr.Close())
	t.Cleanup(func() { domain.SetWorkingRoot(root, domain.WorkingRoot{}) })
	return root
}

func TestSetupSparseListCmd_Rooted(t *testing.T) {
	root := setupRootedRepo(t, []string{"src"})
	out, err := runCmdInDir(t, root, newSparseCli(t, &fakeUpdateClient{}).setupSparseCheckoutCmd(), "list")
	require.NoError(t, err)
	require.Equal(t, "root: src/ (prefixes are relative to it)\nsparse checkout disabled (full checkout)\n", out)

	root = setupRootedRepo(t, []string{"src/lib", "src/tools"})
	out, err = runCmdInDir(t, root, newSparseCli(t, &fakeUpdateClient{}).setupSparseCheckoutCmd(), "list")
	require.NoError(t, err)
	require.Equal(t, "root: src/ (prefixes are relative to it)\nlib\ntools\n", out)
}

func TestSetupSparseAddCmd_Rooted(t *testing.T) {
	root := setupRootedRepo(t, []string{"src/lib"})
	_, err := runCmdInDir(t, root, newSparseCli(t, &fakeUpdateClient{}).setupSparseCheckoutCmd(), "add", "tools")
	require.NoError(t, err)
	require.Equal(t, []string{"src/lib", "src/tools"}, loadSparseConfig(t, root).Sparse, "prefixes are stored as server paths")
}

func TestWriteStatus_Root(t *testing.T) {
	cmd := newStageCli().setupStatusCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	writeStatus(cmd, &domain.Status{Branch: "main", Root: "src", Modified: []string{"a.go"}})
	require.Equal(t, "On branch main\nRoot: src/\nM  a.go\n", buf.String())
}

func TestProvenance_RootedIsRefusedBeforeTheCloneIsOpen(t *testing.T) {
	root := setupRootedRepo(t, []string{"src"})
	// A new process: nothing has opened the clone yet.
	domain.SetWorkingRoot(root, domain.WorkingRoot{})
	writeFile(t, root, provenance.FileName, "version: 1\n")
	writeFile(t, root, "a.txt", "a\n")

	_, err := runCmdInDir(t, root, newProvenanceCmd(), "show", "a.txt")
	require.ErrorContains(t, err, "re-rooted working copy", "a root-folder file is not the project's provenance")

	require.NoError(t, os.Remove(filepath.Join(root, provenance.FileName)))
	domain.SetWorkingRoot(root, domain.WorkingRoot{})
	_, err = runCmdInDir(t, root, newProvenanceCmd(), "init")
	require.ErrorContains(t, err, "re-rooted working copy")
	_, err = os.Stat(filepath.Join(root, provenance.FileName))
	require.ErrorIs(t, err, os.ErrNotExist, "init writes nothing into the root folder")
	require.Empty(t, stagedPaths(t, root))

	domain.SetWorkingRoot(root, domain.WorkingRoot{})
	_, err = runCmdInDir(t, root, newProvenanceCmd(), "report")
	require.ErrorContains(t, err, "re-rooted working copy", "report refuses like show, set and init")
}
