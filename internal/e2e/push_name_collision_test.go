package e2e

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/nipalab/nipa/internal/client/localrepo"
	clientusecase "github.com/nipalab/nipa/internal/client/usecase"
	serverDomain "github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/repository/sqlite"
	"github.com/nipalab/nipa/internal/snow"
	"github.com/nipalab/nipa/internal/treehash"
	serverUsecase "github.com/nipalab/nipa/internal/usecase"
)

var collisionBase = []string{
	"Assets/Logo.txt",
	"Readme.md",
	"docs/Guide.md",
}

// TestEndToEnd_PushRejectsNameCollisions drives the server with hand-built
// pushes that would put two names differing only by letter case or Unicode
// composition into one folder. Each is a user error naming both paths, and
// nothing is written; a case-only rename in one push lands.
func TestEndToEnd_PushRejectsNameCollisions(t *testing.T) {
	t.Parallel()
	env := setupStrategyEnv(t)
	_, err := env.rawPushOnto(t, "main", nil, collisionBase, nil)
	require.NoError(t, err)

	cases := []struct {
		name  string
		files []string
		want  string
	}{
		{name: "file and file", files: []string{"README.md"}, want: `"README.md" and "Readme.md"`},
		{name: "file and folder", files: []string{"assets"}, want: `"Assets" and "assets"`},
		{name: "folder and folder", files: []string{"ASSETS/x.txt"}, want: `"ASSETS" and "Assets"`},
		{name: "nested", files: []string{"docs/guide.md"}, want: `"docs/Guide.md" and "docs/guide.md"`},
		{name: "two new names", files: []string{"n/\u00e9", "n/e\u0301"}, want: `"n/e\u0301" and "n/\u00e9"`},
	}
	before := branchHeadCommit(t, env.dbConn, "main")
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := env.rawPush(t, "main", tc.files, nil)
			require.Error(t, err)
			require.Equal(t, codes.InvalidArgument, status.Code(err), err.Error())
			require.Contains(t, status.Convert(err).Message(), serverDomain.NameCollisionMessage)
			require.Contains(t, status.Convert(err).Message(), tc.want)
			require.Equal(t, before.ID, branchHeadCommit(t, env.dbConn, "main").ID, "a refused push must not move the branch")
		})
	}

	// Case-only renames of a file and a folder in one push each.
	_, err = env.rawPush(t, "main", []string{"README.md"}, []string{"Readme.md"})
	require.NoError(t, err)
	_, err = env.rawPush(t, "main", []string{"assets/Logo.txt"}, []string{"Assets/Logo.txt"})
	require.NoError(t, err)
	files, _ := env.treePaths(t, "main")
	require.Equal(t, []string{"README.md", "assets/Logo.txt", "docs/Guide.md"}, files)
	cloneWorktree(t, env.grpcClient, env.auth, env.host, "main")
}

// storeCommit writes, behind the usecases, a tree a push could store before
// its names were refused: empty files with these names (sorted) at the root.
func storeCommit(t *testing.T, env *strategyEnv, names ...string) {
	t.Helper()
	ctx := context.Background()
	org, err := sqlite.NewOrgRepository(env.dbConn).GetBySlug(ctx, e2eOrgSlug)
	require.NoError(t, err)
	project, err := sqlite.NewProjectRepository(env.dbConn).GetByOrgIDAndSlug(ctx, org.ID, e2eProjectSlug)
	require.NoError(t, err)
	branch, err := sqlite.NewBranchRepository(env.dbConn).GetBranchByName(ctx, project.ID, "main")
	require.NoError(t, err)
	admin, err := sqlite.NewUserRepository(env.dbConn).GetByEmail(ctx, e2eSuperAdminEmail)
	require.NoError(t, err)

	empty := treehash.FileHash(nil)
	var entries []treehash.FileEntry
	var rows []serverUsecase.PushFileRow
	for _, name := range names {
		entries = append(entries, treehash.FileEntry{Name: name, Mode: 0o644, Hash: empty})
		rows = append(rows, serverUsecase.PushFileRow{Name: name, Mode: 0o644, Encoding: "raw", Hash: empty})
	}
	rootHash := treehash.TreeHash(entries, nil)
	node, err := snow.NewNode(0)
	require.NoError(t, err)
	rootID := int64(1)
	req := serverUsecase.ApplyPushRequest{
		ProjectID:  project.ID,
		BranchID:   branch.ID,
		CommitID:   node.Generate(),
		CommitHash: treehash.CommitHashWithOrigin(rootHash, nil, "stored", ""),
		UserID:     admin.ID,
		Message:    "stored",
		Dirs:       []serverUsecase.PushDir{{ID: rootID, Hash: rootHash, Name: "root", Mode: 0o444, Files: rows}},
	}
	require.NoError(t, sqlite.NewPushRepository(env.dbConn).ApplyPush(ctx, req))
}

// TestEndToEnd_PreexistingNameCollision covers a collision stored before the
// rule: pushes that add no colliding name land, one that adds a third
// spelling is refused, and deleting one side repairs the folder.
func TestEndToEnd_PreexistingNameCollision(t *testing.T) {
	t.Parallel()
	env := setupStrategyEnv(t)
	storeCommit(t, env, "Foo.txt", "foo.txt")

	_, err := env.rawPush(t, "main", []string{"bar"}, nil)
	require.NoError(t, err, "an unrelated name next to the collision")
	_, err = env.rawPush(t, "main", []string{"Foo.txt"}, nil)
	require.NoError(t, err, "an edit of one side")

	_, err = env.rawPush(t, "main", []string{"FOO.txt"}, nil)
	require.Equal(t, codes.InvalidArgument, status.Code(err), "%v", err)
	require.Contains(t, status.Convert(err).Message(), `"FOO.txt" and "Foo.txt" and "foo.txt"`)

	_, err = env.rawPush(t, "main", nil, []string{"foo.txt"})
	require.NoError(t, err, "deleting one side repairs it")
	files, _ := env.treePaths(t, "main")
	require.Equal(t, []string{"Foo.txt", "bar"}, files)
	cloneWorktree(t, env.grpcClient, env.auth, env.host, "main")
}

// TestEndToEnd_MergeRequestNameCollision merges a branch that added foo.txt
// into a target that added Foo.txt. No path changed on both sides, so the
// three-way merge sees nothing; the tree builder refuses it for every
// strategy that builds a tree, as a user error naming both paths.
func TestEndToEnd_MergeRequestNameCollision(t *testing.T) {
	t.Parallel()
	env := setupStrategyEnv(t)
	env.commit(t, env.mainDir, "seed.txt", "s\n", "seed main")
	featureDir := env.branch(t, "feature")
	env.commit(t, featureDir, "img/foo.txt", "feature\n", "feature adds foo.txt")
	env.commit(t, env.mainDir, "img/Foo.txt", "main\n", "main adds Foo.txt")
	before := branchHeadCommit(t, env.dbConn, "main")

	number := env.createMR(t, "feature", "Name collision")
	for _, strategy := range []string{"merge", "squash", "rebase"} {
		_, err := env.merge(t, number, strategy, false)
		require.Equal(t, codes.InvalidArgument, status.Code(err), "%s: %v", strategy, err)
		require.Contains(t, status.Convert(err).Message(), "cannot merge: "+serverDomain.NameCollisionMessage, strategy)
		require.Contains(t, status.Convert(err).Message(), `"img/Foo.txt" and "img/foo.txt"`, strategy)
		require.Equal(t, before.ID, branchHeadCommit(t, env.dbConn, "main").ID, "%s must not land", strategy)
	}
	files, _ := env.treePaths(t, "main")
	require.Equal(t, []string{"img/Foo.txt", "seed.txt"}, files)
}

// TestEndToEnd_ClientRefusesNameCollision is the user's flow through the real
// client: add and push refuse a colliding name before anything is uploaded,
// and a case-only rename staged as a whole lands.
func TestEndToEnd_ClientRefusesNameCollision(t *testing.T) {
	t.Parallel()
	env := setupStrategyEnv(t)
	ctx := context.Background()
	dir := env.mainDir
	writeFile(t, dir, "art/Hero.txt", "h\n")
	addPaths(t, dir, ".")
	require.NoError(t, env.pusher.Run(ctx, dir, "seed"))
	seeded := branchHeadCommit(t, env.dbConn, "main")

	writeFile(t, dir, "art/hero.txt", "other\n")
	lr := localrepo.NewLocalRepo()
	wc, err := clientusecase.NewWorkingCopy(lr, dir)
	require.NoError(t, err)
	err = wc.Add(ctx, []string{"art/hero.txt"})
	_ = lr.Close()
	require.ErrorContains(t, err, "cannot add: "+serverDomain.NameCollisionMessage)
	require.ErrorContains(t, err, `"art/Hero.txt" and "art/hero.txt"`)

	// Staged behind add's back, push refuses it before the server sees it.
	stagePath(t, dir, "art/hero.txt")
	err = env.pusher.Run(ctx, dir, "collide")
	require.ErrorContains(t, err, "cannot push: "+serverDomain.NameCollisionMessage)
	require.ErrorContains(t, err, `"art/Hero.txt" and "art/hero.txt"`)
	require.Equal(t, seeded.ID, branchHeadCommit(t, env.dbConn, "main").ID)

	// The rename: the old name deleted and both staged.
	require.NoError(t, os.Remove(filepath.Join(dir, "art", "Hero.txt")))
	addPaths(t, dir, "art")
	require.NoError(t, env.pusher.Run(ctx, dir, "rename by case"))
	files, _ := env.treePaths(t, "main")
	require.Equal(t, []string{"art/hero.txt"}, files)
}

// TestEndToEnd_RevertRefusesNameCollision reverts the deletion of Hero.txt
// after hero.txt was added: restoring it would put both names in one
// folder, so the revert's push is refused and the branch does not move.
func TestEndToEnd_RevertRefusesNameCollision(t *testing.T) {
	t.Parallel()
	env := setupStrategyEnv(t)
	ctx := context.Background()
	dir := env.mainDir
	reverter := clientusecase.NewRevert(env.auth, env.grpcClient, localrepo.NewLocalRepo(), env.pusher)

	env.commit(t, dir, "art/Hero.txt", "h\n", "add Hero")
	env.remove(t, dir, "art/Hero.txt", "remove Hero")
	removal, _ := pinnedCommit(t, dir)
	env.commit(t, dir, "art/hero.txt", "new\n", "add hero")
	before := branchHeadCommit(t, env.dbConn, "main")

	_, err := reverter.Run(ctx, dir, removal, clientusecase.RevertOptions{})
	require.Error(t, err)
	require.ErrorContains(t, err, `"art/Hero.txt" and "art/hero.txt"`)
	require.Equal(t, before.ID, branchHeadCommit(t, env.dbConn, "main").ID)
}

// TestEndToEnd_PushRejectsNamesWindowsCannotStore drives the server with
// hand-built pushes: a new name Windows cannot store is refused and the branch
// does not move.
func TestEndToEnd_PushRejectsNamesWindowsCannotStore(t *testing.T) {
	t.Parallel()
	env := setupStrategyEnv(t)
	_, err := env.rawPushOnto(t, "main", nil, collisionBase, nil)
	require.NoError(t, err)
	before := branchHeadCommit(t, env.dbConn, "main")
	for path, want := range map[string]string{
		"src/aux.txt": `"src/aux.txt" is a reserved Windows device name`,
		"ab:c.txt":    `"ab:c.txt" contains ':'`,
		"q?/x.txt":    `"q?" contains '?'`,
	} {
		_, err := env.rawPush(t, "main", []string{path}, nil)
		require.Equal(t, codes.InvalidArgument, status.Code(err), "%v", err)
		require.Contains(t, status.Convert(err).Message(), serverDomain.UnportableNameMessage)
		require.Contains(t, status.Convert(err).Message(), want)
	}
	require.Equal(t, before.ID, branchHeadCommit(t, env.dbConn, "main").ID)
}

// TestEndToEnd_StoredNameWindowsCannotStore works on a project that holds
// aux.txt from before such names were refused. Windows leaves the file out of
// the working copy and refuses a merge that changes it; every other system
// has it as any file. On both, work on other files keeps it on the server.
func TestEndToEnd_StoredNameWindowsCannotStore(t *testing.T) {
	t.Parallel()
	windows := runtime.GOOS == "windows"
	env := setupStrategyEnv(t)
	storeCommit(t, env, "aux.txt", "readme.txt")
	requireFiles := func(branch string, want ...string) {
		t.Helper()
		files, _ := env.treePaths(t, branch)
		require.Equal(t, want, files)
	}
	requireClean := func(dir string) {
		t.Helper()
		lr := localrepo.NewLocalRepo()
		defer func() { _ = lr.Close() }()
		wc, err := clientusecase.NewWorkingCopy(lr, dir)
		require.NoError(t, err)
		st, err := wc.Status(env.ctx)
		require.NoError(t, err)
		require.Empty(t, st.Missing)
		require.Empty(t, st.Modified)
		require.Empty(t, st.Untracked)
		snapshot, err := lr.Snapshot()
		require.NoError(t, err)
		tracked := false
		for _, f := range snapshot.Files {
			tracked = tracked || f.Path == "aux.txt"
		}
		require.Equal(t, !windows, tracked)
	}

	dir := cloneWorktree(t, env.grpcClient, env.auth, env.host, "main")
	other := cloneWorktree(t, env.grpcClient, env.auth, env.host, "main")
	requireClean(dir)
	env.commit(t, dir, "readme.txt", "one\n", "edit")
	env.commit(t, dir, "src/a.txt", "a\n", "add")
	requireFiles("main", "aux.txt", "readme.txt", "src/a.txt")
	requireClean(dir)
	added, _ := pinnedCommit(t, dir)
	require.NoError(t, clientusecase.NewUpdate(env.auth, env.grpcClient, localrepo.NewLocalRepo()).Run(env.ctx, other))
	requireClean(other)

	// A merge and a revert that leave the file alone work everywhere.
	feature := env.branch(t, "feature")
	env.commit(t, feature, "src/b.txt", "b\n", "feature work")
	env.commit(t, dir, "readme.txt", "two\n", "main work")
	_, err := env.merger.Run(env.ctx, dir, "feature", clientusecase.MergeOptions{})
	require.NoError(t, err)
	requireFiles("main", "aux.txt", "readme.txt", "src/a.txt", "src/b.txt")
	requireClean(dir)
	reverter := clientusecase.NewRevert(env.auth, env.grpcClient, localrepo.NewLocalRepo(), env.pusher)
	_, err = reverter.Run(env.ctx, dir, added, clientusecase.RevertOptions{})
	require.NoError(t, err)
	requireFiles("main", "aux.txt", "readme.txt", "src/b.txt")
	requireClean(dir)

	// A merge that brings a change of the file: refused on Windows, and still
	// possible with a merge request.
	require.NoError(t, env.rawPushContent(t, "feature", "aux.txt", env.storedFile(t, "main", "readme.txt")))
	before := branchHeadCommit(t, env.dbConn, "main")
	_, err = env.merger.Run(env.ctx, dir, "feature", clientusecase.MergeOptions{NoFF: true})
	if windows {
		require.ErrorContains(t, err, "whose names Windows cannot store:\n  aux.txt")
		require.Equal(t, before.ID, branchHeadCommit(t, env.dbConn, "main").ID)
		requireClean(dir)
		_, err = env.merge(t, env.createMR(t, "feature", "Change aux.txt"), "merge", false)
	}
	require.NoError(t, err)
	require.Equal(t, env.storedFile(t, "main", "readme.txt").Hash, env.storedFile(t, "main", "aux.txt").Hash)
	require.NoError(t, clientusecase.NewUpdate(env.auth, env.grpcClient, localrepo.NewLocalRepo()).Run(env.ctx, dir))
	requireClean(dir)
}
