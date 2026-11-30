package localrepo

import (
	"sort"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/client/domain"
	serverDomain "github.com/nipalab/nipa/internal/domain"
)

func chunkSetRepo(t *testing.T) *LocalRepo {
	t.Helper()
	lr := NewLocalRepo()
	require.NoError(t, lr.Init(t.TempDir()))
	t.Cleanup(func() { _ = lr.Close() })
	shared := pushSpec{seed: 7, chunks: 3, perm: 0o644, encoding: "zstd"}
	require.NoError(t, lr.SaveSyncedTree(manifestTree(map[string]pushSpec{
		"a.txt":       shared,
		"dir/b.txt":   shared,
		"c.txt":       spec(9),
		"d/e/f.bin":   {seed: 11, chunks: 2, perm: 0o644, binary: true},
		"d/empty.txt": {seed: 13, chunks: 0, perm: 0o644},
	}), "c1", nil))
	return lr
}

// scanFilesWithAnyChunk is the implementation the file_chunks index
// replaced, kept as the reference: one pass over every files row, a hash
// matching on a 32-byte boundary of the chunk list only, each file once,
// sorted by path.
func scanFilesWithAnyChunk(t *testing.T, lr *LocalRepo, hashes []serverDomain.Hash) []domain.SnapshotFile {
	t.Helper()
	want := map[serverDomain.Hash]struct{}{}
	for _, h := range hashes {
		want[h] = struct{}{}
	}
	rows, err := lr.db.Query(`SELECT path, hash, size_bytes, mode, is_binary, encoding, chunks FROM files`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var out []domain.SnapshotFile
	for rows.Next() {
		var (
			path, encoding string
			hash, chunks   []byte
			size, mode     int64
			binary         bool
		)
		require.NoError(t, rows.Scan(&path, &hash, &size, &mode, &binary, &encoding, &chunks))
		if !listsAny(chunks, want) {
			continue
		}
		f, err := snapshotFile(path, hash, size, mode, binary, encoding, chunks)
		require.NoError(t, err)
		out = append(out, f)
	}
	require.NoError(t, rows.Err())
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

func TestFilesWithAnyChunk_EqualsOneLookupPerHash(t *testing.T) {
	lr := chunkSetRepo(t)
	first, second := serverDomain.Hash{7, 1}, serverDomain.Hash{7, 2}
	var straddle serverDomain.Hash
	copy(straddle[:], append(append([]byte{}, first[16:]...), second[:16]...))
	sets := map[string][]serverDomain.Hash{
		"one shared chunk":     {second},
		"chunks of two files":  {{7, 0}, {9, 1}},
		"binary":               {{11, 1}},
		"same file twice":      {{7, 0}, {7, 2}, {7, 0}},
		"unknown":              {{0xee}},
		"straddling":           {straddle},
		"unknown and known":    {{0xee}, straddle, {11, 0}, {9, 0}},
		"every chunk and more": {{7, 0}, {7, 1}, {7, 2}, {9, 0}, {11, 0}, {11, 1}, {0xee}},
	}
	for name, hashes := range sets {
		got, err := lr.FilesWithAnyChunk(hashes)
		require.NoError(t, err)
		want := scanFilesWithAnyChunk(t, lr, hashes)
		if len(want) == 0 {
			require.Empty(t, got, name)
			continue
		}
		require.Equal(t, want, got, name)
	}
	got, err := lr.FilesWithAnyChunk([]serverDomain.Hash{{7, 1}})
	require.NoError(t, err)
	require.Len(t, got, 2)
	require.Equal(t, "a.txt", got[0].Path)
	require.Equal(t, "dir/b.txt", got[1].Path)
	require.Len(t, got[0].Chunks, 3)

	none, err := lr.FilesWithAnyChunk(nil)
	require.NoError(t, err)
	require.Empty(t, none)

}

func TestFilesWithAnyChunk_NotInitialized(t *testing.T) {
	_, err := NewLocalRepo().FilesWithAnyChunk([]serverDomain.Hash{{1}})
	require.Error(t, err)
}
