package treestore

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/repository/treecache"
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

func (m *memStore) ReadTrees(_ context.Context, ids []int64) ([]Row, error) {
	if err := m.call("ReadTrees"); err != nil {
		return nil, err
	}
	var out []Row
	for _, id := range ids {
		for _, t := range m.trees {
			if t.ID == id {
				out = append(out, Row{ID: t.ID, Hash: t.Hash.Bytes(), Entries: t.Entries})
			}
		}
	}
	return out, nil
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

// file is a written file whose content is its name.
func (m *memStore) file(name string) usecase.PushFileRow {
	c := m.chunk(name)
	return usecase.PushFileRow{Name: name, Mode: 0o644, SizeBytes: int64(len(name)), Encoding: "raw", Hash: treehash.FileHash([]domain.Hash{c}), ChunkHashes: []domain.Hash{c}}
}

// stored returns the stored tree of hash h.
func (m *memStore) stored(t *testing.T, h domain.Hash) Tree {
	t.Helper()
	tree, ok := m.trees[h]
	require.True(t, ok, "tree %s is stored", h)
	return tree
}

// entries decodes the stored tree of hash h.
func (m *memStore) entries(t *testing.T, h domain.Hash) []treelisting.Entry {
	t.Helper()
	entries, err := treelisting.Decode(m.stored(t, h).Entries)
	require.NoError(t, err)
	return entries
}

// fileEntry and dirEntry are hash inputs.
func fileEntry(f usecase.PushFileRow) treehash.FileEntry {
	return treehash.FileEntry{Name: f.Name, Mode: f.Mode, Hash: f.Hash}
}

// seed writes root -> a (files x, y) and root -> k (file kx): the base of
// the later pushes.
func seed(t *testing.T, m *memStore) (rootHash, aHash, kHash domain.Hash) {
	t.Helper()
	x, y, kx := m.file("x"), m.file("y"), m.file("kx")
	aHash = treehash.TreeHash([]treehash.FileEntry{fileEntry(x), fileEntry(y)}, nil)
	kHash = treehash.TreeHash([]treehash.FileEntry{fileEntry(kx)}, nil)
	rootHash = treehash.TreeHash(nil, []treehash.TreeEntry{{Name: "a", Hash: aHash}, {Name: "k", Hash: kHash}})
	_, err := WritePushes(context.Background(), m, []usecase.ApplyPushRequest{{Dirs: []usecase.PushDir{
		{ID: 1, Name: "root", Mode: 0o444, Hash: rootHash},
		{ID: 2, ParentID: ptr(1), Name: "a", Mode: 0o444, Hash: aHash, Files: []usecase.PushFileRow{x, y}},
		{ID: 3, ParentID: ptr(1), Name: "k", Mode: 0o555, Hash: kHash, Files: []usecase.PushFileRow{kx}},
	}}})
	require.NoError(t, err)
	return rootHash, aHash, kHash
}

// change writes z into a, replaces y and removes x, on the seeded base.
func change(t *testing.T, m *memStore, rootHash, aHash, kHash domain.Hash) usecase.ApplyPushRequest {
	t.Helper()
	y2, z := m.file("y2"), m.file("z")
	y2.Name = "y"
	newA := treehash.TreeHash([]treehash.FileEntry{fileEntry(y2), fileEntry(z)}, nil)
	newRoot := treehash.TreeHash(nil, []treehash.TreeEntry{{Name: "a", Hash: newA}, {Name: "k", Hash: kHash}})
	return usecase.ApplyPushRequest{Dirs: []usecase.PushDir{
		{ID: 1, Name: "root", Mode: 0o444, Hash: newRoot, BaseTreeID: m.stored(t, rootHash).ID},
		{ID: 2, ParentID: ptr(1), Name: "a", Mode: 0o444, Hash: newA, BaseTreeID: m.stored(t, aHash).ID,
			Files: []usecase.PushFileRow{z, y2}, Removed: []string{"x"}},
	}}
}

func TestWritePushes_StoresAndReuses(t *testing.T) {
	ctx := context.Background()
	m := newMemStore()
	rootHash, aHash, kHash := seed(t, m)
	require.Len(t, m.trees, 3)
	require.Len(t, m.contents, 3)
	require.Len(t, m.links, 3)
	require.Zero(t, m.calls["ReadTrees"], "nothing has a base")

	req := change(t, m, rootHash, aHash, kHash)
	m.calls = map[string]int{}
	res, err := WritePushes(ctx, m, []usecase.ApplyPushRequest{req})
	require.NoError(t, err)
	require.Equal(t, 2, res.Trees, "the new root and a")
	require.Equal(t, 2, res.Contents, "y2 and z: nothing for the carried-over k or its file")
	require.Equal(t, 2, res.Links)
	require.Equal(t, 2, res.Bases)
	require.Equal(t, 1, m.calls["ReadTrees"], "both base listings in one read")

	root := m.entries(t, req.Dirs[0].Hash)
	require.Len(t, root, 2)
	require.Equal(t, m.stored(t, kHash).ID, root[1].ID, "k is carried over from the base listing")
	require.Equal(t, 0o555, root[1].Mode, "with its stored mode")
	require.Equal(t, m.stored(t, req.Dirs[1].Hash).ID, root[0].ID, "a lists the new tree")
	require.Equal(t, res.RootIDs[0], m.stored(t, req.Dirs[0].Hash).ID)
	a := m.entries(t, req.Dirs[1].Hash)
	require.Equal(t, []string{"y", "z"}, []string{a[0].Name, a[1].Name})
	require.Equal(t, m.contents[req.Dirs[1].Files[1].Hash].ID, a[0].ID)

	// The same change again: every tree is stored, no base is read.
	m.calls = map[string]int{}
	again, err := WritePushes(ctx, m, []usecase.ApplyPushRequest{req})
	require.NoError(t, err)
	require.Equal(t, res.RootIDs, again.RootIDs)
	require.Zero(t, again.Trees)
	require.Zero(t, again.Contents)
	require.Zero(t, m.calls["ReadTrees"])
}

// TestWritePushes_FirstStoredWins: a content keeps its first stored size and
// the listing takes it; two directories of one hash store the first.
func TestWritePushes_FirstStoredWins(t *testing.T) {
	ctx := context.Background()
	m := newMemStore()
	x := m.file("x")
	h := treehash.TreeHash([]treehash.FileEntry{fileEntry(x)}, nil)
	_, err := WritePushes(ctx, m, []usecase.ApplyPushRequest{{Dirs: []usecase.PushDir{{ID: 1, Name: "root", Hash: h, Files: []usecase.PushFileRow{x}}}}})
	require.NoError(t, err)

	bigger := x
	bigger.SizeBytes = 99
	other := treehash.TreeHash([]treehash.FileEntry{fileEntry(x), {Name: "y", Mode: 0o644, Hash: x.Hash}}, nil)
	yRow := bigger
	yRow.Name = "y"
	_, err = WritePushes(ctx, m, []usecase.ApplyPushRequest{{Dirs: []usecase.PushDir{
		{ID: 1, Name: "root", Hash: other, BaseTreeID: m.stored(t, h).ID, Files: []usecase.PushFileRow{yRow}},
	}}})
	require.NoError(t, err)
	got := m.entries(t, other)
	require.Equal(t, int64(1), got[1].Size, "the stored size, not the pushed one")
}

func TestWritePushes_RebaseWritesSeveralRequests(t *testing.T) {
	ctx := context.Background()
	m := newMemStore()
	rootHash, aHash, kHash := seed(t, m)
	first := change(t, m, rootHash, aHash, kHash)
	// The second commit changes k on the same base; a is replayed as in the
	// first (same hash, so stored once).
	k2 := m.file("k2")
	newK := treehash.TreeHash([]treehash.FileEntry{{Name: "kx", Mode: 0o644, Hash: m.file("kx").Hash}, fileEntry(k2)}, nil)
	newRoot := treehash.TreeHash(nil, []treehash.TreeEntry{{Name: "a", Hash: first.Dirs[1].Hash}, {Name: "k", Hash: newK}})
	second := usecase.ApplyPushRequest{Dirs: []usecase.PushDir{
		{ID: 1, Name: "root", Mode: 0o444, Hash: newRoot, BaseTreeID: m.stored(t, rootHash).ID},
		first.Dirs[1],
		{ID: 3, ParentID: ptr(1), Name: "k", Mode: 0o444, Hash: newK, BaseTreeID: m.stored(t, kHash).ID, Files: []usecase.PushFileRow{k2}},
	}}
	res, err := WritePushes(ctx, m, []usecase.ApplyPushRequest{first, second})
	require.NoError(t, err)
	require.Equal(t, 4, res.Trees, "two roots, a and k")
	require.Equal(t, 3, res.Bases)
	require.Len(t, res.RootIDs, 2)
	root := m.entries(t, newRoot)
	require.Equal(t, m.stored(t, first.Dirs[1].Hash).ID, root[0].ID)
}

func TestWritePushes_BatchesAndOrder(t *testing.T) {
	ctx := context.Background()
	defer func(c, l, r, tr, b int) { contentBatch, linkBatch, resolveBatch, treeBatch, baseBatch = c, l, r, tr, b }(contentBatch, linkBatch, resolveBatch, treeBatch, baseBatch)
	contentBatch, linkBatch, resolveBatch, treeBatch, baseBatch = 2, 3, 2, 2, 1
	m := newMemStore()
	var reqs []usecase.ApplyPushRequest
	for i := 0; i < 3; i++ {
		var files []usecase.PushFileRow
		var hashes []treehash.FileEntry
		for _, n := range []string{fmt.Sprintf("f%d", i), fmt.Sprintf("g%d", i), "shared"} {
			f := m.file(n)
			files = append(files, f)
			hashes = append(hashes, fileEntry(f))
		}
		a := treehash.TreeHash(hashes, nil)
		reqs = append(reqs, usecase.ApplyPushRequest{Dirs: []usecase.PushDir{
			{ID: 1, Name: "root", Hash: treehash.TreeHash(nil, []treehash.TreeEntry{{Name: "a", Hash: a}})},
			{ID: 2, ParentID: ptr(1), Name: "a", Hash: a, Files: files},
		}})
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

	// Three bases in batches of one.
	rootHash, aHash, kHash := seed(t, m)
	req := change(t, m, rootHash, aHash, kHash)
	req.Dirs = append(req.Dirs, usecase.PushDir{ID: 3, ParentID: ptr(1), Name: "k", Hash: kHash, BaseTreeID: m.stored(t, kHash).ID})
	m.calls = map[string]int{}
	// k rebuilt without a change hashes as stored: nothing to read for it,
	// and nothing for root and a either once stored. Read them all fresh by
	// changing k's mode-free content: add a file.
	kz := m.file("kz")
	req.Dirs[2].Files = []usecase.PushFileRow{kz}
	req.Dirs[2].Hash = treehash.TreeHash([]treehash.FileEntry{{Name: "kx", Mode: 0o644, Hash: m.file("kx").Hash}, fileEntry(kz)}, nil)
	req.Dirs[0].Hash = treehash.TreeHash(nil, []treehash.TreeEntry{{Name: "a", Hash: req.Dirs[1].Hash}, {Name: "k", Hash: req.Dirs[2].Hash}})
	res, err = WritePushes(ctx, m, []usecase.ApplyPushRequest{req})
	require.NoError(t, err)
	require.Equal(t, 3, res.Bases)
	require.Equal(t, 3, m.calls["ReadTrees"])
}

func TestWritePushes_Errors(t *testing.T) {
	ctx := context.Background()
	fresh := func() (*memStore, usecase.ApplyPushRequest) {
		m := newMemStore()
		rootHash, aHash, kHash := seed(t, m)
		m.calls = map[string]int{}
		return m, change(t, m, rootHash, aHash, kHash)
	}
	for _, method := range []string{"ChunkIDs", "UpsertContents", "InsertContentChunks", "ResolveTrees", "ReadTrees", "InsertTrees"} {
		m, req := fresh()
		m.failOn = method
		_, err := WritePushes(ctx, m, []usecase.ApplyPushRequest{req})
		require.ErrorIs(t, err, errBoom, method)
	}

	m, req := fresh()
	m.steal = true
	_, err := WritePushes(ctx, m, []usecase.ApplyPushRequest{req})
	require.ErrorIs(t, err, ErrConcurrentTree)

	m, req = fresh()
	m.dropContent = true
	_, err = WritePushes(ctx, m, []usecase.ApplyPushRequest{req})
	require.ErrorContains(t, err, "database error")

	m, req = fresh()
	m.dropTree = true
	_, err = WritePushes(ctx, m, []usecase.ApplyPushRequest{req})
	require.ErrorContains(t, err, "database error")

	m, req = fresh()
	req.Dirs[1].Files[0].ChunkHashes = []domain.Hash{{0xee}}
	_, err = WritePushes(ctx, m, []usecase.ApplyPushRequest{req})
	require.ErrorContains(t, err, "missing chunk data")

	internal := func(t *testing.T, err error, want string) {
		t.Helper()
		var domErr *domain.Error
		require.ErrorAs(t, err, &domErr)
		require.Equal(t, 500, domErr.Code)
		require.Contains(t, domErr.InternalMessage+domErr.Message, want)
	}

	// The written listing does not hash to the request's hash.
	m, req = fresh()
	req.Dirs[1].Hash = domain.Hash{1}
	req.Dirs[0].Hash = domain.Hash{2}
	_, err = WritePushes(ctx, m, []usecase.ApplyPushRequest{req})
	internal(t, err, "hashes to")

	// A change that does not fit the base listing.
	m, req = fresh()
	req.Dirs[1].Removed = []string{"nope"}
	_, err = WritePushes(ctx, m, []usecase.ApplyPushRequest{req})
	internal(t, err, `deleted "nope" is not in the listing`)

	// A base the project does not store.
	m, req = fresh()
	req.Dirs[1].BaseTreeID = 999
	_, err = WritePushes(ctx, m, []usecase.ApplyPushRequest{req})
	internal(t, err, "base tree 999")

	// A stored base listing that does not decode.
	for _, broken := range [][]byte{{9}, {treelisting.Version1, 2, 0}} {
		m, req = fresh()
		for h, tree := range m.trees {
			if tree.ID == req.Dirs[1].BaseTreeID {
				tree.Entries = broken
				m.trees[h] = tree
			}
		}
		_, err = WritePushes(ctx, m, []usecase.ApplyPushRequest{req})
		require.ErrorContains(t, err, "database error")
	}

	// A file name the codec refuses.
	m, req = fresh()
	req.Dirs[1].Files[0].Name = "a/b"
	_, err = WritePushes(ctx, m, []usecase.ApplyPushRequest{req})
	require.Error(t, err)

	for name, dirs := range map[string][]usecase.PushDir{
		"none":         nil,
		"rooted":       {{ID: 1, ParentID: ptr(5)}},
		"duplicate id": {{ID: 1}, {ID: 1, ParentID: ptr(1)}},
		"two roots":    {{ID: 1}, {ID: 2}},
		"no parent":    {{ID: 1}, {ID: 2, ParentID: ptr(9)}},
		"child first":  {{ID: 1}, {ID: 3, ParentID: ptr(2)}, {ID: 2, ParentID: ptr(1)}},
		"file twice":   {{ID: 1, Files: []usecase.PushFileRow{{Name: "x"}, {Name: "x"}}}},
		"file and dir": {{ID: 1, Files: []usecase.PushFileRow{{Name: "x"}}}, {ID: 2, ParentID: ptr(1), Name: "x"}},
		"removed too":  {{ID: 1, Files: []usecase.PushFileRow{{Name: "x"}}, Removed: []string{"x"}}},
	} {
		_, err := WritePushes(ctx, newMemStore(), []usecase.ApplyPushRequest{{Dirs: dirs}})
		require.Error(t, err, name)
	}
}

func TestWritePushes_EmptyTree(t *testing.T) {
	m := newMemStore()
	res, err := WritePushes(context.Background(), m, []usecase.ApplyPushRequest{{Dirs: []usecase.PushDir{{ID: 1, Name: "root", Hash: EmptyTreeHash}}}})
	require.NoError(t, err)
	require.Equal(t, EmptyListing, m.trees[EmptyTreeHash].Entries)
	require.Equal(t, m.trees[EmptyTreeHash].ID, res.RootIDs[0])

	// Removing everything from a stored root stores the empty tree.
	m = newMemStore()
	rootHash, _, _ := seed(t, m)
	res, err = WritePushes(context.Background(), m, []usecase.ApplyPushRequest{{Dirs: []usecase.PushDir{
		{ID: 1, Name: "root", Hash: EmptyTreeHash, BaseTreeID: m.stored(t, rootHash).ID, Removed: []string{"k", "a"}},
	}}})
	require.NoError(t, err)
	require.Equal(t, m.trees[EmptyTreeHash].ID, res.RootIDs[0])
	require.Equal(t, EmptyListing, m.trees[EmptyTreeHash].Entries)
}

func TestHashEntries(t *testing.T) {
	f := treelisting.Entry{Name: "f", Mode: 0o755, Hash: sum("f")}
	d := treelisting.Entry{Name: "d", Kind: treelisting.KindDir, Hash: sum("d")}
	require.Equal(t,
		treehash.TreeHash([]treehash.FileEntry{{Name: "f", Mode: 0o755, Hash: f.Hash}}, []treehash.TreeEntry{{Name: "d", Hash: d.Hash}}),
		HashEntries([]treelisting.Entry{d, f}))
	require.Equal(t, EmptyTreeHash, HashEntries(nil))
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

	src := newFakeSource(Row{ID: 1, Entries: entries}, Row{ID: 2, Entries: entries}, Row{ID: 3, Entries: EmptyListing})
	level, err := NewReader(src, nil).Level(context.Background(), []int64{1, 2, 3})
	require.NoError(t, err)
	require.Len(t, level.Files[1], 2)
	require.Len(t, level.Dirs[2], 1)
	require.NotContains(t, level.Files, int64(3))
	require.Equal(t, []int64{7}, level.ContentIDs)
	require.Equal(t, int64(2), level.Files[2][0].TreeID)
	require.NotSame(t, level.Files[1][0], level.Files[2][0])

	chunks := map[int64][]domain.Chunk{7: {{ID: 1}, {ID: 2}}}
	AttachChunks(level.Files, chunks)
	level.Files[1][0].Chunks[0].ID = 99
	require.Equal(t, int64(1), level.Files[1][1].Chunks[0].ID, "names never share a chunk slice")
	require.Equal(t, int64(1), level.Files[2][0].Chunks[0].ID)

	root := RootNode(4, sum("r").Bytes())
	require.Equal(t, &domain.TreeNode{ID: 4, Hash: sum("r"), Name: "root", Mode: 0o444}, root)
}

// storedTree is the stored tree of id decoded as the cache keeps it.
func (m *memStore) storedTree(t *testing.T, id, projectID int64) *treecache.Tree {
	t.Helper()
	for _, tree := range m.trees {
		if tree.ID == id {
			entries, err := treelisting.Decode(tree.Entries)
			require.NoError(t, err)
			return treecache.NewTree(id, projectID, tree.Hash, entries)
		}
	}
	t.Fatalf("tree %d is not stored", id)
	return nil
}

// TestWritePushesCached_ListsWhatToCacheAfterCommit: the write never fills
// the cache itself; it returns the listings it inserted and the bases it
// read, decoded exactly as a read of the stored rows decodes them.
func TestWritePushesCached_ListsWhatToCacheAfterCommit(t *testing.T) {
	ctx := context.Background()
	m := newMemStore()
	rootHash, aHash, kHash := seed(t, m)
	req := change(t, m, rootHash, aHash, kHash)
	req.ProjectID = 4
	cache := treecache.New(1 << 20)
	res, err := WritePushesCached(ctx, m, cache, []usecase.ApplyPushRequest{req})
	require.NoError(t, err)
	require.Zero(t, cache.Stats().Entries, "the write never fills the cache")
	require.Equal(t, 2, res.Bases)
	require.Len(t, res.Cacheable, 4, "two bases read and two trees written")
	ids := map[int64]bool{}
	for _, tree := range res.Cacheable {
		ids[tree.ID()] = true
		require.Equal(t, int64(4), tree.ProjectID())
		stored := m.storedTree(t, tree.ID(), 4)
		require.Equal(t, stored.Hash(), tree.Hash())
		require.Equal(t, stored.TreeEntries(), tree.TreeEntries())
		require.Equal(t, stored.Size(), tree.Size(), "a written listing is compacted like a decoded one")
	}
	for _, d := range req.Dirs {
		require.True(t, ids[d.BaseTreeID], "base %d", d.BaseTreeID)
		require.True(t, ids[m.stored(t, d.Hash).ID], "new tree %s", d.Hash)
	}

	// Without a cache nothing is collected.
	m2 := newMemStore()
	r2, a2, k2 := seed(t, m2)
	res, err = WritePushes(ctx, m2, []usecase.ApplyPushRequest{change(t, m2, r2, a2, k2)})
	require.NoError(t, err)
	require.Nil(t, res.Cacheable)
}

// TestWritePushesCached_ReadsCachedBasesOfItsProjectOnly: a base listing the
// cache holds for the project is not read again; one cached for another
// project is not taken (the table read stays scoped to the project).
func TestWritePushesCached_ReadsCachedBasesOfItsProjectOnly(t *testing.T) {
	ctx := context.Background()
	fresh := func() (*memStore, usecase.ApplyPushRequest) {
		m := newMemStore()
		rootHash, aHash, kHash := seed(t, m)
		req := change(t, m, rootHash, aHash, kHash)
		req.ProjectID = 4
		m.calls = map[string]int{}
		return m, req
	}

	m, req := fresh()
	cache := treecache.New(1 << 20)
	for _, d := range req.Dirs {
		cache.PutTree(m.storedTree(t, d.BaseTreeID, 4))
	}
	res, err := WritePushesCached(ctx, m, cache, []usecase.ApplyPushRequest{req})
	require.NoError(t, err)
	require.Zero(t, m.calls["ReadTrees"], "both bases came from the cache")
	require.Zero(t, res.Bases)
	require.Len(t, res.Cacheable, 2, "only the new trees")
	require.Equal(t, 2, res.Trees)

	// Cached under another project, and listing something else: not used
	// (were it used, the merged listing would not hash to the request's).
	m, req = fresh()
	cache = treecache.New(1 << 20)
	for _, d := range req.Dirs {
		cache.PutTree(treecache.NewTree(d.BaseTreeID, 5, domain.Hash{}, nil))
	}
	res, err = WritePushesCached(ctx, m, cache, []usecase.ApplyPushRequest{req})
	require.NoError(t, err)
	require.Equal(t, 1, m.calls["ReadTrees"])
	require.Equal(t, 2, res.Bases)
}

// TestWritePushes_ResolvesChunksPerContentBatch: the chunks are resolved
// for one batch of contents at a time, right before the batch is upserted,
// so a write never holds the chunk ids of the whole push.
func TestWritePushes_ResolvesChunksPerContentBatch(t *testing.T) {
	ctx := context.Background()
	defer func(c int) { contentBatch = c }(contentBatch)
	contentBatch = 2
	m := newMemStore()
	var files []usecase.PushFileRow
	var entries []treehash.FileEntry
	for _, n := range []string{"a1", "b2", "c3", "d4", "e5"} {
		f := m.file(n)
		files = append(files, f)
		entries = append(entries, fileEntry(f))
	}
	a := treehash.TreeHash(entries, nil)
	res, err := WritePushes(ctx, m, []usecase.ApplyPushRequest{{Dirs: []usecase.PushDir{
		{ID: 1, Name: "root", Hash: treehash.TreeHash(nil, []treehash.TreeEntry{{Name: "a", Hash: a}})},
		{ID: 2, ParentID: ptr(1), Name: "a", Hash: a, Files: files},
	}}})
	require.NoError(t, err)
	require.Equal(t, 5, res.Contents)
	require.Equal(t, 5, res.Links)
	require.Equal(t, 3, m.calls["ChunkIDs"], "one lookup per batch of two contents")
	require.Equal(t, 3, m.calls["UpsertContents"])
	for _, l := range m.links {
		require.NotZero(t, l.ChunkID)
	}
}

// TestWritePushes_MissingChunkIsTheFirstInFileOrder: contents are written in
// hash order, batch by batch, yet a push with several missing chunks is
// refused naming the first one in file order, as a lookup of the whole push
// would.
func TestWritePushes_MissingChunkIsTheFirstInFileOrder(t *testing.T) {
	ctx := context.Background()
	defer func(c int) { contentBatch = c }(contentBatch)
	contentBatch = 1
	m := newMemStore()
	missing := func(b byte) usecase.PushFileRow {
		c := domain.Hash{0xee, b}
		return usecase.PushFileRow{Name: fmt.Sprintf("m%d", b), Mode: 0o644, SizeBytes: 1, Hash: treehash.FileHash([]domain.Hash{c}), ChunkHashes: []domain.Hash{c}}
	}
	first, second := missing(1), missing(2)
	if bytes.Compare(first.Hash[:], second.Hash[:]) < 0 {
		// The second file's content must come first in hash order.
		first, second = second, first
		first.Name, second.Name = "m1", "m2"
	}
	files := []usecase.PushFileRow{m.file("ok"), first, second}
	var entries []treehash.FileEntry
	for _, f := range files {
		entries = append(entries, fileEntry(f))
	}
	root := treehash.TreeHash(entries, nil)
	_, err := WritePushes(ctx, m, []usecase.ApplyPushRequest{{Dirs: []usecase.PushDir{{ID: 1, Name: "root", Hash: root, Files: files}}}})
	require.EqualError(t, err, "missing chunk data for "+first.ChunkHashes[0].String())

	m.failOn = "ChunkIDs"
	_, err = WritePushes(ctx, m, []usecase.ApplyPushRequest{{Dirs: []usecase.PushDir{{ID: 1, Name: "root", Hash: root, Files: files}}}})
	require.ErrorIs(t, err, errBoom)
}

// TestWritePushesCached_BoundsTheListingsToCache: a write collects new
// listings for the cache only up to a quarter of its budget (roots always),
// so a first push of a big tree does not hold every listing until it
// commits.
func TestWritePushesCached_BoundsTheListingsToCache(t *testing.T) {
	ctx := context.Background()
	m := newMemStore()
	rootHash, aHash, kHash := seed(t, m)
	req := change(t, m, rootHash, aHash, kHash)
	req.ProjectID = 4
	res, err := WritePushesCached(ctx, m, treecache.New(cacheableShare), []usecase.ApplyPushRequest{req})
	require.NoError(t, err)
	require.Equal(t, 2, res.Bases, "the bases read are always listed")
	require.Len(t, res.Cacheable, 3, "two bases and the new root, not the new a")
	require.Equal(t, m.stored(t, req.Dirs[0].Hash).ID, res.Cacheable[2].ID())
}
