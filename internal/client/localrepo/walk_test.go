package localrepo

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/client/domain"
	serverDomain "github.com/nipalab/nipa/internal/domain"
)

func TestWalkSnapshotHeadsAndStatCache_MatchTheWholeReads(t *testing.T) {
	old := walkPageRows
	walkPageRows = 3
	t.Cleanup(func() { walkPageRows = old })

	files := map[string]testFile{}
	stats := map[string]domain.StatEntry{}
	for i := 0; i < 10; i++ {
		p := fmt.Sprintf("d%d/f%02d.bin", i%3, i)
		files[p] = tf(byte(i + 1))
		stats[p] = domain.StatEntry{SizeBytes: int64(i), MtimeNS: int64(i * 10), Mode: 2, Hash: serverDomain.Hash{byte(i)}, CachedAt: 99}
	}
	files["a-b.txt"] = tf(40)
	files["a/b.txt"] = tf(41)
	files["a.b.txt"] = tf(42)
	lr := newTestLocalRepo(t)
	require.NoError(t, lr.SaveTree(testTree(1, files)))
	require.NoError(t, lr.SaveStatEntries(stats))

	snap, err := lr.Snapshot()
	require.NoError(t, err)
	var heads []domain.SnapshotFile
	require.NoError(t, lr.WalkSnapshotHeads(func(f domain.SnapshotFile) error {
		heads = append(heads, f)
		return nil
	}))
	require.Len(t, heads, len(snap.Files))
	for i, f := range snap.Files {
		f.Chunks = nil
		require.Equal(t, f, heads[i], "same files in the same order, without chunk lists")
	}

	var walked []domain.SnapshotFile
	require.NoError(t, lr.WalkSnapshot(func(f domain.SnapshotFile) error {
		walked = append(walked, f)
		return nil
	}))
	require.Equal(t, snap.Files, walked, "the paged walk reads what Snapshot reads")

	whole, err := lr.LoadStatCache()
	require.NoError(t, err)
	walkedStats := map[string]domain.StatEntry{}
	last := ""
	require.NoError(t, lr.WalkStatCache(func(p string, e domain.StatEntry) error {
		require.Greater(t, p, last, "fingerprints come in path order")
		last = p
		walkedStats[p] = e
		return nil
	}))
	require.Equal(t, whole, walkedStats)

	boom := errors.New("stop")
	require.ErrorIs(t, lr.WalkSnapshotHeads(func(domain.SnapshotFile) error { return boom }), boom)
	require.ErrorIs(t, lr.WalkStatCache(func(string, domain.StatEntry) error { return boom }), boom)
	require.ErrorIs(t, lr.WalkSnapshot(func(domain.SnapshotFile) error { return boom }), boom)
	closed := NewLocalRepo()
	require.Error(t, closed.WalkSnapshotHeads(func(domain.SnapshotFile) error { return nil }))
	require.Error(t, closed.WalkStatCache(func(string, domain.StatEntry) error { return nil }))
	require.Error(t, closed.WalkSnapshot(func(domain.SnapshotFile) error { return nil }))
}
