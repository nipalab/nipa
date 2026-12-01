package treestore

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/repository/treelisting"
	"github.com/nipalab/nipa/internal/treehash"
	"github.com/nipalab/nipa/internal/usecase"
)

// memStore is an in-memory Store recording the batches it was given.
type memStore struct {
	chunks   map[domain.Hash]int64
	contents map[domain.Hash]StoredContent
	links    []ContentChunk
	trees    map[domain.Hash]Tree
	nextID   int64
	calls    map[string]int
	// failOn makes the named method fail.
	failOn string
	// steal makes InsertTrees skip every row, as if stored concurrently.
	steal bool
	// dropContent makes UpsertContents omit one content.
	dropContent bool
	// dropTree makes ResolveTrees omit one hash.
	dropTree bool
}

func newMemStore() *memStore {
	return &memStore{chunks: map[domain.Hash]int64{}, contents: map[domain.Hash]StoredContent{}, trees: map[domain.Hash]Tree{}, calls: map[string]int{}}
}

var errBoom = errors.New("boom")

func (m *memStore) call(name string) error {
	m.calls[name]++
	if m.failOn == name {
		return errBoom
	}
	return nil
}

func (m *memStore) ChunkIDs(_ context.Context, hashes [][]byte) (map[domain.Hash]int64, error) {
	if err := m.call("ChunkIDs"); err != nil {
		return nil, err
	}
	out := map[domain.Hash]int64{}
	for _, h := range hashes {
		if id, ok := m.chunks[domain.Hash(h)]; ok {
			out[domain.Hash(h)] = id
		}
	}
	return out, nil
}

func (m *memStore) UpsertContents(_ context.Context, contents []Content) (map[domain.Hash]StoredContent, error) {
	if err := m.call("UpsertContents"); err != nil {
		return nil, err
	}
	for i := 1; i < len(contents); i++ {
		if bytes.Compare(contents[i-1].Hash[:], contents[i].Hash[:]) >= 0 {
			return nil, fmt.Errorf("contents not sorted")
		}
	}
	out := map[domain.Hash]StoredContent{}
	for i, c := range contents {
		if m.dropContent && i == 0 {
			continue
		}
		if row, ok := m.contents[c.Hash]; ok {
			row.Created = false
			out[c.Hash] = row
			continue
		}
		m.nextID++
		row := StoredContent{ID: m.nextID, Size: c.Size, Created: true}
		m.contents[c.Hash] = row
		out[c.Hash] = row
	}
	return out, nil
}

func (m *memStore) InsertContentChunks(_ context.Context, rows []ContentChunk) error {
	if err := m.call("InsertContentChunks"); err != nil {
		return err
	}
	m.links = append(m.links, rows...)
	return nil
}

func (m *memStore) ResolveTrees(_ context.Context, hashes [][]byte) (map[domain.Hash]TreeRef, error) {
	if err := m.call("ResolveTrees"); err != nil {
		return nil, err
	}
	out := map[domain.Hash]TreeRef{}
	for i, raw := range hashes {
		if m.dropTree && i == 0 {
			continue
		}
		h := domain.Hash(raw)
		if t, ok := m.trees[h]; ok {
			out[h] = TreeRef{ID: t.ID, Stored: true}
			continue
		}
		m.nextID++
		out[h] = TreeRef{ID: m.nextID}
	}
	return out, nil
}

func (m *memStore) InsertTrees(_ context.Context, rows []Tree) (int, error) {
	if err := m.call("InsertTrees"); err != nil {
		return 0, err
	}
	if m.steal {
		return 0, nil
	}
	for i := 1; i < len(rows); i++ {
		if bytes.Compare(rows[i-1].Hash[:], rows[i].Hash[:]) >= 0 {
			return 0, fmt.Errorf("trees not sorted")
		}
	}
	for _, r := range rows {
		m.trees[r.Hash] = r
	}
	return len(rows), nil
}

func sum(s string) domain.Hash { return treehash.FileHash([]domain.Hash{{byte(len(s)), s[0]}}) }

func (m *memStore) chunk(s string) domain.Hash {
	h := domain.Hash{byte(len(s)), s[0], s[len(s)-1]}
	if _, ok := m.chunks[h]; !ok {
		m.nextID++
		m.chunks[h] = m.nextID
	}
	return h
}

func ptr(v int64) *int64 { return &v }

// request builds root -> dir "a" (files) and a kept "k", hashed for real.
func (m *memStore) request(keptHash domain.Hash, names ...string) usecase.ApplyPushRequest {
	var files []usecase.PushFileRow
	var fileEntries []treehash.FileEntry
	for _, n := range names {
		c := m.chunk(n)
		f := usecase.PushFileRow{Name: n, Mode: 0o644, SizeBytes: int64(len(n)), Encoding: "raw", Hash: treehash.FileHash([]domain.Hash{c}), TreeID: 2, ChunkHashes: []domain.Hash{c}}
		files = append(files, f)
		fileEntries = append(fileEntries, treehash.FileEntry{Name: n, Mode: 0o644, Hash: f.Hash})
	}
	aHash := treehash.TreeHash(fileEntries, nil)
	nodes := []usecase.PushNodeRow{{ID: 1, Name: "root", Mode: 0o444}, {ID: 2, Name: "a", Mode: 0o444, ParentID: ptr(1), Hash: aHash}}
	trees := []treehash.TreeEntry{{Name: "a", Hash: aHash}}
	if keptHash != (domain.Hash{}) {
		nodes = append(nodes, usecase.PushNodeRow{ID: 3, Name: "k", Mode: 0o444, ParentID: ptr(1), Hash: keptHash})
		trees = append(trees, treehash.TreeEntry{Name: "k", Hash: keptHash})
	}
	nodes[0].Hash = treehash.TreeHash(nil, trees)
	return usecase.ApplyPushRequest{Nodes: nodes, Files: files}
}

func TestWritePushes_StoresAndReuses(t *testing.T) {
	ctx := context.Background()
	m := newMemStore()
	first := m.request(domain.Hash{}, "x", "y")
	res, err := WritePushes(ctx, m, []usecase.ApplyPushRequest{first})
	require.NoError(t, err)
	require.Len(t, res.RootIDs, 1)
	require.Equal(t, 2, res.Trees)
	require.Equal(t, 2, res.Contents)
	require.Equal(t, 2, res.Links)

	// The same content again: nothing new.
	again, err := WritePushes(ctx, m, []usecase.ApplyPushRequest{first})
	require.NoError(t, err)
	require.Equal(t, res.RootIDs, again.RootIDs)
	require.Zero(t, again.Trees)
	require.Zero(t, again.Contents)

	// A later push keeps the stored "a" under the name k: its listing names
	// the stored tree.
	aHash := first.Nodes[1].Hash
	keep := m.request(aHash, "z")
	res, err = WritePushes(ctx, m, []usecase.ApplyPushRequest{keep})
	require.NoError(t, err)
	root := m.trees[keep.Nodes[0].Hash]
	entries, err := treelisting.Decode(root.Entries)
	require.NoError(t, err)
	require.Len(t, entries, 2)
	require.Equal(t, m.trees[aHash].ID, entries[1].ID, "k lists the stored tree")
	require.Equal(t, res.RootIDs[0], root.ID)

	// A kept hash that is neither stored nor in the write.
	_, err = WritePushes(ctx, m, []usecase.ApplyPushRequest{m.request(domain.Hash{9}, "z")})
	require.ErrorContains(t, err, "internal server error")
}

func TestWritePushes_BatchesAndOrder(t *testing.T) {
	ctx := context.Background()
	defer func(c, l, r, tr int) { contentBatch, linkBatch, resolveBatch, treeBatch = c, l, r, tr }(contentBatch, linkBatch, resolveBatch, treeBatch)
	contentBatch, linkBatch, resolveBatch, treeBatch = 2, 3, 2, 2
	m := newMemStore()
	var reqs []usecase.ApplyPushRequest
	for i := 0; i < 3; i++ {
		reqs = append(reqs, m.request(domain.Hash{}, fmt.Sprintf("f%d", i), fmt.Sprintf("g%d", i), "shared"))
	}
	res, err := WritePushes(ctx, m, reqs)
	require.NoError(t, err)
	require.Equal(t, 7, res.Contents, "six own contents and one shared")
	require.Equal(t, 7, res.Links)
	require.Equal(t, 6, res.Trees)
	require.Equal(t, 4, m.calls["UpsertContents"])
	require.Equal(t, 3, m.calls["InsertContentChunks"])
	require.Equal(t, 3, m.calls["ResolveTrees"])
	require.Equal(t, 3, m.calls["InsertTrees"])
}

func TestWritePushes_Errors(t *testing.T) {
	ctx := context.Background()
	for _, method := range []string{"ChunkIDs", "UpsertContents", "InsertContentChunks", "ResolveTrees", "InsertTrees"} {
		m := newMemStore()
		req := m.request(domain.Hash{}, "x")
		m.failOn = method
		_, err := WritePushes(ctx, m, []usecase.ApplyPushRequest{req})
		require.ErrorIs(t, err, errBoom, method)
	}

	m := newMemStore()
	req := m.request(domain.Hash{}, "x")
	m.steal = true
	_, err := WritePushes(ctx, m, []usecase.ApplyPushRequest{req})
	require.ErrorIs(t, err, ErrConcurrentTree)

	m = newMemStore()
	req = m.request(domain.Hash{}, "x")
	m.dropContent = true
	_, err = WritePushes(ctx, m, []usecase.ApplyPushRequest{req})
	require.ErrorContains(t, err, "database error")

	m = newMemStore()
	req = m.request(domain.Hash{}, "x")
	m.dropTree = true
	_, err = WritePushes(ctx, m, []usecase.ApplyPushRequest{req})
	require.ErrorContains(t, err, "database error")

	m = newMemStore()
	req = m.request(domain.Hash{}, "x")
	req.Files[0].ChunkHashes = []domain.Hash{{0xee}}
	_, err = WritePushes(ctx, m, []usecase.ApplyPushRequest{req})
	require.ErrorContains(t, err, "missing chunk data")

	m = newMemStore()
	req = m.request(domain.Hash{}, "x", "x")
	_, err = WritePushes(ctx, m, []usecase.ApplyPushRequest{req})
	require.Error(t, err, "a name twice in one directory")

	m = newMemStore()
	req = m.request(domain.Hash{}, "x")
	req.Nodes[1].Hash = domain.Hash{1}
	_, err = WritePushes(ctx, m, []usecase.ApplyPushRequest{req})
	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Contains(t, domErr.InternalMessage, "hashes to")

	for name, nodes := range map[string][]usecase.PushNodeRow{
		"none":         nil,
		"rooted":       {{ID: 1, ParentID: ptr(5)}},
		"duplicate id": {{ID: 1}, {ID: 1, ParentID: ptr(1)}},
		"two roots":    {{ID: 1}, {ID: 2}},
		"no parent":    {{ID: 1}, {ID: 2, ParentID: ptr(9)}},
		"cycle":        {{ID: 1}, {ID: 2, ParentID: ptr(3)}, {ID: 3, ParentID: ptr(2)}},
	} {
		_, err := WritePushes(ctx, newMemStore(), []usecase.ApplyPushRequest{{Nodes: nodes}})
		require.Error(t, err, name)
	}
	_, err = WritePushes(ctx, newMemStore(), []usecase.ApplyPushRequest{{Nodes: []usecase.PushNodeRow{{ID: 1}}, Files: []usecase.PushFileRow{{Name: "x", TreeID: 4}}}})
	require.Error(t, err)
}

func TestWritePushes_EmptyTree(t *testing.T) {
	m := newMemStore()
	res, err := WritePushes(context.Background(), m, []usecase.ApplyPushRequest{{Nodes: []usecase.PushNodeRow{{ID: 1, Name: "root", Hash: EmptyTreeHash}}}})
	require.NoError(t, err)
	require.Equal(t, EmptyListing, m.trees[EmptyTreeHash].Entries)
	require.Equal(t, m.trees[EmptyTreeHash].ID, res.RootIDs[0])

	// A kept leaf with the empty hash is stored too (it lists nothing).
	req := usecase.ApplyPushRequest{Nodes: []usecase.PushNodeRow{
		{ID: 1, Name: "root", Hash: treehash.TreeHash(nil, []treehash.TreeEntry{{Name: "e", Hash: EmptyTreeHash}})},
		{ID: 2, Name: "e", ParentID: ptr(1), Hash: EmptyTreeHash},
	}}
	_, err = WritePushes(context.Background(), newMemStore(), []usecase.ApplyPushRequest{req})
	require.NoError(t, err)
}

func TestRead(t *testing.T) {
	file := treelisting.Entry{Name: "f", Kind: treelisting.KindFile, Mode: 0o755, ID: 7, Hash: sum("f"), Size: 3, IsBinary: true, Encoding: "zstd"}
	twin := file
	twin.Name = "g"
	dir := treelisting.Entry{Name: "sub", Kind: treelisting.KindDir, Mode: 0o444, ID: 9, Hash: sum("sub")}
	entries, err := treelisting.Encode([]treelisting.Entry{file, twin, dir})
	require.NoError(t, err)

	got, err := FindDir(Row{ID: 1, Entries: entries}, "sub")
	require.NoError(t, err)
	require.Equal(t, &domain.TreeNode{ID: 9, Hash: dir.Hash, Name: "sub", Mode: 0o444}, got)
	_, err = FindDir(Row{ID: 1, Entries: entries}, "f")
	require.True(t, domain.IsErrorNotFound(err))
	_, err = FindDir(Row{ID: 1, Entries: entries}, "nope")
	require.True(t, domain.IsErrorNotFound(err))
	_, err = FindDir(Row{ID: 1, Entries: []byte{9}}, "sub")
	require.Error(t, err)
	_, err = FindDir(Row{ID: 1, Entries: []byte{1, 1}}, "sub")
	require.Error(t, err)

	level, err := DecodeLevel([]Row{{ID: 1, Entries: entries}, {ID: 2, Entries: entries}, {ID: 3, Entries: EmptyListing}})
	require.NoError(t, err)
	require.Len(t, level.Files[1], 2)
	require.Len(t, level.Dirs[2], 1)
	require.NotContains(t, level.Files, int64(3))
	require.Equal(t, []int64{7}, level.ContentIDs)
	require.Equal(t, int64(2), level.Files[2][0].TreeID)
	require.NotSame(t, level.Files[1][0], level.Files[2][0])
	_, err = DecodeLevel([]Row{{ID: 1, Entries: []byte{1, 5}}})
	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)

	chunks := map[int64][]domain.Chunk{7: {{ID: 1}, {ID: 2}}}
	AttachChunks(level.Files, chunks)
	level.Files[1][0].Chunks[0].ID = 99
	require.Equal(t, int64(1), level.Files[1][1].Chunks[0].ID, "names never share a chunk slice")
	require.Equal(t, int64(1), level.Files[2][0].Chunks[0].ID)

	root := RootNode(4, sum("r").Bytes())
	require.Equal(t, &domain.TreeNode{ID: 4, Hash: sum("r"), Name: "root", Mode: 0o444}, root)
}
