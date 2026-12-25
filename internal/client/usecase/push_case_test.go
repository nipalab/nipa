package usecase

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/client/domain"
	serverDomain "github.com/nipalab/nipa/internal/domain"
)

var caseTracked = map[string]string{
	"Readme.md":         "r\n",
	"Assets/Logo.png":   "l\n",
	"Assets/Deep/one":   "1\n",
	"a/b/Notes.txt":     "n\n",
	"caf\u00e9/x":       "x\n",
	"legacy/Foo.png":    "F\n",
	"legacy/foo.png":    "f\n",
	"legacy/Dir/a":      "a\n",
	"legacy/dir/b":      "b\n",
	"untouched/file.md": "u\n",
}

func caseCheck(t *testing.T, fx *shelfFixture, full bool, added, removed []string) ([][]string, error) {
	t.Helper()
	scope := clashScope(t, fx, full)
	gone := map[string]bool{}
	for _, r := range removed {
		gone[r] = true
	}
	var lister dirLister
	if !full {
		lister = fx.lr
	}
	check, err := trackedNameCheck(scope, lister, added, func(p string) bool { return gone[p] })
	require.NoError(t, err)
	collisions, _, err := stagedNameCollisions(check)
	return collisions, err
}

func TestStagedNameCollisions(t *testing.T) {
	cases := []struct {
		name    string
		added   []string
		removed []string
		want    [][]string
	}{
		{name: "nothing added", removed: []string{"Readme.md"}},
		{name: "distinct names", added: []string{"Readme2.md", "Assets/Logo2.png", "cafe/x", "new/deep/file"}},
		{name: "file and file", added: []string{"README.md"}, want: [][]string{{"README.md", "Readme.md"}}},
		{name: "new file over a folder", added: []string{"assets"}, want: [][]string{{"Assets", "assets"}}},
		{name: "new folder over a file", added: []string{"readme.MD/x"}, want: [][]string{{"Readme.md", "readme.MD"}}},
		{name: "folder and folder", added: []string{"ASSETS/new.png"}, want: [][]string{{"ASSETS", "Assets"}}},
		{name: "nested file", added: []string{"a/b/notes.txt"}, want: [][]string{{"a/b/Notes.txt", "a/b/notes.txt"}}},
		{name: "nested folder", added: []string{"Assets/deep/two"}, want: [][]string{{"Assets/Deep", "Assets/deep"}}},
		{name: "NFD over NFC", added: []string{"cafe\u0301/y"}, want: [][]string{{"cafe\u0301", "caf\u00e9"}}},
		{name: "two new names", added: []string{"n/X", "n/x"}, want: [][]string{{"n/X", "n/x"}}},
		{name: "two new folders", added: []string{"Src/a", "src/b", "src/c"}, want: [][]string{{"Src", "src"}}},
		{name: "case-only rename of a file", added: []string{"README.md"}, removed: []string{"Readme.md"}},
		{name: "case-only rename of a folder", added: []string{"assets/Logo.png", "assets/Deep/one"}, removed: []string{"Assets/Logo.png", "Assets/Deep/one"}},
		{name: "folder only partly deleted", added: []string{"assets/Logo.png"}, removed: []string{"Assets/Logo.png"}, want: [][]string{{"Assets", "assets"}}},
		{name: "legacy collision left alone", added: []string{"legacy/bar", "legacy/Dir/c"}},
		{name: "third name joins a legacy collision", added: []string{"legacy/FOO.png"}, want: [][]string{{"legacy/FOO.png", "legacy/Foo.png", "legacy/foo.png"}}},
		{name: "third name after one side is deleted", added: []string{"legacy/FOO.png"}, removed: []string{"legacy/foo.png"}, want: [][]string{{"legacy/FOO.png", "legacy/Foo.png"}}},
		{name: "several at once", added: []string{"README.md", "a/b/NOTES.txt"}, want: [][]string{{"README.md", "Readme.md"}, {"a/b/NOTES.txt", "a/b/Notes.txt"}}},
	}
	for _, tc := range cases {
		for _, full := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/full=%v", tc.name, full), func(t *testing.T) {
				fx := newShelfFixture(t, caseTracked)
				got, err := caseCheck(t, fx, full, tc.added, tc.removed)
				require.NoError(t, err)
				require.Equal(t, tc.want, got)
			})
		}
	}

	t.Run("an empty repository is not read", func(t *testing.T) {
		fx := newShelfFixture(t, map[string]string{})
		counting := &readCountingRepo{LocalRepo: fx.lr}
		scope, err := newTrackedScope(counting)
		require.NoError(t, err)
		check, err := trackedNameCheck(scope, failingLister{}, []string{"a/B", "a/b", "c"}, func(string) bool { return false })
		require.NoError(t, err)
		got, _, err := stagedNameCollisions(check)
		require.NoError(t, err)
		require.Equal(t, [][]string{{"a/B", "a/b"}}, got)
		require.Zero(t, counting.snapshots)
	})

	t.Run("a listing error is returned", func(t *testing.T) {
		fx := newShelfFixture(t, caseTracked)
		check, err := trackedNameCheck(clashScope(t, fx, false), failingLister{}, []string{"x"}, func(string) bool { return false })
		require.NoError(t, err)
		_, _, err = stagedNameCollisions(check)
		require.ErrorContains(t, err, "list failed")
	})
}

type failingLister struct{}

func (failingLister) ListDir(string) ([]string, []domain.SnapshotFile, error) {
	return nil, nil, errors.New("list failed")
}

func TestNameCollisionError(t *testing.T) {
	err := nameCollisionError("push", "", [][]string{{"Foo.png", "foo.png"}})
	require.ErrorContains(t, err, "cannot push: "+serverDomain.NameCollisionMessage)
	require.ErrorContains(t, err, `"Foo.png" and "foo.png"`)
	var userErr *domain.Error
	require.True(t, errors.As(err, &userErr))
	require.Equal(t, 400, userErr.Code)
	require.Equal(t, "nipa add Foo.png", userErr.Action)
	require.Contains(t, userErr.Hint, "deletion of the old name")

	var many [][]string
	for i := 0; i < stagedClashLimit+2; i++ {
		many = append(many, []string{fmt.Sprintf("F%02d", i), fmt.Sprintf("f%02d", i)})
	}
	err = nameCollisionError("add", "", many)
	require.ErrorContains(t, err, "cannot add: ")
	require.ErrorContains(t, err, "(and 2 more)")
	require.NotContains(t, err.Error(), `"F20"`)
}

// A push that adds a colliding name is refused before anything is uploaded,
// for the plan and the push, scoped and full-load alike.
func TestPush_RefusesANameCollisionBeforeUploading(t *testing.T) {
	ctx := context.Background()
	fx := newShelfFixture(t, caseTracked)
	writeRepoFile(t, fx.root, "readme.md", "new\n")
	// Staged behind add's back.
	require.NoError(t, fx.lr.StageAddMany([]string{"readme.md"}))

	client := &clashPushClient{}
	for _, repo := range []pushLocalRepo{fx.lr, fullLoadRepo{fx.lr}} {
		push := newTestPush(t, repo, client)
		_, err := push.Plan(ctx, fx.root)
		require.ErrorContains(t, err, `"Readme.md" and "readme.md"`)
		err = push.Run(ctx, fx.root, "collide")
		require.ErrorContains(t, err, "cannot push: "+serverDomain.NameCollisionMessage)
		require.ErrorContains(t, err, `"Readme.md" and "readme.md"`)
		require.Zero(t, client.pushes, "nothing reaches the server")
		require.Zero(t, client.uploads, "nothing is uploaded")
	}
	require.Equal(t, []string{"readme.md"}, stagedOf(t, fx), "the staged list is kept")

	// Deleting the old name in the same push makes it a case-only rename.
	require.NoError(t, os.Remove(filepath.Join(fx.root, "Readme.md")))
	require.NoError(t, fx.wc.Add(ctx, []string{"."}))
	plan, err := newTestPush(t, fx.lr, client).Plan(ctx, fx.root)
	require.NoError(t, err)
	var changes []string
	for _, c := range plan.Changes {
		changes = append(changes, c.Status+" "+c.Path)
	}
	require.Equal(t, []string{"D Readme.md", "A readme.md"}, changes)
}

func TestAdd_RefusesANameCollision(t *testing.T) {
	ctx := context.Background()
	for _, full := range []bool{false, true} {
		t.Run(fmt.Sprintf("full=%v", full), func(t *testing.T) {
			fx := newShelfFixture(t, caseTracked)
			wc := fx.wc
			if full {
				var err error
				wc, err = NewWorkingCopy(fullLoadRepo{fx.lr}, fx.root)
				require.NoError(t, err)
			}
			writeRepoFile(t, fx.root, "assets/new.png", "n\n")
			if newDiskNames(fx.root).ignoresCase() {
				// The file went into Assets, the folder on disk, and x is X:
				// there is no second name to collide.
				require.NoError(t, wc.Add(ctx, []string{"assets/new.png"}))
				writeRepoFile(t, fx.root, "n/X", "1\n")
				require.NoError(t, wc.Add(ctx, []string{"n/X"}))
				require.NoError(t, wc.Add(ctx, []string{"n/x"}))
				require.Equal(t, []string{"Assets/new.png", "n/X"}, stagedOf(t, fx))
				// A stored collision: the spelling named is the one staged.
				writeRepoFile(t, fx.root, "legacy/Foo.png", "edited\n")
				require.NoError(t, wc.Add(ctx, []string{"legacy/Foo.png"}))
				require.Contains(t, stagedOf(t, fx), "legacy/Foo.png")
				require.NoError(t, wc.Add(ctx, []string{"legacy/foo.png"}))
				require.Contains(t, stagedOf(t, fx), "legacy/foo.png")
				return
			}
			err := wc.Add(ctx, []string{"assets/new.png"})
			require.ErrorContains(t, err, "cannot add: "+serverDomain.NameCollisionMessage)
			require.ErrorContains(t, err, `"Assets" and "assets"`)
			require.Empty(t, stagedOf(t, fx), "nothing is staged")

			// A name staged earlier collides with one added now.
			writeRepoFile(t, fx.root, "n/X", "1\n")
			writeRepoFile(t, fx.root, "n/x", "2\n")
			require.NoError(t, wc.Add(ctx, []string{"n/X"}))
			err = wc.Add(ctx, []string{"n/x"})
			require.ErrorContains(t, err, `"n/X" and "n/x"`)
			require.Equal(t, []string{"n/X"}, stagedOf(t, fx))

			// Edits next to a stored collision are fine.
			writeRepoFile(t, fx.root, "legacy/Foo.png", "edited\n")
			require.NoError(t, wc.Add(ctx, []string{"legacy/Foo.png"}))
		})
	}
}

// A rename that only changes case. Adding both names, or the folder, stages
// it on every disk. Adding only the new name is refused on a case-sensitive
// disk, where the old one could be meant to stay; on a case-insensitive one
// the two cannot both exist, so it stages the rename.
func TestAdd_CaseOnlyRename(t *testing.T) {
	ctx := context.Background()
	fx := newShelfFixture(t, caseTracked)
	require.NoError(t, os.Rename(filepath.Join(fx.root, "Readme.md"), filepath.Join(fx.root, "README.md")))
	err := fx.wc.Add(ctx, []string{"README.md"})
	if newDiskNames(fx.root).ignoresCase() {
		require.NoError(t, err)
	} else {
		require.ErrorContains(t, err, `"README.md" and "Readme.md"`)
	}

	require.NoError(t, fx.wc.Add(ctx, []string{"README.md", "Readme.md"}))
	require.Equal(t, []string{"README.md", "Readme.md"}, stagedOf(t, fx))

	// A folder renamed by case, added as the new folder and the old one.
	require.NoError(t, os.Rename(filepath.Join(fx.root, "Assets"), filepath.Join(fx.root, "assets")))
	require.NoError(t, fx.wc.Add(ctx, []string{"assets", "Assets"}))

	// A tracked file that became a folder of another case is gone too.
	require.NoError(t, os.Remove(filepath.Join(fx.root, "a", "b", "Notes.txt")))
	writeRepoFile(t, fx.root, "a/b/notes.txt/inner", "i\n")
	require.NoError(t, fx.wc.Add(ctx, []string{"a/b"}))
}

func TestIndexDirsAndDedupe(t *testing.T) {
	index := indexDirs([]string{"a/b/c", "a/d", "e"})
	require.ElementsMatch(t, []string{"e"}, index[""].files)
	require.Equal(t, map[string]bool{"a": true}, index[""].dirs)
	require.Equal(t, map[string]bool{"b": true}, index["a"].dirs)
	require.Equal(t, []string{"d"}, index["a"].files)
	require.Equal(t, []string{"c"}, index["a/b"].files)
	require.Equal(t, []string{"a", "b"}, dedupeSorted([]string{"b", "a", "b", "a"}))
}

func TestStagedNameCollisions_UnportableNames(t *testing.T) {
	check := nameCheck{
		added:     []string{"q?.txt", "dir/con", "nul/a", "nul/b", "a:b/new", "ok.txt"},
		tracksAny: true,
		// The folder a:b is tracked already: files can still go into it.
		listDir: func(dir string) ([]string, []string, error) {
			if dir == "" {
				return []string{"a:b"}, nil, nil
			}
			return nil, nil, nil
		},
	}
	collisions, unportable, err := stagedNameCollisions(check)
	require.NoError(t, err)
	require.Empty(t, collisions)
	require.Equal(t, []string{"dir/con", "nul", "q?.txt"}, unportable)

	err = refuseNewNames("push", "", check)
	require.ErrorContains(t, err, "cannot push: "+serverDomain.UnportableNameMessage)
	require.ErrorContains(t, err, `"dir/con" is a reserved Windows device name`)
	var userErr *domain.Error
	require.True(t, errors.As(err, &userErr))
	require.Contains(t, userErr.Hint, ".nipaignore")

	check.added = nil
	for i := 0; i < stagedClashLimit+2; i++ {
		check.added = append(check.added, fmt.Sprintf("f%02d?", i))
	}
	err = refuseNewNames("add", "", check)
	require.ErrorContains(t, err, `"f19?" contains '?'`)
	require.ErrorContains(t, err, "(and 2 more)")
	require.NotContains(t, err.Error(), `"f20?"`)
}

func TestAddAndPush_RefuseAnUnportableName(t *testing.T) {
	ctx := context.Background()
	fx := newShelfFixture(t, map[string]string{"keep.txt": "k\n"})
	if runtime.GOOS == "windows" {
		t.Skip("needs a disk that stores the name")
	}
	writeRepoFile(t, fx.root, "aux.txt", "a\n")
	require.ErrorContains(t, fx.wc.Add(ctx, []string{"."}), `"aux.txt" is a reserved Windows device name`)
	require.Empty(t, stagedOf(t, fx), "nothing is staged")

	// Staged behind add's back.
	require.NoError(t, fx.lr.StageAddMany([]string{"aux.txt"}))
	client := &clashPushClient{}
	require.ErrorContains(t, newTestPush(t, fx.lr, client).Run(ctx, fx.root, "bad name"), "cannot push: "+serverDomain.UnportableNameMessage)
	require.Zero(t, client.pushes)
	require.Zero(t, client.uploads)
}
