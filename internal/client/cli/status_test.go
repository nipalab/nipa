package cli

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/client/localrepo"
	serverDomain "github.com/nipalab/nipa/internal/domain"
)

func TestSetupStatusCmd_ShowsAllSections(t *testing.T) {
	base := &serverDomain.TreeNode{
		Hash: serverDomain.Hash{0x01},
		Name: "root",
		FileChildren: []*serverDomain.File{
			{Name: "tracked.txt", Hash: fileHash(t, "hello world"), SizeBytes: int64(len("hello world")), Chunks: chunksOf(t, "hello world")},
			{Name: "modified.txt", Hash: fileHash(t, "orig"), SizeBytes: int64(len("orig")), Chunks: chunksOf(t, "orig")},
			{Name: "missing.txt", Hash: fileHash(t, "gone"), SizeBytes: int64(len("gone")), Chunks: chunksOf(t, "gone")},
		},
	}
	root := setupRepoWithTree(t, "main", base)
	writeFile(t, root, "tracked.txt", "hello world")
	writeFile(t, root, "modified.txt", "changed")
	writeFile(t, root, "new.txt", "untracked")
	stagePath(t, root, "staged.txt")
	writeFile(t, root, "staged.txt", "ready to push")
	cli := newStageCli()

	out, err := runCmdInDir(t, root, cli.setupStatusCmd())
	require.NoError(t, err)
	require.Equal(t, "On branch main\nA  staged.txt\nM  modified.txt\n?  new.txt\n!  missing.txt\n", out)
}

func TestSetupStatusCmd_Subdirectory(t *testing.T) {
	root := setupRepo(t, "main")
	writeFile(t, root, "src/a.txt", "a")
	stagePath(t, root, "src/a.txt")
	cli := newStageCli()

	sub := root + "/src"
	out, err := runCmdInDir(t, sub, cli.setupStatusCmd())
	require.NoError(t, err)
	require.Equal(t, "On branch main\nA  src/a.txt\n", out, "paths are reported relative to the repository root")
}

func TestSetupStatusCmd_Clean(t *testing.T) {
	root := setupRepo(t, "main")
	cli := newStageCli()

	out, err := runCmdInDir(t, root, cli.setupStatusCmd())
	require.NoError(t, err)
	require.Equal(t, "On branch main\n", out)
}

func TestSetupStatusCmd_NotARepo(t *testing.T) {
	dir := t.TempDir()
	cli := newStageCli()

	_, err := runCmdInDir(t, dir, cli.setupStatusCmd())
	require.Error(t, err)
	require.Equal(t, "not a nipa repository (or any of the parent directories)", err.Error())
}

func TestSetupStatusCmd_ShowsMergeConflicts(t *testing.T) {
	root := setupRepo(t, "main")
	lr := localrepo.NewLocalRepo()
	require.NoError(t, lr.Init(root))
	defer func() { _ = lr.Close() }()
	require.NoError(t, lr.SaveMergeState(&domain.MergeState{
		SourceBranch:     "feature",
		SourceCommitID:   "f1",
		SourceCommitHash: "src-hash",
		BaseCommitID:     "b1",
		BaseTreeHash:     "base-hash",
		Conflicts:        []string{"a.txt", "src/b.txt"},
	}))
	cli := newStageCli()

	out, err := runCmdInDir(t, root, cli.setupStatusCmd())
	require.NoError(t, err)
	require.Equal(t, "On branch main\nC  a.txt\nC  src/b.txt\n", out)
}

func TestSetupStatusCmd_NoConflictsWhenNoMerge(t *testing.T) {
	root := setupRepo(t, "main")
	cli := newStageCli()

	out, err := runCmdInDir(t, root, cli.setupStatusCmd())
	require.NoError(t, err)
	require.Equal(t, "On branch main\n", out)
}

func TestSetupStatusCmd_DetachedTag(t *testing.T) {
	root := setupRepo(t, "main")
	lr := localrepo.NewLocalRepo()
	require.NoError(t, lr.Init(root))
	require.NoError(t, lr.SaveConfig(domain.Config{
		Url: "http://example.com/org/project", Branch: "main",
		Head: &domain.HeadRef{Kind: domain.HeadKindTag, Name: "v1.0.0"},
	}))
	require.NoError(t, lr.Close())
	cli := newStageCli()

	out, err := runCmdInDir(t, root, cli.setupStatusCmd())
	require.NoError(t, err)
	require.Equal(t, "HEAD detached at tag \"v1.0.0\"\n", out)

	jsonOut, err := runCmdInDir(t, root, cli.setupStatusCmd(), "--json")
	require.NoError(t, err)
	require.JSONEq(t, `{"branch":"main","head":{"kind":"tag","name":"v1.0.0"},"staged":[],"deleted":[],"modified":[],"untracked":[],"missing":[],"conflicts":[]}`, jsonOut)
}

func TestSetupStatusCmd_WarnsOnBrokenExternalsFile(t *testing.T) {
	root := setupRepo(t, "main")
	writeFile(t, root, ".nipaexternals", "lib ../lib\n<<<<<<< ours\n")
	writeFile(t, root, "nested/.nipa/config", "{}")
	writeFile(t, root, "nested/inner.txt", "not the parent's")

	out, err := runCmdInDir(t, root, newStageCli().setupStatusCmd())
	require.NoError(t, err)
	require.Contains(t, out, "warning: ignoring the declared externals: .nipaexternals:2: conflict marker")
	require.Contains(t, out, "?  .nipaexternals\n")
	require.NotContains(t, out, "nested/inner.txt")
}
