package usecase

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/client/localrepo"
)

func renameIn(t *testing.T, root, from, to string) {
	t.Helper()
	require.NoError(t, os.Rename(filepath.Join(root, filepath.FromSlash(from)), filepath.Join(root, filepath.FromSlash(to))))
}

// needCaseless skips a test of what only a case-insensitive disk does.
func needCaseless(t *testing.T, root string) {
	t.Helper()
	if !newDiskNames(root).ignoresCase() {
		t.Skip("the disk tells letter case apart")
	}
}

func TestDiskNames(t *testing.T) {
	root := t.TempDir()
	writeRepoFile(t, root, "Src/Main.go", "m\n")
	names := newDiskNames(root)
	require.False(t, names.ignoresCase(), "a folder without .nipa is not probed further")
	require.True(t, names.has("src/main.go"))

	require.NoError(t, os.Mkdir(filepath.Join(root, nipaDir), 0o755))
	names = newDiskNames(root)
	require.True(t, names.has("Src/Main.go"))
	if !names.ignoresCase() {
		require.True(t, names.has("src/main.go"), "every name counts as its own on a case-sensitive disk")
		require.Empty(t, names.renamed([]string{"Src/Main.go"}, []string{"src/main.go"}))
		return
	}
	require.False(t, names.has("src/Main.go"))
	require.False(t, names.has("Src/main.go"))
	require.Equal(t, "Src/Main.go", names.spelling("SRC/MAIN.GO"))
	require.Equal(t, "Src/none.txt", names.spelling("src/none.txt"), "a missing name is kept as asked")
	require.Equal(t, "Src/a*b", names.spelling("src/a*b"), "a pattern is a name like any other")
	require.Equal(t, map[string]bool{"src/main.go": true}, names.renamed([]string{"Src/Main.go", "x"}, []string{"src/main.go", "y"}))
	require.Equal(t, map[string]bool{"SRC/main.go": true, "src/main.go": true}, names.renamed([]string{"SRC/main.go"}, []string{"src/main.go"}),
		"neither is the name on disk")
}

var caseBase = map[string]string{
	"eol.txt":        "one\ntwo\n",
	"src/main.go":    "package main\n",
	"src/pkg/a.bin":  "bin\x00a",
	"src/pkg/b.txt":  "b\n",
	"docs/guide.md":  "# guide\n",
	"docs/other.txt": "other\n",
}

// Whichever way a rename that only changes case is added, the old names are
// staged as deletions and the new ones as additions, and that is what status,
// diff and push take the stage for.
func TestAdd_CaseOnlyRenameIsStagedWhole(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name       string
		from, to   string
		targets    []string
		onlyNoCase bool
		added      []string
		deleted    []string
	}{
		{"file by root", "eol.txt", "EOL.txt", []string{"."}, false, []string{"EOL.txt"}, []string{"eol.txt"}},
		{"file by both names", "eol.txt", "EOL.txt", []string{"EOL.txt", "eol.txt"}, false, []string{"EOL.txt"}, []string{"eol.txt"}},
		{"file by new name", "eol.txt", "EOL.txt", []string{"EOL.txt"}, true, []string{"EOL.txt"}, []string{"eol.txt"}},
		{"file by old name", "eol.txt", "EOL.txt", []string{"eol.txt"}, true, []string{"EOL.txt"}, []string{"eol.txt"}},
		{"file in folder by folder", "docs/guide.md", "docs/Guide.md", []string{"docs"}, false, []string{"docs/Guide.md"}, []string{"docs/guide.md"}},
		{"folder by root", "src", "Src", []string{"."}, false, []string{"Src/main.go", "Src/pkg/a.bin", "Src/pkg/b.txt"}, []string{"src/main.go", "src/pkg/a.bin", "src/pkg/b.txt"}},
		{"folder by both names", "src", "Src", []string{"src", "Src"}, false, []string{"Src/main.go", "Src/pkg/a.bin", "Src/pkg/b.txt"}, []string{"src/main.go", "src/pkg/a.bin", "src/pkg/b.txt"}},
		{"folder by new name", "src", "Src", []string{"Src"}, true, []string{"Src/main.go", "Src/pkg/a.bin", "Src/pkg/b.txt"}, []string{"src/main.go", "src/pkg/a.bin", "src/pkg/b.txt"}},
		{"nested folder by parent", "src/pkg", "src/Pkg", []string{"src"}, false, []string{"src/Pkg/a.bin", "src/Pkg/b.txt"}, []string{"src/pkg/a.bin", "src/pkg/b.txt"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fx := newShelfFixture(t, caseBase)
			// A fingerprint that matches must not hide the old name.
			_, err := fx.wc.Status(ctx)
			require.NoError(t, err)
			if tc.onlyNoCase {
				needCaseless(t, fx.root)
			}
			renameIn(t, fx.root, tc.from, tc.to)
			before, err := fx.wc.Status(ctx)
			require.NoError(t, err)
			require.Equal(t, tc.added, before.Untracked)
			require.Equal(t, tc.deleted, before.Missing)

			require.NoError(t, fx.wc.Add(ctx, tc.targets))
			st, err := fx.wc.Status(ctx)
			require.NoError(t, err)
			require.ElementsMatch(t, tc.added, st.Added)
			require.ElementsMatch(t, tc.deleted, st.Deleted)
			require.Empty(t, st.Untracked)
			require.Empty(t, st.Missing)
			require.Empty(t, st.Modified)

			snap, err := fx.lr.Snapshot()
			require.NoError(t, err)
			base := map[string]domain.SnapshotFile{}
			for _, f := range snap.Files {
				base[f.Path] = f
			}
			toRead, removed, err := classifyStaged(fx.root, stagedOf(t, fx), base)
			require.NoError(t, err)
			var read []string
			for _, sf := range toRead {
				read = append(read, sf.path)
			}
			require.ElementsMatch(t, tc.added, read)
			require.ElementsMatch(t, tc.deleted, removed)
			scope, err := newTrackedScope(fx.lr)
			require.NoError(t, err)
			require.NoError(t, scope.prefetch(stagedOf(t, fx)))
			require.NoError(t, (&Push{localRepo: fx.lr}).checkStagedNames(fx.root, scope, toRead, removed))

			paths, err := scopedWorkingFiles(fx.root, nil, toSet(append(append([]string{}, tc.added...), tc.deleted...)), DiffOptions{Paths: []string{"eol.txt", "EOL.txt", "src", "Src", "docs"}})
			require.NoError(t, err)
			require.ElementsMatch(t, tc.added, paths)
		})
	}
}

// Adding one file of a renamed folder would leave the others under the old
// spelling: a real collision, refused with nothing staged.
func TestAdd_PartOfACaseRenamedFolderIsRefused(t *testing.T) {
	fx := newShelfFixture(t, caseBase)
	renameIn(t, fx.root, "src", "Src")
	require.ErrorContains(t, fx.wc.Add(context.Background(), []string{"Src/main.go"}), `"Src" and "src"`)
	require.Empty(t, stagedOf(t, fx))
}

// A target typed in another case stages the file under its real name.
func TestAdd_TargetInAnotherCase(t *testing.T) {
	fx := newShelfFixture(t, caseBase)
	needCaseless(t, fx.root)
	writeRepoFile(t, fx.root, "eol.txt", "changed\n")
	writeRepoFile(t, fx.root, "docs/New.txt", "new\n")
	require.NoError(t, fx.wc.Add(context.Background(), []string{"EOL.TXT", "DOCS/new.txt"}))
	require.Equal(t, []string{"docs/New.txt", "eol.txt"}, stagedOf(t, fx))
}

// A rename taken back after it was staged leaves the new name staged for a
// file that is gone, as on a case-sensitive disk.
func TestStatus_CaseRenameTakenBack(t *testing.T) {
	ctx := context.Background()
	fx := newShelfFixture(t, caseBase)
	renameIn(t, fx.root, "eol.txt", "EOL.txt")
	require.NoError(t, fx.wc.Add(ctx, []string{"EOL.txt", "eol.txt"}))
	renameIn(t, fx.root, "EOL.txt", "eol.txt")
	st, err := fx.wc.Status(ctx)
	require.NoError(t, err)
	require.Equal(t, []string{"eol.txt"}, st.Staged)
	require.Equal(t, []string{"EOL.txt"}, st.Deleted)
}

func TestShelve_CaseRenameRoundTrip(t *testing.T) {
	ctx := context.Background()
	fx := newShelfFixture(t, caseBase)
	c := &deltaClone{t: t, root: fx.root}
	renameIn(t, fx.root, "eol.txt", "EOL.txt")
	require.NoError(t, fx.wc.Add(ctx, []string{"."}))
	want := c.working()
	shelf, err := fx.sh.Create(ctx, ShelveOptions{Name: "case"})
	require.NoError(t, err)
	require.Equal(t, caseBase, c.working(), "shelving puts the old name back")
	_, err = fx.sh.Apply(ctx, shelf.ID, false)
	require.NoError(t, err)
	require.Equal(t, want, c.working())
}

var caseSyncs = []struct {
	name     string
	from, to map[string]string
}{
	{"file", map[string]string{"eol.txt": "a\n", "k": "k\n"}, map[string]string{"EOL.txt": "a\n", "k": "k\n"}},
	{"edited file", map[string]string{"eol.txt": "a\n", "k": "k\n"}, map[string]string{"EOL.txt": "b\n", "k": "k\n"}},
	{"binary", map[string]string{"d/a.bin": "bin\x00a", "d/k": "k\n"}, map[string]string{"d/A.bin": "bin\x00b", "d/k": "k\n"}},
	{"folder", map[string]string{"src/a.txt": "a\n", "src/b/c.bin": "bin\x00c"}, map[string]string{"Src/a.txt": "a\n", "Src/b/c.bin": "bin\x00c"}},
	{"folder with other names", map[string]string{"src/a.txt": "a\n", "src/old.txt": "o\n"}, map[string]string{"Src/a.txt": "a2\n", "Src/new.txt": "n\n"}},
	{"nested folders", map[string]string{"x/y/z.txt": "z\n", "x/y/b.bin": "bin\x00b", "x/k": "k\n"}, map[string]string{"X/Y/Z.txt": "z\n", "X/Y/b.bin": "bin\x00b", "X/k": "k\n"}},
	{"inner folder only", map[string]string{"x/y/z.txt": "z\n", "x/k": "k\n"}, map[string]string{"x/Y/z.txt": "z\n", "x/k": "k\n"}},
}

// A clone that receives a rename that only changes case has the new names and
// every file, like a fresh checkout, by the delta and the full sync.
func TestSync_CaseOnlyRenames(t *testing.T) {
	for _, tc := range caseSyncs {
		for _, back := range []bool{false, true} {
			from, to := tc.from, tc.to
			if back {
				from, to = to, from
			}
			for _, kind := range []string{"update", "switch"} {
				for _, full := range []bool{false, true} {
					for _, force := range []bool{false, true} {
						t.Run(fmt.Sprintf("%s/back=%v/%s/full=%v/force=%v", tc.name, back, kind, full, force), func(t *testing.T) {
							server := newDeltaServer(t)
							c, _ := newSwapClone(t, server, from)
							target := server.commit(to)
							require.NoError(t, c.move(kind, force, full, target))
							c.requireAt(target)
							require.Equal(t, foldersOf(to), c.folders())
							wc, err := NewWorkingCopy(c.lr, c.root)
							require.NoError(t, err)
							st, err := wc.Status(context.Background())
							require.NoError(t, err)
							require.Empty(t, st.Untracked)
							require.Empty(t, st.Missing)
							require.Empty(t, st.Modified)
						})
					}
				}
			}
		}
	}
}

// An edit of the old name is a local change of the rename: refused unless
// forced, on a disk where writing the new name replaces it.
func TestSync_CaseRenameKeepsLocalEdit(t *testing.T) {
	server := newDeltaServer(t)
	from := map[string]string{"eol.txt": "a\n", "k": "k\n"}
	c, base := newSwapClone(t, server, from)
	needCaseless(t, c.root)
	writeRepoFile(t, c.root, "eol.txt", "mine\n")
	target := server.commit(map[string]string{"EOL.txt": "a\n", "k": "k\n"})
	require.ErrorContains(t, c.move("update", false, false, target), "local changes to 1 file(s)")
	c.requireBase(base, map[string]string{"eol.txt": "mine\n", "k": "k\n"})
	require.NoError(t, c.move("update", true, false, target))
	c.requireAt(target)
}

// A tree that holds both spellings of a folder has no new one to give.
func TestPlanCaseRenames_KeepsAFolderInUse(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(root, localrepo.ConfigDir), 0o755))
	writeRepoFile(t, root, "src/a.txt", "a\n")
	needCaseless(t, root)
	removals := []domain.SnapshotFile{{Path: "src/a.txt"}}
	for _, kept := range []bool{true, false} {
		plan, err := planCaseRenames(root, []string{"Src/a.txt"}, removals, func(dir string) (bool, error) {
			require.Equal(t, "src", dir)
			return kept, nil
		})
		require.NoError(t, err)
		require.Equal(t, kept, len(plan.folders) == 0)
		require.True(t, plan.took("src/a.txt"))
	}
	plan, err := planCaseRenames(root, []string{"Src/a.txt", "SRC/b.txt"}, removals, nil)
	require.NoError(t, err)
	require.Empty(t, plan.folders, "two new spellings")
	_, err = planCaseRenames(root, []string{"Src/a.txt"}, removals, func(string) (bool, error) { return false, os.ErrInvalid })
	require.ErrorIs(t, err, os.ErrInvalid)
}

func TestApplyThreeWay_CaseOnlyRenames(t *testing.T) {
	for _, tc := range caseSyncs {
		t.Run(tc.name, func(t *testing.T) {
			res, root, err := applySwapThreeWay(t, tc.from, tc.from, tc.to, nil)
			require.NoError(t, err)
			c := &deltaClone{t: t, root: root}
			require.Equal(t, tc.to, c.working())
			var gone []string
			for p := range tc.from {
				if _, kept := tc.to[p]; !kept {
					gone = append(gone, p)
				}
			}
			require.ElementsMatch(t, gone, res.Deleted)
			require.Subset(t, res.Staged, gone)
		})
	}
}
