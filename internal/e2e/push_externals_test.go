package e2e

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	serverDomain "github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/grpc/pb"
)

// The server-side externals checks (docs/EXTERNALS.md 4.9): hand-built pushes
// stand for clients without the boundary rule, so nothing on the client side
// stops the change before the server.

const externalsPin = "commit=4fz1k9q2ab optional"

// storedFile returns the stored row (with chunks) of a file at the head of
// branch.
func (e *strategyEnv) storedFile(t *testing.T, branch, path string) *serverDomain.File {
	t.Helper()
	root, err := e.grpcClient.GetTreeNodeManifest(e.ctx, e2eOrgSlug, e2eProjectSlug, branch, nil)
	require.NoError(t, err)
	node := root
	parts := strings.Split(path, "/")
	for _, dir := range parts[:len(parts)-1] {
		var next *serverDomain.TreeNode
		for _, child := range node.TreeChildren {
			if child.Name == dir {
				next = child
			}
		}
		require.NotNil(t, next, "folder %q of %q", dir, path)
		node = next
	}
	for _, f := range node.FileChildren {
		if f.Name == parts[len(parts)-1] {
			return f
		}
	}
	require.Failf(t, "file not found", "%q", path)
	return nil
}

// rawPushContent pushes, by hand, the stored content of file under path: its
// chunks are already uploaded, so no client-side check runs.
func (e *strategyEnv) rawPushContent(t *testing.T, branch, path string, file *serverDomain.File) error {
	t.Helper()
	id := branchHeadCommit(t, e.dbConn, branch).ID.Base36()
	pf := &pb.PushFile{Path: path, Mode: pb.FileMode_FILE_MODE_READ_WRITE, SizeBytes: file.SizeBytes,
		FileHash: file.Hash.String(), Encoding: file.Encoding}
	for _, c := range file.Chunks {
		pf.ChunkHashes = append(pf.ChunkHashes, c.Hash.String())
	}
	_, err := e.rpc.Push(e.adminCtx, &pb.PushRequest{Context: e.project, Branch: branch, Message: "raw push",
		BaseCommitId: &id, Files: []*pb.PushFile{pf}})
	return err
}

func requireRefused(t *testing.T, err error, code codes.Code, want ...string) {
	t.Helper()
	require.Error(t, err)
	require.Equal(t, code, status.Code(err), err.Error())
	for _, w := range want {
		require.Contains(t, status.Convert(err).Message(), w)
	}
}

func TestEndToEnd_PushRefusesPathsInsideExternals(t *testing.T) {
	t.Parallel()
	env := setupStrategyEnv(t)
	env.commit(t, env.mainDir, ".nipaexternals", "vendor/ext  /"+e2eOrgSlug+"/engine  "+externalsPin+"\n", "declare")
	declared := branchHeadCommit(t, env.dbConn, "main")

	for _, files := range [][]string{{"vendor/ext/a.txt"}, {"vendor/ext"}, {"ok.txt", "vendor/ext/deep/b.bin"}} {
		_, err := env.rawPush(t, "main", files, nil)
		requireRefused(t, err, codes.InvalidArgument, `is inside external "vendor/ext" declared in .nipaexternals`)
		require.Equal(t, declared.ID, branchHeadCommit(t, env.dbConn, "main").ID, "a refused push must not move the branch")
	}
	_, err := env.rawPush(t, "main", []string{"vendor/ext/a.txt"}, nil)
	require.Contains(t, status.Convert(err).Message(), `path "vendor/ext/a.txt" is inside external "vendor/ext" declared in .nipaexternals`)

	// A sibling with the same prefix is not inside it.
	_, err = env.rawPush(t, "main", []string{"vendor/extfoo/a.txt"}, nil)
	require.NoError(t, err)

	// Removing the declaration frees the path in the same push.
	_, err = env.rawPush(t, "main", []string{"vendor/ext/a.txt"}, []string{".nipaexternals"})
	require.NoError(t, err)
	files, _ := env.treePaths(t, "main")
	require.Equal(t, []string{"vendor/ext/a.txt", "vendor/extfoo/a.txt"}, files)

	// Declaring an external over tracked files is refused only for writes:
	// removing them is always allowed.
	fresh := cloneWorktree(t, env.grpcClient, env.auth, env.host, "main")
	env.commit(t, fresh, ".nipaexternals", "vendor/ext  ../engine  "+externalsPin+"\n", "declare again")
	_, err = env.rawPush(t, "main", nil, []string{"vendor/ext/a.txt"})
	require.NoError(t, err)
}

func TestEndToEnd_PushRefusesMalformedExternals(t *testing.T) {
	t.Parallel()
	env := setupStrategyEnv(t)
	for name, tc := range map[string]struct {
		content string
		want    string
	}{
		"conflict markers": {"a  ../a  " + externalsPin + "\n<<<<<<< ours\n", ".nipaexternals:2: conflict marker"},
		"duplicate path":   {"a  ../a  " + externalsPin + "\na  ../b  " + externalsPin + "\n", `.nipaexternals:2: duplicate external path "a"`},
	} {
		path := strings.ReplaceAll(name, " ", "-") + ".txt"
		env.commit(t, env.mainDir, path, tc.content, "store "+name)
		before := branchHeadCommit(t, env.dbConn, "main")
		err := env.rawPushContent(t, "main", ".nipaexternals", env.storedFile(t, "main", path))
		requireRefused(t, err, codes.InvalidArgument, tc.want)
		require.Equal(t, before.ID, branchHeadCommit(t, env.dbConn, "main").ID, name)
	}
	// The same bytes, well-formed, pass.
	env.commit(t, env.mainDir, "good.txt", "a  ../a  "+externalsPin+"\n", "store good")
	require.NoError(t, env.rawPushContent(t, "main", ".nipaexternals", env.storedFile(t, "main", "good.txt")))
}

// TestEndToEnd_MergeRequestRefusesFilesInsideExternals merges a branch that
// added files where the target since declared an external: every strategy
// that builds a tree refuses it.
func TestEndToEnd_MergeRequestRefusesFilesInsideExternals(t *testing.T) {
	t.Parallel()
	env := setupStrategyEnv(t)
	env.commit(t, env.mainDir, "keep.txt", "keep\n", "seed main")
	featureDir := env.branch(t, "feature")
	env.commit(t, featureDir, "vendor/ext/a.txt", "a\n", "feature adds a vendored file")
	env.commit(t, env.mainDir, ".nipaexternals", "vendor/ext  ../engine  "+externalsPin+"\n", "main declares the external")
	before := branchHeadCommit(t, env.dbConn, "main")

	number := env.createMR(t, "feature", "Files inside an external")
	for _, strategy := range []string{"merge", "squash", "rebase"} {
		_, err := env.merge(t, number, strategy, false)
		requireRefused(t, err, codes.FailedPrecondition, "cannot merge: ", `path "vendor/ext/a.txt" is inside external "vendor/ext" declared in .nipaexternals`)
		require.Equal(t, before.ID, branchHeadCommit(t, env.dbConn, "main").ID, "%s must not land", strategy)
	}
}

// TestEndToEnd_MergeRequestRefusesFilesInsideExternalsIgnoringCase is the
// same with a path that differs from the declared one only in case.
func TestEndToEnd_MergeRequestRefusesFilesInsideExternalsIgnoringCase(t *testing.T) {
	t.Parallel()
	env := setupStrategyEnv(t)
	env.commit(t, env.mainDir, "keep.txt", "keep\n", "seed main")
	featureDir := env.branch(t, "feature")
	env.commit(t, featureDir, "Vendor/EXT/a.txt", "a\n", "feature adds a vendored file")
	env.commit(t, env.mainDir, ".nipaexternals", "vendor/ext  ../engine  "+externalsPin+"\n", "main declares the external")
	before := branchHeadCommit(t, env.dbConn, "main")

	number := env.createMR(t, "feature", "Files inside an external")
	for _, strategy := range []string{"merge", "squash", "rebase"} {
		_, err := env.merge(t, number, strategy, false)
		requireRefused(t, err, codes.FailedPrecondition, "cannot merge: ", `path "Vendor/EXT/a.txt" is inside external "vendor/ext" declared in .nipaexternals`)
		require.Equal(t, before.ID, branchHeadCommit(t, env.dbConn, "main").ID, "%s must not land", strategy)
	}
}

// TestEndToEnd_MergeRequestChecksTheTextMergedExternals merges two branches
// that both edited .nipaexternals: the text merge is clean, and its result,
// stored but not recorded yet, is what the check parses.
func TestEndToEnd_MergeRequestChecksTheTextMergedExternals(t *testing.T) {
	t.Parallel()
	line := func(path, url string) string { return path + "  " + url + "  " + externalsPin }
	base := []string{line("a", "../a"), "# keep", "# these", "# lines", line("z", "../z")}
	write := func(lines []string) string { return strings.Join(lines, "\n") + "\n" }

	t.Run("a merged duplicate is refused", func(t *testing.T) {
		t.Parallel()
		env := setupStrategyEnv(t)
		env.commit(t, env.mainDir, ".nipaexternals", write(base), "seed")
		featureDir := env.branch(t, "feature")
		env.commit(t, featureDir, ".nipaexternals", write([]string{base[0], line("dup", "../one"), base[1], base[2], base[3], base[4]}), "feature adds dup")
		env.commit(t, env.mainDir, ".nipaexternals", write(append(append([]string{}, base...), line("dup", "../two"))), "main adds dup")
		before := branchHeadCommit(t, env.dbConn, "main")

		number := env.createMR(t, "feature", "Duplicate external")
		for _, strategy := range []string{"merge", "squash", "rebase"} {
			_, err := env.merge(t, number, strategy, false)
			requireRefused(t, err, codes.FailedPrecondition, "cannot merge: .nipaexternals:", `duplicate external path "dup"`)
			require.Equal(t, before.ID, branchHeadCommit(t, env.dbConn, "main").ID, "%s must not land", strategy)
		}
	})

	t.Run("a merged valid file lands and declares", func(t *testing.T) {
		t.Parallel()
		env := setupStrategyEnv(t)
		env.commit(t, env.mainDir, ".nipaexternals", write(base), "seed")
		featureDir := env.branch(t, "feature")
		env.commit(t, featureDir, ".nipaexternals", write([]string{base[0], line("b", "../b"), base[1], base[2], base[3], base[4]}), "feature adds b")
		env.commit(t, env.mainDir, ".nipaexternals", write(append(append([]string{}, base...), line("y", "../y"))), "main adds y")

		number := env.createMR(t, "feature", "Two externals")
		_, err := env.merge(t, number, "merge", false)
		require.NoError(t, err)
		_, err = env.rawPush(t, "main", []string{"b/x.txt"}, nil)
		requireRefused(t, err, codes.InvalidArgument, `path "b/x.txt" is inside external "b"`)
		_, err = env.rawPush(t, "main", []string{"y/x.txt"}, nil)
		requireRefused(t, err, codes.InvalidArgument, `path "y/x.txt" is inside external "y"`)
	})
}
