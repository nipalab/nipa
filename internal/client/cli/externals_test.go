package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/client/localrepo"
	"github.com/nipalab/nipa/internal/client/output"
	"github.com/nipalab/nipa/internal/client/usecase"
	serverDomain "github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/snow"
)

// fakeExtServer is an external's server: the update fake plus the repo
// calls a clone needs.
type fakeExtServer struct {
	*fakeUpdateClient
}

func (f *fakeExtServer) GetDefaultBranch(_ context.Context, _, _ string) (*serverDomain.Branch, error) {
	if f.branchErr != nil {
		return nil, f.branchErr
	}
	return &serverDomain.Branch{Name: "main", CommitID: f.head}, nil
}

func (f *fakeExtServer) ListBranches(context.Context, string, string) ([]*serverDomain.Branch, error) {
	return nil, nil
}

func (f *fakeExtServer) CreateBranch(context.Context, string, string, string, string, string, string) (*serverDomain.Branch, error) {
	return nil, nil
}

func (f *fakeExtServer) DeleteBranch(context.Context, string, string, string) error { return nil }

func (f *fakeExtServer) GetCommitLog(context.Context, string, string, string, *snow.ID, int) ([]*serverDomain.CommitLogEntry, error) {
	return nil, nil
}

type externalsCliFixture struct {
	t      *testing.T
	root   string
	server *fakeExtServer
	cli    *Cli
}

// newExternalsCli opens a parent working copy in a temp folder (the current
// directory for the test) with an externals usecase over a fake server.
func newExternalsCli(t *testing.T) *externalsCliFixture {
	t.Helper()
	root := t.TempDir()
	lr := localrepo.NewLocalRepo()
	require.NoError(t, lr.Init(root))
	require.NoError(t, lr.SaveConfig(domain.Config{Url: "http://example.com/org/parent", Branch: "main"}))
	require.NoError(t, lr.Close())
	t.Chdir(root)
	head := snow.ID(77)
	server := &fakeExtServer{fakeUpdateClient: &fakeUpdateClient{head: &head}}
	auth := usecase.NewAuth(fakeExecutor{}, &fakeStorage{token: signTestJWT(t)}, &fakeInput{})
	x := usecase.NewExternals(
		func() usecase.ExternalsLocalRepo { return localrepo.NewLocalRepo() },
		func(context.Context, string) (*usecase.ExternalsConn, error) {
			return &usecase.ExternalsConn{Client: server, Auth: auth}, nil
		})
	updater := usecase.NewUpdate(auth, server.fakeUpdateClient, localrepo.NewLocalRepo())
	container := &fakeUsecaseContainer{auth: auth, update: updater, externals: x}
	return &externalsCliFixture{t: t, root: root, server: server, cli: NewCli(container, &fakeConnector{})}
}

func (fx *externalsCliFixture) run(args ...string) (string, string, error) {
	fx.t.Helper()
	cmd := fx.cli.setupExternalsCmd()
	return runCobra(cmd, args...)
}

func runCobra(cmd *cobra.Command, args ...string) (string, string, error) {
	var stdout, stderr bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return stdout.String(), stderr.String(), err
}

func (fx *externalsCliFixture) write(content string) {
	fx.t.Helper()
	require.NoError(fx.t, os.WriteFile(filepath.Join(fx.root, ".nipaexternals"), []byte(content), 0o644))
}

func TestExternalsCmd_Lifecycle(t *testing.T) {
	fx := newExternalsCli(t)
	head := snow.ID(77).Base36()

	out, _, err := fx.run()
	require.NoError(t, err)
	require.Equal(t, "No externals.\n", out)

	out, _, err = fx.run("add", "lib", "../lib", "--sparse", "src")
	require.NoError(t, err, out)
	require.Contains(t, out, "external lib: cloned at "+head)
	require.Contains(t, out, "Added external lib (commit "+head+"); .nipaexternals is staged")
	data, err := os.ReadFile(filepath.Join(fx.root, ".nipaexternals"))
	require.NoError(t, err)
	require.Equal(t, "lib ../lib commit="+head+" branch=main sparse=src\n", string(data))

	out, _, err = fx.run("list")
	require.NoError(t, err)
	require.Contains(t, out, "PATH")
	require.Contains(t, out, "lib   ../lib  commit "+head)
	require.Contains(t, out, "ok")

	out, _, err = fx.run("list", "--json")
	require.NoError(t, err)
	var list output.ExternalsList
	require.NoError(t, json.Unmarshal([]byte(out), &list))
	require.Len(t, list.Externals, 1)
	require.Equal(t, "ok", list.Externals[0].State)
	require.Equal(t, "http://example.com/org/lib", list.Externals[0].Resolved)

	require.NoError(t, os.WriteFile(filepath.Join(fx.root, "lib", "new.txt"), []byte("x"), 0o644))
	out, _, err = fx.run("--status")
	require.NoError(t, err)
	require.Contains(t, out, "modified")
	require.Contains(t, out, "lib:\n  ?  new.txt")
	require.NoError(t, os.Remove(filepath.Join(fx.root, "lib", "new.txt")))

	out, _, err = fx.run("sync")
	require.NoError(t, err)
	require.Equal(t, "external lib: up to date\n", out)
	out, _, err = fx.run("sync", "--externals=none")
	require.NoError(t, err)
	require.Empty(t, out)
	_, _, err = fx.run("sync", "--no-externals", "--externals=all")
	require.ErrorContains(t, err, "--no-externals cannot be combined")
	_, _, err = fx.run("sync", "--externals=bogus")
	require.ErrorContains(t, err, "invalid --externals value")

	out, _, err = fx.run("pin")
	require.NoError(t, err)
	require.Equal(t, "external lib: already pinned\n", out)
	out, _, err = fx.run("bump")
	require.NoError(t, err)
	require.Contains(t, out, "external lib: already pinned (head of main)")

	next := snow.ID(78)
	fx.server.head = &next
	out, _, err = fx.run("bump", "lib")
	require.NoError(t, err, out)
	require.Contains(t, out, "external lib: pinned to "+next.Base36())
	require.Contains(t, out, "external lib: switched to "+next.Base36())

	out, _, err = fx.run("remove", "lib")
	require.NoError(t, err)
	require.Equal(t, "external lib: removed\n", out)
	require.NoDirExists(t, filepath.Join(fx.root, "lib"))
	_, _, err = fx.run("remove", "lib")
	require.ErrorContains(t, err, "not an external")
}

func TestExternalsCmd_FailuresExitOne(t *testing.T) {
	fx := newExternalsCli(t)
	fx.write("lib ../lib commit=5\nok ../ok commit=6\n")
	fx.server.manifestErr = errors.New("no permission")
	out, stderr, err := fx.run("sync")
	require.ErrorIs(t, err, ErrExitCode)
	require.Equal(t, 1, ExitCode(err))
	require.Contains(t, out, "external lib: error: no permission")
	require.Contains(t, stderr, "2 externals not synced: lib: no permission; ok: no permission")

	out, _, err = fx.run("pin")
	require.ErrorIs(t, err, ErrExitCode)
	require.Contains(t, out, "external lib: error: not checked out")

	fx.server.branchErr = errors.New("offline")
	_, _, err = fx.run("add", "x", "../x")
	require.ErrorContains(t, err, "offline")
	_, _, err = fx.run("bump", "nope")
	require.ErrorContains(t, err, "not an external")

	fx.write("broken\n")
	_, _, err = fx.run("list")
	require.Error(t, err)
	fx.write("lib ../lib commit=5 future=1\n")
	_, stderr, err = fx.run("list")
	require.NoError(t, err)
	require.Contains(t, stderr, "warning: .nipaexternals:1: unknown option")
}

func TestExternalsCmd_AddPartialFailure(t *testing.T) {
	fx := newExternalsCli(t)
	fx.server.manifestErr = errors.New("disk full")
	out, stderr, err := fx.run("add", "lib", "../lib", "--commit", "9")
	require.ErrorIs(t, err, ErrExitCode)
	require.Contains(t, out, "Added external lib (commit 9)")
	require.Contains(t, stderr, "1 external not synced")
}

func TestExternalsCmd_NotAvailable(t *testing.T) {
	c := NewCli(&fakeUsecaseContainer{}, &fakeConnector{})
	for _, args := range [][]string{{}, {"add", "a", "b"}, {"remove", "a"}, {"sync"}, {"pin"}, {"bump"}} {
		_, _, err := runCobra(c.setupExternalsCmd(), args...)
		require.ErrorContains(t, err, "not available", args)
	}
	cmd := &cobra.Command{}
	require.NoError(t, c.syncExternalsAfter(cmd, t.TempDir(), usecase.ExternalsDefault, false))
}

func TestExternalsCmd_OutsideWorkingCopy(t *testing.T) {
	fx := newExternalsCli(t)
	t.Chdir(t.TempDir())
	for _, args := range [][]string{{}, {"add", "a", "b"}, {"remove", "a"}, {"sync"}, {"pin"}, {"bump"}} {
		_, _, err := fx.run(args...)
		require.Error(t, err, args)
	}
}

func TestStatusCmd_ExternalsSection(t *testing.T) {
	fx := newExternalsCli(t)
	fx.write("lib ../lib commit=5\nopt ../opt commit=6 optional\n")
	_, _, err := fx.run("sync")
	require.NoError(t, err)

	out, _, err := runCobra(fx.cli.setupStatusCmd())
	require.NoError(t, err)
	require.Contains(t, out, "Externals:\n  opt: optional (not checked out")
	require.NotContains(t, out, "  lib:")

	require.NoError(t, os.WriteFile(filepath.Join(fx.root, "lib", "x.txt"), []byte("x"), 0o644))
	out, _, err = runCobra(fx.cli.setupStatusCmd(), "--externals")
	require.NoError(t, err)
	require.Contains(t, out, "  lib: modified\n    ?  x.txt")

	out, _, err = runCobra(fx.cli.setupStatusCmd(), "--json")
	require.NoError(t, err)
	var st output.Status
	require.NoError(t, json.Unmarshal([]byte(out), &st))
	require.Len(t, st.Externals, 1)
	require.Equal(t, "opt", st.Externals[0].Path)

	fx.write("broken\n")
	_, stderr, err := runCobra(fx.cli.setupStatusCmd())
	require.NoError(t, err)
	require.Contains(t, stderr, "warning: externals:")
}

func TestUpdateAndSwitchCmd_SyncExternals(t *testing.T) {
	fx := newExternalsCli(t)
	fx.write("lib ../lib commit=5\n")
	out, _, err := runCobra(fx.cli.setupUpdateCmd())
	require.NoError(t, err, out)
	require.Contains(t, out, "external lib: cloned at 5")

	out, _, err = runCobra(fx.cli.setupUpdateCmd(), "--no-externals")
	require.NoError(t, err)
	require.NotContains(t, out, "external lib")
	_, _, err = runCobra(fx.cli.setupUpdateCmd(), "--externals=nope")
	require.Error(t, err)

	fx.server.commitTree = &serverDomain.TreeNode{Name: "root"}
	out, _, err = runCobra(fx.cli.setupSwitchCmd(), "--commit", "9")
	require.NoError(t, err, out)
	require.Contains(t, out, "external lib: up to date")
	fx.server.tagInfo = &domain.Tag{Name: "v1", CommitID: "9"}
	out, _, err = runCobra(fx.cli.setupSwitchCmd(), "--tag", "v1")
	require.NoError(t, err, out)
	require.Contains(t, out, "external lib: up to date")
	out, _, err = runCobra(fx.cli.setupSwitchCmd(), "dev")
	require.NoError(t, err, out)
	require.Contains(t, out, "external lib: up to date")
	_, _, err = runCobra(fx.cli.setupSwitchCmd(), "dev", "--externals=x")
	require.Error(t, err)
}

func TestWarnUnpinnedExternals(t *testing.T) {
	root := t.TempDir()
	cmd := &cobra.Command{}
	var stderr bytes.Buffer
	cmd.SetErr(&stderr)
	warnUnpinnedExternals(cmd, root)
	require.Empty(t, stderr.String())
	require.NoError(t, os.WriteFile(filepath.Join(root, ".nipaexternals"), []byte("a ../a tag=v1\n"), 0o644))
	warnUnpinnedExternals(cmd, root)
	require.Equal(t, "warning: 1 external is not pinned; the tag will not reproduce them (a)\n", stderr.String())
	stderr.Reset()
	require.NoError(t, os.WriteFile(filepath.Join(root, ".nipaexternals"), []byte("a ../a tag=v1\nb ../b branch=main float\n"), 0o644))
	warnUnpinnedExternals(cmd, root)
	require.True(t, strings.HasPrefix(stderr.String(), "warning: 2 externals are not pinned"))
}

func TestExternalStateText(t *testing.T) {
	require.Equal(t, "ok", externalStateText(domain.ExternalInfo{State: "ok"}))
	require.Equal(t, "error (x)", externalStateText(domain.ExternalInfo{State: "error", Detail: "x"}))
	require.Equal(t, "branch main (floating)", describeEntryPin("", "", "main", true))
}
