package usecase

import (
	"context"
	"sort"

	"go.uber.org/mock/gomock"

	"github.com/nipalab/nipa/internal/domain"
)

// expectTreeRows serves the batched tree reads of a mocked branch repository
// from rows keyed by node id: files (with their chunk lists, which
// ListFileMetaByTrees strips and ListChunksByFiles hands back by file id) and
// child directories. Every read may happen any number of times.
func expectTreeRows(repo *MockbranchRepository, files map[int64][]*domain.File, children map[int64][]*domain.TreeNode) {
	repo.EXPECT().ListFileMetaByTrees(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, ids []int64) (map[int64][]*domain.File, error) {
		out := map[int64][]*domain.File{}
		for _, id := range ids {
			for _, file := range files[id] {
				meta := *file
				meta.Chunks = nil
				out[id] = append(out[id], &meta)
			}
		}
		return out, nil
	}).AnyTimes()
	repo.EXPECT().ListTreeChildrenByTrees(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, ids []int64) (map[int64][]*domain.TreeNode, error) {
		out := map[int64][]*domain.TreeNode{}
		for _, id := range ids {
			for _, child := range children[id] {
				cp := *child
				out[id] = append(out[id], &cp)
			}
		}
		return out, nil
	}).AnyTimes()
	repo.EXPECT().ListChunksByFiles(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, ids []int64) (map[int64][]domain.Chunk, error) {
		out := map[int64][]domain.Chunk{}
		for _, id := range ids {
			for _, list := range files {
				for _, file := range list {
					if file.ID == id && len(file.Chunks) > 0 {
						out[id] = file.Chunks
					}
				}
			}
		}
		return out, nil
	}).AnyTimes()
}

// entriesOf is the ListTreeEntries answer of a directory holding files and
// dirs: one entry each, in bytewise name order.
func entriesOf(files []*domain.File, dirs []*domain.TreeNode) []domain.TreeEntry {
	out := make([]domain.TreeEntry, 0, len(files)+len(dirs))
	for _, f := range files {
		out = append(out, domain.TreeEntry{Name: f.Name, Mode: f.Mode, ID: f.ID, Hash: f.Hash, SizeBytes: f.SizeBytes, IsBinary: f.IsBinary, Encoding: f.Encoding})
	}
	for _, d := range dirs {
		out = append(out, domain.TreeEntry{Name: d.Name, IsDir: true, Mode: d.Mode, ID: d.ID, Hash: d.Hash})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
