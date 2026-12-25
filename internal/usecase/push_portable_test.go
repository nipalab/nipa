package usecase

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/snow"
)

// Only names the base does not hold are recorded: one stored before the rule
// can still be edited, added to and deleted.
func TestBuildNewTree_RecordsNewUnportableNames(t *testing.T) {
	base := clashTree{"": {"keep", "aux.txt"}, "a:b": {"x"}}
	cases := []struct {
		name    string
		files   []string
		removed []string
		want    []string
	}{
		{name: "portable names", files: []string{"new.txt", "dir/console.log"}},
		{name: "new names", files: []string{"q?.txt", "dir/con", "dir/ok"}, want: []string{"dir/con", "q?.txt"}},
		{name: "a new folder is recorded once", files: []string{"nul/a", "nul/b"}, want: []string{"nul"}},
		{name: "edit of a stored name", files: []string{"aux.txt", "a:b/x"}},
		{name: "new file below a stored name", files: []string{"a:b/y"}},
		{name: "deleting stored names", removed: []string{"aux.txt", "a:b/x"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo, head := base.repo(t)
			root, err := buildNewTree(context.Background(), repo, head, pushFilesAt(tc.files...), tc.removed)
			require.NoError(t, err)
			require.ElementsMatch(t, tc.want, root.unportable)
		})
	}
}

func TestRefuseUnportableNames(t *testing.T) {
	require.NoError(t, refuseUnportableNames(nil))
	var many []string
	for i := 0; i < treeClashLimit+3; i++ {
		many = append(many, fmt.Sprintf("f%02d?", i))
	}
	err := refuseUnportableNames(many)
	requireUserError(t, err)
	require.ErrorContains(t, err, `"f19?" contains '?' (+3 more). Rename them`)
}

func TestPush_RefusesUnportableNameBeforeWriting(t *testing.T) {
	uc, perm, repo, _, ctx := newPushFixture(t)
	perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).Return(true)
	repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "main").
		Return(&domain.Branch{ID: 5, ProjectID: 1, Name: "main", CommitID: idPtr(snow.ID(9))}, nil)
	repo.EXPECT().GetCommit(gomock.Any(), snow.ID(9)).Return(&domain.Commit{ID: 9, TreeID: 100, Hash: domain.Hash{5}}, nil)
	repo.EXPECT().GetTreeNode(gomock.Any(), int64(100)).Return(&domain.TreeNode{ID: 100, Name: "root"}, nil)
	repo.EXPECT().ListTreeEntries(gomock.Any(), int64(100)).Return(entriesOf([]*domain.File{{Name: "keep", Mode: 0o644, Hash: domain.Hash{1}}}, nil), nil)

	ch, fh := chunkAndFileHash(t, "hello")
	file := &domain.PushFile{Path: "aux.txt", Mode: 0o644, SizeBytes: 5, FileHash: fh, ChunkHashes: []domain.Hash{ch}}
	// No ApplyPush expectation: the refusal comes before any write.
	_, err := uc.Push(ctx, snow.ID(1), "main", "", "msg", []*domain.PushFile{file}, nil, "", idPtr(snow.ID(9)).Base36())
	requireUserError(t, err)
	require.ErrorContains(t, err, domain.UnportableNameMessage+`: "aux.txt" is a reserved Windows device name`)
}

// Git history that holds such a name is imported: it cannot easily be renamed.
func TestImportCommit_AcceptsUnportableName(t *testing.T) {
	f := newImportFixture(t)
	f.admin()
	f.branches.EXPECT().CommitsByOrigins(gomock.Any(), importProject, []string{gitOrigin(1)}).Return(nil, nil)
	f.push.EXPECT().ApplyImport(gomock.Any(), gomock.Any()).Return(storedCommit(5, gitOrigin(1)), nil)
	_, err := f.uc.Commit(importCtx(), importProject, ImportCommit{
		Origin:  gitOrigin(1),
		Message: "root",
		Files:   []*domain.PushFile{importFile(t, "aux.txt", "a")},
	})
	require.NoError(t, err)
}
