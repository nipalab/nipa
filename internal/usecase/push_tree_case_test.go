package usecase

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/snow"
)

var caseBaseTree = clashTree{
	"":            {"Readme.md", "keep"},
	"Assets":      {"Logo.png"},
	"Assets/Deep": {"one"},
	"docs":        {"guide.md"},
	"a/b":         {"Notes.txt"},
	"a":           nil,
	"caf\u00e9":   {"x"},
}

func TestBuildNewTree_RefusesNameCollisions(t *testing.T) {
	cases := []struct {
		name    string
		files   []string
		removed []string
		want    []string
	}{
		{name: "file and file", files: []string{"README.md"}, want: []string{`"README.md" and "Readme.md"`}},
		{name: "new file over a folder", files: []string{"assets"}, want: []string{`"Assets" and "assets"`}},
		{name: "new folder over a file", files: []string{"readme.MD/x"}, want: []string{`"Readme.md" and "readme.MD"`}},
		{name: "folder and folder", files: []string{"ASSETS/new.png"}, want: []string{`"ASSETS" and "Assets"`}},
		{name: "nested file", files: []string{"a/b/notes.txt"}, want: []string{`"a/b/Notes.txt" and "a/b/notes.txt"`}},
		{name: "nested folder", files: []string{"Assets/deep/two"}, want: []string{`"Assets/Deep" and "Assets/deep"`}},
		{name: "NFD over NFC folder", files: []string{"cafe\u0301/y"}, want: []string{`"cafe\u0301" and "caf\u00e9"`}},
		{name: "two new names in one push", files: []string{"new/X.txt", "new/x.txt"}, want: []string{`"new/X.txt" and "new/x.txt"`}},
		{name: "two new folders in one push", files: []string{"Src/a", "src/b"}, want: []string{`"Src" and "src"`}},
		{name: "a rebuilt folder still collides", files: []string{"docs/new.md", "DOCS/other"}, want: []string{`"DOCS" and "docs"`}},
		{name: "old name kept while a new one is added", files: []string{"Readme.md", "readme.md"}, want: []string{`"Readme.md" and "readme.md"`}},
		{name: "several at once", files: []string{"README.md", "a/b/NOTES.TXT"}, want: []string{`"README.md" and "Readme.md"`, `"a/b/NOTES.TXT" and "a/b/Notes.txt"`}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo, head := caseBaseTree.repo(t)
			_, err := buildNewTree(context.Background(), repo, head, pushFilesAt(tc.files...), tc.removed)
			require.Error(t, err)
			requireUserError(t, err)
			require.ErrorContains(t, err, domain.NameCollisionMessage)
			for _, want := range tc.want {
				require.ErrorContains(t, err, want)
			}
			var cause *nameCollisionError
			require.True(t, errors.As(err, &cause))
		})
	}
}

func TestBuildNewTree_AllowsCaseRenamesAndDistinctNames(t *testing.T) {
	cases := []struct {
		name    string
		files   []string
		removed []string
	}{
		{name: "case-only rename of a file", files: []string{"README.md"}, removed: []string{"Readme.md"}},
		{name: "case-only rename of a nested file", files: []string{"a/b/notes.txt"}, removed: []string{"a/b/Notes.txt"}},
		{name: "case-only rename of a folder", files: []string{"assets/Logo.png", "assets/Deep/one"}, removed: []string{"Assets/Logo.png", "Assets/Deep/one"}},
		{name: "NFC to NFD rename", files: []string{"cafe\u0301/x"}, removed: []string{"caf\u00e9/x"}},
		{name: "file replaced by a folder of another case", files: []string{"readme.md/x"}, removed: []string{"Readme.md"}},
		{name: "distinct names", files: []string{"Readme2.md", "Assets/Logo2.png", "cafe/x"}},
		{name: "edit of an existing name", files: []string{"Readme.md", "Assets/Logo.png"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo, head := caseBaseTree.repo(t)
			root, err := buildNewTree(context.Background(), repo, head, pushFilesAt(tc.files...), tc.removed)
			require.NoError(t, err)
			require.NotNil(t, root)
		})
	}
}

// A base directory that already holds a collision (stored before the rule)
// keeps accepting changes that add no colliding name, and can be repaired;
// a new name that joins the collision is refused.
func TestBuildNewTree_PreexistingNameCollision(t *testing.T) {
	dirty := clashTree{"": {"Foo.png", "foo.png", "bar"}, "Dir": {"a"}, "dir": {"b"}}
	run := func(files, removed []string) error {
		repo, head := dirty.repo(t)
		_, err := buildNewTree(context.Background(), repo, head, pushFilesAt(files...), removed)
		return err
	}
	require.NoError(t, run([]string{"Foo.png"}, nil), "editing one side")
	require.NoError(t, run([]string{"baz"}, nil), "adding an unrelated name next to it")
	require.NoError(t, run([]string{"Dir/c"}, nil), "adding below one of two colliding folders")
	require.NoError(t, run(nil, []string{"foo.png"}), "removing one side repairs it")
	require.NoError(t, run(nil, []string{"dir/b"}), "emptying one folder repairs it")

	err := run([]string{"FOO.png"}, nil)
	requireUserError(t, err)
	require.ErrorContains(t, err, `"FOO.png" and "Foo.png" and "foo.png"`)
	err = run([]string{"DIR/x"}, nil)
	require.ErrorContains(t, err, `"DIR" and "Dir" and "dir"`)
	// A rename onto a third spelling keeps one old name next to it.
	err = run([]string{"FOO.png"}, []string{"foo.png"})
	require.ErrorContains(t, err, `"FOO.png" and "Foo.png"`)
	require.NoError(t, run([]string{"FOO.png"}, []string{"foo.png", "Foo.png"}))
}

func TestBuildNewTree_NameCollisionListIsCapped(t *testing.T) {
	tree := clashTree{"": nil}
	var files []string
	for i := 0; i < treeClashLimit+3; i++ {
		tree[""] = append(tree[""], fmt.Sprintf("f%02d", i))
		files = append(files, fmt.Sprintf("F%02d", i))
	}
	repo, head := tree.repo(t)
	_, err := buildNewTree(context.Background(), repo, head, pushFilesAt(files...), nil)
	require.ErrorContains(t, err, `"F19" and "f19"`)
	require.ErrorContains(t, err, "(+3 more)")
	require.NotContains(t, err.Error(), `"F20"`)
}

// A file/folder clash is reported first; the name rule adds nothing there.
func TestBuildNewTree_FileFolderClashWinsOverCollision(t *testing.T) {
	repo, head := caseBaseTree.repo(t)
	_, err := buildNewTree(context.Background(), repo, head, pushFilesAt("Assets", "ASSETS"), nil)
	require.ErrorContains(t, err, "both a file and a folder")
}

func TestMergeTreeClash_RewordsNameCollision(t *testing.T) {
	repo, head := caseBaseTree.repo(t)
	_, err := buildNewTree(context.Background(), repo, head, pushFilesAt("README.md"), nil)
	require.Error(t, err)

	merged := mergeTreeClash(err, "commit abc")
	requireUserError(t, merged)
	require.ErrorContains(t, merged, "commit abc: cannot merge: "+domain.NameCollisionMessage)
	require.ErrorContains(t, merged, `"README.md" and "Readme.md"`)

	merged = mergeTreeClash(err, "")
	require.ErrorContains(t, merged, "cannot merge: "+domain.NameCollisionMessage)
	require.NotContains(t, merged.Error(), ": cannot merge")
}

func TestPush_RefusesNameCollisionBeforeWriting(t *testing.T) {
	uc, perm, repo, _, ctx := newPushFixture(t)
	perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).Return(true)
	repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "main").
		Return(&domain.Branch{ID: 5, ProjectID: 1, Name: "main", CommitID: idPtr(snow.ID(9))}, nil)
	repo.EXPECT().GetCommit(gomock.Any(), snow.ID(9)).Return(&domain.Commit{ID: 9, TreeID: 100, Hash: domain.Hash{5}}, nil)
	repo.EXPECT().GetTreeNode(gomock.Any(), int64(100)).Return(&domain.TreeNode{ID: 100, Name: "root"}, nil)
	repo.EXPECT().ListFilesByTree(gomock.Any(), int64(100)).
		Return([]*domain.File{{Name: "Foo.png", Mode: 0o644, Hash: domain.Hash{1}}}, nil)
	repo.EXPECT().ListTreeChildren(gomock.Any(), int64(100)).Return(nil, nil)

	ch, fh := chunkAndFileHash(t, "hello")
	file := &domain.PushFile{Path: "foo.png", Mode: 0o644, SizeBytes: 5, FileHash: fh, ChunkHashes: []domain.Hash{ch}}
	// No ApplyPush expectation: the refusal comes before any write.
	_, err := uc.Push(ctx, snow.ID(1), "main", "", "msg", []*domain.PushFile{file}, nil, "", idPtr(snow.ID(9)).Base36())
	requireUserError(t, err)
	require.ErrorContains(t, err, `"Foo.png" and "foo.png"`)
}

func TestImportCommit_RefusesNameCollision(t *testing.T) {
	f := newImportFixture(t)
	f.admin()
	parent := storedCommit(5, gitOrigin(2))
	f.branches.EXPECT().CommitsByOrigins(gomock.Any(), importProject, []string{gitOrigin(1), gitOrigin(2)}).
		Return([]*domain.Commit{parent}, nil)
	f.branches.EXPECT().GetTreeNode(gomock.Any(), int64(50)).Return(&domain.TreeNode{ID: 50, Name: "root"}, nil)
	f.branches.EXPECT().ListFilesByTree(gomock.Any(), int64(50)).Return([]*domain.File{{Name: "Keep.txt", Mode: 0o644, Hash: domain.Hash{7}}}, nil)
	f.branches.EXPECT().ListTreeChildren(gomock.Any(), int64(50)).Return(nil, nil)
	// No ApplyImport expectation: nothing is written.
	_, err := f.uc.Commit(importCtx(), importProject, ImportCommit{
		Origin:        gitOrigin(1),
		ParentOrigins: []string{gitOrigin(2)},
		Message:       "collision",
		Files:         []*domain.PushFile{importFile(t, "keep.txt", "b")},
	})
	requireUserError(t, err)
	require.ErrorContains(t, err, `"Keep.txt" and "keep.txt"`)
}

// A root import commit has no base: two colliding names in it are refused.
func TestImportCommit_RefusesNameCollisionInRootCommit(t *testing.T) {
	f := newImportFixture(t)
	f.admin()
	f.branches.EXPECT().CommitsByOrigins(gomock.Any(), importProject, []string{gitOrigin(1)}).Return(nil, nil)
	_, err := f.uc.Commit(importCtx(), importProject, ImportCommit{
		Origin:  gitOrigin(1),
		Message: "root",
		Files:   []*domain.PushFile{importFile(t, "Dir/a", "a"), importFile(t, "dir/b", "b")},
	})
	requireUserError(t, err)
	require.ErrorContains(t, err, `"Dir" and "dir"`)
}
