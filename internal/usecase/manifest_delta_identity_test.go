package usecase

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/treedelta"
)

// sharedIDReader serves one level: two root directories holding one file
// each, and counts the statements a delta walk issues.
type sharedIDReader struct {
	files      map[int64][]*domain.File
	fileReads  int
	childReads int
	chunkReads [][]int64
}

func (r *sharedIDReader) ListTreeChildrenByTrees(_ context.Context, _ []int64) (map[int64][]*domain.TreeNode, error) {
	r.childReads++
	return nil, nil
}

func (r *sharedIDReader) ListFileMetaByTrees(_ context.Context, _ []int64) (map[int64][]*domain.File, error) {
	r.fileReads++
	return r.files, nil
}

func (r *sharedIDReader) ListChunksByFiles(_ context.Context, ids []int64) (map[int64][]domain.Chunk, error) {
	r.chunkReads = append(r.chunkReads, ids)
	out := map[int64][]domain.Chunk{}
	for _, id := range ids {
		out[id] = []domain.Chunk{{ID: 100 + id, Hash: domain.Hash{byte(id)}, SizeBytes: 4}}
	}
	return out, nil
}

func manifestTestFile() domain.File {
	return domain.File{ID: 7, Name: "a.bin", Hash: domain.Hash{9}, Mode: 0o644, SizeBytes: 4, Encoding: "raw"}
}

// runSharedIDDelta walks a base and a target root that each list one file
// a.bin with the same File.ID (a shared content id) and returns the delta.
func runSharedIDDelta(t *testing.T, edit func(*domain.File)) (*treedelta.Delta, *sharedIDReader) {
	t.Helper()
	base, target := manifestTestFile(), manifestTestFile()
	edit(&target)
	repo := &sharedIDReader{files: map[int64][]*domain.File{1: {&base}, 2: {&target}}}
	walk := &deltaWalk{repo: repo, view: treeView{filter: &PathFilter{all: true}}}
	delta, err := walk.run(context.Background(),
		&domain.TreeNode{ID: 1, Hash: domain.Hash{1}},
		&domain.TreeNode{ID: 2, Hash: domain.Hash{2}})
	require.NoError(t, err)
	return delta, repo
}

func TestManifestDeltaSharedFileIDIsNotIdentity(t *testing.T) {
	changes := map[string]func(*domain.File){
		"mode class":  func(f *domain.File) { f.Mode = 0o755 },
		"binary flag": func(f *domain.File) { f.IsBinary = true },
		"encoding":    func(f *domain.File) { f.Encoding = "zstd" },
		"size":        func(f *domain.File) { f.SizeBytes = 5 },
		"hash":        func(f *domain.File) { f.Hash = domain.Hash{8} },
	}
	for name, edit := range changes {
		t.Run(name, func(t *testing.T) {
			delta, repo := runSharedIDDelta(t, edit)
			require.False(t, delta.Root.Unchanged)
			require.Len(t, delta.Root.Files, 1)
			changed := delta.Root.Files[0].Changed
			require.NotNil(t, changed, "same id, different %s must be reported", name)
			want := manifestTestFile()
			edit(&want)
			require.Equal(t, want.Mode, changed.Mode)
			require.Equal(t, want.IsBinary, changed.IsBinary)
			require.Equal(t, want.Encoding, changed.Encoding)
			require.Len(t, changed.Chunks, 1)
			// One level read, one chunk batch for the changed file only.
			require.Equal(t, 1, repo.fileReads)
			require.Equal(t, 1, repo.childReads)
			require.Equal(t, [][]int64{{7}}, repo.chunkReads)
		})
	}
}

func TestManifestDeltaSameEntryStaysUnchanged(t *testing.T) {
	cases := map[string]func(*domain.File){
		"identical": func(*domain.File) {},
		// A manifest carries the mode class, so another spelling of the same
		// class is not a change.
		"same mode class": func(f *domain.File) { f.Mode = 0o664 },
		// Equal fields under another id (today: another directory's row).
		"other id": func(f *domain.File) { f.ID = 8 },
	}
	for name, edit := range cases {
		t.Run(name, func(t *testing.T) {
			delta, repo := runSharedIDDelta(t, edit)
			require.True(t, delta.Root.Unchanged)
			require.Empty(t, delta.Root.Files)
			require.Empty(t, repo.chunkReads, "an unchanged file loads no chunks")
			require.Equal(t, 1, repo.fileReads)
		})
	}
}

func TestSameManifestFile(t *testing.T) {
	a := manifestTestFile()
	b := a
	require.True(t, sameManifestFile(&a, &b))
	b.Encoding = "other"
	require.False(t, sameManifestFile(&a, &b))
}
