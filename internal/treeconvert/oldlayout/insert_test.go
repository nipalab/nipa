package oldlayout

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/repository/pushbatch"
)

// fakeStore records the file and link batches.
type fakeStore struct {
	fileBatches [][]fileRow
	linkBatches [][][3]int64

	nextFileID  int64
	dropFile    string
	insertErr   error
	linkErr     error
	fileIDByKey map[FileKey]int64
}

func newFakeStore() *fakeStore {
	return &fakeStore{fileIDByKey: map[FileKey]int64{}}
}

func (s *fakeStore) ChunkIDs(context.Context, [][]byte) (map[domain.Hash]int64, error) {
	return nil, errors.New("fakeStore resolves no chunks")
}

func (s *fakeStore) InsertFiles(_ context.Context, payload []byte) (map[FileKey]int64, error) {
	if s.insertErr != nil {
		return nil, s.insertErr
	}
	var rows []fileRow
	if err := json.Unmarshal(payload, &rows); err != nil {
		return nil, err
	}
	s.fileBatches = append(s.fileBatches, rows)
	ids := map[FileKey]int64{}
	for _, row := range rows {
		if row.Name == s.dropFile {
			continue
		}
		s.nextFileID++
		key := FileKey{TreeID: row.TreeID, Name: row.Name}
		ids[key] = 1000 + s.nextFileID
		s.fileIDByKey[key] = ids[key]
	}
	return ids, nil
}

func (s *fakeStore) InsertLinks(_ context.Context, payload []byte) error {
	if s.linkErr != nil {
		return s.linkErr
	}
	var links [][3]int64
	if err := json.Unmarshal(payload, &links); err != nil {
		return err
	}
	s.linkBatches = append(s.linkBatches, links)
	return nil
}

func (s *fakeStore) InsertNodes(context.Context, []byte) (map[NodeKey]int64, error) {
	return nil, errors.New("fakeStore does not insert nodes")
}

func hashOf(i int) domain.Hash {
	var h domain.Hash
	binary.BigEndian.PutUint32(h[:4], uint32(i))
	return h
}

func withBatches(t *testing.T, files, links int) {
	t.Helper()
	oldFiles, oldLinks := fileBatch, linkBatch
	fileBatch, linkBatch = files, links
	t.Cleanup(func() { fileBatch, linkBatch = oldFiles, oldLinks })
}

func pushFile(name string, treeID int64, chunks ...int) FileRow {
	row := FileRow{Name: name, Mode: 0o644, SizeBytes: int64(len(name)), Hash: hashOf(9000 + len(name)), TreeID: treeID, Encoding: "raw"}
	for _, c := range chunks {
		row.ChunkHashes = append(row.ChunkHashes, hashOf(c))
	}
	return row
}

func TestInsertFiles_BatchesAndAssignsIDs(t *testing.T) {
	withBatches(t, 2, 3)
	store := newFakeStore()
	nodeIDs := map[int64]int64{1: 11, 2: 22}
	chunkIDs := map[domain.Hash]int64{}
	for i := 1; i <= 5; i++ {
		chunkIDs[hashOf(i)] = int64(500 + i)
	}
	files := []FileRow{
		pushFile("a", 1, 1, 2),
		pushFile("b", 1),
		pushFile("c", 2, 3, 4, 5),
		pushFile("d", 2, 1),
		pushFile("e", 1, 5, 4),
	}
	files[2].IsBinary = true

	require.NoError(t, InsertFiles(context.Background(), store, files, nodeIDs, pushbatch.NewChunkIDs(chunkIDs)))

	require.Len(t, store.fileBatches, 3, "five files in batches of two")
	require.Len(t, store.fileBatches[0], 2)
	require.Len(t, store.fileBatches[2], 1)

	c := store.fileBatches[1][0]
	require.Equal(t, "c", c.Name)
	require.Equal(t, int64(0o644), c.Mode)
	require.Equal(t, int64(22), c.TreeID, "logical tree ids become real node ids")
	require.Equal(t, hex.EncodeToString(files[2].Hash.Bytes()), c.Hash)
	require.Equal(t, files[2].SizeBytes, c.SizeBytes)
	require.True(t, c.IsBinary)
	require.Equal(t, "raw", c.Encoding)

	var flat [][3]int64
	for _, batch := range store.linkBatches {
		require.LessOrEqual(t, len(batch), 3)
		flat = append(flat, batch...)
	}
	idOf := func(name string, tree int64) int64 { return store.fileIDByKey[FileKey{TreeID: tree, Name: name}] }
	require.Equal(t, [][3]int64{
		{idOf("a", 11), 501, 0}, {idOf("a", 11), 502, 1},
		{idOf("c", 22), 503, 0}, {idOf("c", 22), 504, 1}, {idOf("c", 22), 505, 2},
		{idOf("d", 22), 501, 0},
		{idOf("e", 11), 505, 0}, {idOf("e", 11), 504, 1},
	}, flat, "links follow file order and keep each file's chunk order")
	require.Len(t, store.linkBatches, 3, "eight links in batches of three")
}

func TestInsertFiles_NoFilesNoStatements(t *testing.T) {
	store := newFakeStore()
	require.NoError(t, InsertFiles(context.Background(), store, nil, nil, pushbatch.ChunkIDs{}))
	require.Empty(t, store.fileBatches)
	require.Empty(t, store.linkBatches)

	require.NoError(t, InsertFiles(context.Background(), store, []FileRow{pushFile("a", 1)}, map[int64]int64{1: 1}, pushbatch.ChunkIDs{}))
	require.Len(t, store.fileBatches, 1)
	require.Empty(t, store.linkBatches, "files without chunks produce no link statement")
}

func TestInsertFiles_Errors(t *testing.T) {
	boom := errors.New("db down")
	nodeIDs := map[int64]int64{1: 11}
	chunkIDs := map[domain.Hash]int64{hashOf(1): 1}
	files := []FileRow{pushFile("a", 1, 1), pushFile("b", 1, 1)}

	t.Run("file insert", func(t *testing.T) {
		store := newFakeStore()
		store.insertErr = boom
		require.ErrorIs(t, InsertFiles(context.Background(), store, files, nodeIDs, pushbatch.NewChunkIDs(chunkIDs)), boom)
		require.Empty(t, store.linkBatches)
	})

	t.Run("link insert", func(t *testing.T) {
		store := newFakeStore()
		store.linkErr = boom
		require.ErrorIs(t, InsertFiles(context.Background(), store, files, nodeIDs, pushbatch.NewChunkIDs(chunkIDs)), boom)
	})

	t.Run("a file the database did not return", func(t *testing.T) {
		store := newFakeStore()
		store.dropFile = "b"
		err := InsertFiles(context.Background(), store, files, nodeIDs, pushbatch.NewChunkIDs(chunkIDs))
		var domErr *domain.Error
		require.ErrorAs(t, err, &domErr)
		require.Equal(t, 500, domErr.Code)
		require.Contains(t, domErr.InternalMessage, fmt.Sprintf("%q", "b"))
		require.Empty(t, store.linkBatches, "no links are written for an incomplete insert")
	})
}
