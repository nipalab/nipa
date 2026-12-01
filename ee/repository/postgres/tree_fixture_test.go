package postgres

import (
	"context"
	"database/sql"
	"sort"
	"testing"

	"github.com/stretchr/testify/require"

	sqlcPostgres "github.com/nipalab/nipa/ee/repository/postgres/sqlc"
	"github.com/nipalab/nipa/internal/chunker"
	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/repository/treelisting"
	"github.com/nipalab/nipa/internal/repository/treestore"
	"github.com/nipalab/nipa/internal/treehash"
	"github.com/nipalab/nipa/internal/usecase"
)

// fxFile is a file of a fixture tree. Chunks are chunk contents; the chunk
// rows are created for the project. Size zero means the sum of the chunks.
type fxFile struct {
	name     string
	mode     int
	size     int64
	binary   bool
	encoding string
	chunks   []string
}

// fxDir is a directory of a fixture tree.
type fxDir struct {
	name  string
	mode  int
	files []fxFile
	dirs  []*fxDir
}

// seedFxTree writes a fixture tree onto the tree tables of the project the
// way a push would (through TreeStore) and returns its root id and hash.
func seedFxTree(t *testing.T, db *sql.DB, projectID int64, root *fxDir) (int64, domain.Hash) {
	t.Helper()
	ctx := context.Background()
	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	q := sqlcPostgres.New(tx)
	store := NewTreeStore(q, projectID)
	id, hash := writeFxDir(t, ctx, tx, store, projectID, root)
	require.NoError(t, tx.Commit())
	return id, hash
}

func writeFxDir(t *testing.T, ctx context.Context, tx *sql.Tx, store TreeStore, projectID int64, d *fxDir) (int64, domain.Hash) {
	t.Helper()
	var entries []treelisting.Entry
	var fileEntries []treehash.FileEntry
	var treeEntries []treehash.TreeEntry
	for _, f := range d.files {
		chunkHashes := make([]domain.Hash, 0, len(f.chunks))
		size := int64(0)
		for _, c := range f.chunks {
			h := chunker.Sum([]byte(c))
			chunkHashes = append(chunkHashes, h)
			size += int64(len(c))
			_, err := tx.ExecContext(ctx, `INSERT INTO chunks (project_id, hash, size_bytes) VALUES ($1, $2, $3) ON CONFLICT (project_id, hash) DO NOTHING`, projectID, h.Bytes(), len(c))
			require.NoError(t, err)
		}
		if f.size != 0 {
			size = f.size
		}
		mode := f.mode
		if mode == 0 {
			mode = 0o644
		}
		encoding := f.encoding
		if encoding == "" {
			encoding = "raw"
		}
		fileHash := treehash.FileHash(chunkHashes)
		stored, err := store.UpsertContents(ctx, []treestore.Content{{Hash: fileHash, Size: size}})
		require.NoError(t, err)
		content := stored[fileHash]
		if content.Created && len(chunkHashes) > 0 {
			raw := make([][]byte, len(chunkHashes))
			for i, h := range chunkHashes {
				raw[i] = h.Bytes()
			}
			ids, err := store.ChunkIDs(ctx, raw)
			require.NoError(t, err)
			links := make([]treestore.ContentChunk, len(chunkHashes))
			for i, h := range chunkHashes {
				links[i] = treestore.ContentChunk{ContentID: content.ID, Index: int64(i), ChunkID: ids[h]}
			}
			require.NoError(t, store.InsertContentChunks(ctx, links))
		}
		entries = append(entries, treelisting.Entry{Name: f.name, Kind: treelisting.KindFile, Mode: mode, ID: content.ID,
			Hash: fileHash, Size: content.Size, IsBinary: f.binary, Encoding: encoding})
		fileEntries = append(fileEntries, treehash.FileEntry{Name: f.name, Mode: mode, Hash: fileHash})
	}
	for _, sub := range d.dirs {
		id, hash := writeFxDir(t, ctx, tx, store, projectID, sub)
		mode := sub.mode
		if mode == 0 {
			mode = 0o444
		}
		entries = append(entries, treelisting.Entry{Name: sub.name, Kind: treelisting.KindDir, Mode: mode, ID: id, Hash: hash})
		treeEntries = append(treeEntries, treehash.TreeEntry{Name: sub.name, Hash: hash})
	}
	treelisting.SortEntries(entries)
	encoded, err := treelisting.Encode(entries)
	require.NoError(t, err)
	hash := treehash.TreeHash(fileEntries, treeEntries)
	refs, err := store.ResolveTrees(ctx, [][]byte{hash.Bytes()})
	require.NoError(t, err)
	ref := refs[hash]
	if !ref.Stored {
		n, err := store.InsertTrees(ctx, []treestore.Tree{{ID: ref.ID, Hash: hash, Entries: encoded}})
		require.NoError(t, err)
		require.Equal(t, 1, n)
	}
	return ref.ID, hash
}

// withTreeHashes gives every node of a hand-built push request that lists
// files or sub-directories its real tree hash, children first; leaf nodes
// without files (kept directories) keep the hash they carry.
func withTreeHashes(nodes []usecase.PushNodeRow, files []usecase.PushFileRow) []usecase.PushNodeRow {
	out := append([]usecase.PushNodeRow(nil), nodes...)
	byID := map[int64]int{}
	children := map[int64][]int{}
	for i, n := range out {
		byID[n.ID] = i
		if n.ParentID != nil {
			children[*n.ParentID] = append(children[*n.ParentID], i)
		}
	}
	filesOf := map[int64][]usecase.PushFileRow{}
	for _, f := range files {
		filesOf[f.TreeID] = append(filesOf[f.TreeID], f)
	}
	var hashOf func(i int) domain.Hash
	hashOf = func(i int) domain.Hash {
		n := &out[i]
		if len(children[n.ID]) == 0 && len(filesOf[n.ID]) == 0 && n.ParentID != nil {
			return n.Hash
		}
		var fe []treehash.FileEntry
		for _, f := range filesOf[n.ID] {
			fe = append(fe, treehash.FileEntry{Name: f.Name, Mode: f.Mode, Hash: f.Hash})
		}
		var te []treehash.TreeEntry
		for _, c := range children[n.ID] {
			te = append(te, treehash.TreeEntry{Name: out[c].Name, Hash: hashOf(c)})
		}
		sort.Slice(te, func(a, b int) bool { return te[a].Name < te[b].Name })
		n.Hash = treehash.TreeHash(fe, te)
		return n.Hash
	}
	hashOf(byID[out[0].ID])
	return out
}
