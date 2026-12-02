package treeconvert

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/ee/chunkgc"
	"github.com/nipalab/nipa/ee/projectpurge"
	"github.com/nipalab/nipa/ee/storage/s3"
	"github.com/nipalab/nipa/internal/chunker"
	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/snow"
)

// objects is an ObjectStore that only records deletes.
type objects struct {
	mu      sync.Mutex
	deleted map[domain.Hash]bool
	packs   []string
}

func (o *objects) DeleteChunk(_ context.Context, _ snow.ID, hash domain.Hash) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.deleted[hash] = true
	return nil
}

func (o *objects) ListChunks(context.Context, func(s3.StoredChunk) error) error { return nil }

func (o *objects) DeletePack(_ context.Context, key string) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.packs = append(o.packs, key)
	return nil
}

// TestChunkGC_OnConvertedAndPushedTrees runs the collector over a database
// upgraded from the old layout (converted, verified, old tables dropped) plus
// a push made after it, with packed and loose chunks: every chunk a converted
// or pushed content lists stays, garbage (loose and packed) goes, and every
// commit still reads as before. The collector refuses while the old tables
// are there.
func TestChunkGC_OnConvertedAndPushedTrees(t *testing.T) {
	d := newOldLayoutDB(t)
	a, _ := seedOldHistory(t, d)
	ctx := context.Background()
	// A stored pack holding a referenced chunk and a garbage chunk, and a
	// loose garbage chunk. No upload markers: only content lists keep chunks.
	d.exec(t, `INSERT INTO chunk_packs (id, project_id, size_bytes, chunk_count, state) VALUES (77, $1, 100, 2, 'stored')`, a.Int64())
	d.exec(t, `UPDATE chunks SET pack_id = 77, pack_offset = 0 WHERE project_id = $1 AND hash = $2`, a.Int64(), chunker.Sum([]byte("hero 1")).Bytes())
	packedGarbage := chunker.Sum([]byte("packed garbage"))
	looseGarbage := chunker.Sum([]byte("loose garbage"))
	d.exec(t, `INSERT INTO chunks (project_id, hash, size_bytes, pack_id, pack_offset) VALUES ($1, $2, 14, 77, 50)`, a.Int64(), packedGarbage.Bytes())
	d.exec(t, `INSERT INTO chunks (project_id, hash, size_bytes) VALUES ($1, $2, 13)`, a.Int64(), looseGarbage.Bytes())
	d.upgrade(t)
	require.NoError(t, convert(t, d, Options{}))
	store := &objects{deleted: map[domain.Hash]bool{}}
	collector, err := chunkgc.New(d.db, store, chunkgc.Config{Mode: chunkgc.ModeOn, Grace: time.Nanosecond})
	require.NoError(t, err)
	_, err = collector.Run(ctx)
	require.ErrorContains(t, err, "old tree tables are still there", "converted but not dropped: no collection")
	want := treeSnapshot(t, d)
	upgradeAll(t, d, Options{})
	require.Equal(t, want, treeSnapshot(t, d))

	h := newHistory(t, d, false)
	var head int64
	require.NoError(t, d.db.QueryRow(`SELECT commit_id FROM branches WHERE id = $1`, a.Int64()).Scan(&head))
	h.heads[a.Base36()] = snow.ID(head).Base36()
	h.commit(a, map[string]file{"fresh/new.bin": {chunks: []string{"fresh 0", "hero 1"}}})

	referenced := d.count(t, `SELECT count(DISTINCT chunk_id) FROM content_chunks`)
	require.Positive(t, referenced)
	want = treeSnapshot(t, d)
	report, err := collector.Run(ctx)
	require.NoError(t, err)
	require.Equal(t, int64(2), report.Marked, "only the two garbage chunks")
	time.Sleep(5 * time.Millisecond)
	report, err = collector.Run(ctx)
	require.NoError(t, err)
	require.Equal(t, int64(2), report.Deleted)
	require.Equal(t, map[domain.Hash]bool{looseGarbage: true}, store.deleted, "a packed row has no object of its own")
	require.Zero(t, d.count(t, `SELECT count(*) FROM chunks WHERE hash = ANY($1)`, [][]byte{looseGarbage.Bytes(), packedGarbage.Bytes()}))
	require.Equal(t, referenced, d.count(t, `SELECT count(DISTINCT cc.chunk_id) FROM content_chunks cc JOIN chunks c ON c.id = cc.chunk_id`))
	require.Equal(t, 1, d.count(t, `SELECT count(*) FROM chunk_packs WHERE id = 77 AND gc_marked_at IS NULL`), "the pack still holds a referenced chunk")
	require.Equal(t, want, treeSnapshot(t, d))
}

// TestPurge_OnConvertedTrees purges a project of a database upgraded from
// the old layout: its trees, contents, chunk lists and chunk rows go in
// foreign-key order, and the other project still reads as before.
func TestPurge_OnConvertedTrees(t *testing.T) {
	d := newOldLayoutDB(t)
	a, b := seedOldHistory(t, d)
	upgradeAll(t, d, Options{})
	before := treeSnapshot(t, d)
	require.Positive(t, d.count(t, `SELECT count(*) FROM trees WHERE project_id = $1`, b.Int64()))

	d.exec(t, `UPDATE projects SET deleted = true, deleted_at = now() - interval '40 days' WHERE id = $1`, b.Int64())
	purger, err := projectpurge.New(d.db, projectpurge.Config{Retention: 30 * 24 * time.Hour, BatchSize: 1})
	require.NoError(t, err)
	stats, err := purger.PurgeExpired(context.Background())
	require.NoError(t, err)
	require.Len(t, stats, 1)
	require.Equal(t, b, stats[0].ProjectID)
	require.Equal(t, int64(4), stats[0].Commits)
	require.Positive(t, stats[0].Trees)
	require.Positive(t, stats[0].Contents)
	for _, table := range []string{"trees", "file_contents", "chunks", "commits", "projects"} {
		col := "project_id"
		if table == "projects" {
			col = "id"
		}
		require.Zero(t, d.count(t, `SELECT count(*) FROM `+table+` WHERE `+col+` = $1`, b.Int64()), table)
	}
	require.Zero(t, d.count(t, `SELECT count(*) FROM content_chunks cc WHERE NOT EXISTS (SELECT 1 FROM file_contents f WHERE f.id = cc.content_id)`))
	after := treeSnapshot(t, d)
	kept := 0
	for key, value := range before {
		if strings.HasPrefix(key, a.Base36()+" ") {
			require.Equal(t, value, after[key], key)
			kept++
		} else {
			require.NotContains(t, after, key)
		}
	}
	require.Positive(t, kept)
	require.Equal(t, 5, d.count(t, `SELECT count(*) FROM commits WHERE project_id = $1`, a.Int64()))
}
