package usecase

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/nipalab/nipa/internal/chunker"
	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/externals"
	"github.com/nipalab/nipa/internal/snow"
	"github.com/nipalab/nipa/internal/treehash"
)

// extChunks is a chunk reader over a map, counting reads.
type extChunks struct {
	data      map[domain.Hash][]byte
	gets      int
	prefetch  int
	getErr    error
	prefetchE error
}

func (m *extChunks) Get(_ context.Context, _ snow.ID, hash domain.Hash) ([]byte, error) {
	m.gets++
	if m.getErr != nil {
		return nil, m.getErr
	}
	data, ok := m.data[hash]
	if !ok {
		return nil, domain.NewErrorNotFound("chunk not found")
	}
	return data, nil
}

func (m *extChunks) Prefetch(context.Context, snow.ID, []domain.Hash) error {
	m.prefetch++
	return m.prefetchE
}

// encodedFile encodes content as a client would and stores its chunks in m.
func (m *extChunks) encodedFile(t *testing.T, path, content string) *domain.PushFile {
	t.Helper()
	encoding, chunks, err := chunker.EncodeBytes([]byte(content), path, false, "")
	require.NoError(t, err)
	if m.data == nil {
		m.data = map[domain.Hash][]byte{}
	}
	hashes := make([]domain.Hash, 0, len(chunks))
	for _, c := range chunks {
		m.data[c.Hash] = c.Data
		hashes = append(hashes, c.Hash)
	}
	return &domain.PushFile{Path: path, Mode: 0o644, SizeBytes: int64(len(content)), Encoding: encoding,
		FileHash: treehash.FileHash(hashes), ChunkHashes: hashes}
}

func plainFile(t *testing.T, path string) *domain.PushFile {
	t.Helper()
	ch, fh := chunkAndFileHash(t, path)
	return &domain.PushFile{Path: path, Mode: 0o644, SizeBytes: int64(len(path)), FileHash: fh, ChunkHashes: []domain.Hash{ch}}
}

const validExternals = "# externals\nvendor/ext  /acme/engine  commit=4fz1k9q2ab\nart  ../art  tag=v1\n"

// firstPush runs a push onto an empty branch (no base tree) with the given
// chunk reader; apply reports whether ApplyPush must be reached.
func firstPush(t *testing.T, chunks chunkReader, apply bool, files []*domain.PushFile) error {
	t.Helper()
	uc, perm, repo, pushRepo, ctx := newPushFixture(t)
	if chunks != nil {
		uc.WithContentReader(chunks)
	}
	perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).Return(true)
	repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "main").
		Return(&domain.Branch{ID: 5, ProjectID: 1, Name: "main"}, nil)
	if apply {
		pushRepo.EXPECT().ApplyPush(gomock.Any(), gomock.Any()).Return(nil)
	}
	_, err := uc.Push(ctx, snow.ID(1), "main", "", "msg", files, nil, "", "")
	return err
}

// basePush runs a push onto a head whose root listing is root. Strict mocks:
// any repository call not expected here (or by expect) fails the test.
func basePush(t *testing.T, chunks chunkReader, root []domain.TreeEntry, expect func(*MockbranchRepository), apply bool, files []*domain.PushFile, removed []string) error {
	t.Helper()
	uc, perm, repo, pushRepo, ctx := newPushFixture(t)
	if chunks != nil {
		uc.WithContentReader(chunks)
	}
	perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).Return(true)
	headID := snow.ID(9)
	repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "main").
		Return(&domain.Branch{ID: 5, ProjectID: 1, Name: "main", CommitID: &headID}, nil)
	repo.EXPECT().GetCommit(gomock.Any(), headID).
		Return(&domain.Commit{ID: headID, TreeID: 100, Hash: domain.Hash{5}}, nil)
	repo.EXPECT().GetTreeNode(gomock.Any(), int64(100)).Return(&domain.TreeNode{ID: 100, Name: "root"}, nil)
	repo.EXPECT().ListTreeEntries(gomock.Any(), int64(100)).Return(root, nil)
	for _, e := range root {
		if e.IsDir {
			repo.EXPECT().ListTreeEntries(gomock.Any(), e.ID).Return(nil, nil).AnyTimes()
		}
	}
	if expect != nil {
		expect(repo)
	}
	if apply {
		pushRepo.EXPECT().ApplyPush(gomock.Any(), gomock.Any()).Return(nil)
	}
	_, err := uc.Push(ctx, snow.ID(1), "main", "", "msg", files, removed, "", headID.Base36())
	return err
}

// storedExternalsEntry is the root listing entry of a stored .nipaexternals
// with content id 77, whose one chunk m serves.
func storedExternalsEntry(t *testing.T, m *extChunks, content string) (domain.TreeEntry, func(*MockbranchRepository)) {
	t.Helper()
	f := m.encodedFile(t, externals.FileName, content)
	entry := domain.TreeEntry{Name: externals.FileName, Mode: 0o644, ID: 77, Hash: f.FileHash, SizeBytes: f.SizeBytes, Encoding: f.Encoding}
	chunks := make([]domain.Chunk, 0, len(f.ChunkHashes))
	for _, h := range f.ChunkHashes {
		chunks = append(chunks, domain.Chunk{Hash: h})
	}
	return entry, func(repo *MockbranchRepository) {
		repo.EXPECT().ListChunksByFiles(gomock.Any(), []int64{77}).Return(map[int64][]domain.Chunk{77: chunks}, nil)
	}
}

func TestPushExternals_MalformedFileRefusedWithLine(t *testing.T) {
	for name, content := range map[string]string{
		"duplicate path":   "a  ../x  commit=4fz1k9q2ab\na  ../y  commit=4fz1k9q2ab\n",
		"conflict markers": "a  ../x  commit=4fz1k9q2ab\n<<<<<<< ours\nb ../y commit=1\n=======\n",
		"float no branch":  "a  ../x  float\n",
	} {
		t.Run(name, func(t *testing.T) {
			m := &extChunks{}
			err := firstPush(t, m, false, []*domain.PushFile{m.encodedFile(t, externals.FileName, content)})
			require400(t, err, ".nipaexternals:")
			_, perr := externals.Parse([]byte(content))
			require.Equal(t, perr.Error(), err.(*domain.Error).Message)
		})
	}
}

func TestPushExternals_ValidFileAccepted(t *testing.T) {
	m := &extChunks{}
	content := validExternals + "x ../y commit=4fz1k9q2ab futureopt=1\n" // unknown option: a warning only
	require.NoError(t, firstPush(t, m, true, []*domain.PushFile{m.encodedFile(t, externals.FileName, content), plainFile(t, "src/main.go")}))
	require.Equal(t, 1, m.gets, "one chunk read, no prefetch for one chunk")
	require.Zero(t, m.prefetch)
}

func TestPushExternals_FileUnderPushedExternalRefused(t *testing.T) {
	m := &extChunks{}
	files := []*domain.PushFile{
		m.encodedFile(t, externals.FileName, validExternals),
		plainFile(t, "vendor/ext/a.txt"),
		plainFile(t, "art"),
		plainFile(t, "vendor/extfoo/ok.txt"),
	}
	err := firstPush(t, m, false, files)
	require400(t, err, `path "vendor/ext/a.txt" is inside external "vendor/ext" declared in .nipaexternals`)
	require.Contains(t, err.Error(), `path "art" is inside external "art"`)
	require.NotContains(t, err.Error(), "extfoo")
}

func TestPushExternals_CaseInsensitiveRefused(t *testing.T) {
	m := &extChunks{}
	files := []*domain.PushFile{
		m.encodedFile(t, externals.FileName, validExternals),
		plainFile(t, "Vendor/Ext/x"),
		plainFile(t, "ART"),
		plainFile(t, "Vendor/ExtFoo/ok.txt"),
	}
	err := firstPush(t, m, false, files)
	require400(t, err, `path "Vendor/Ext/x" is inside external "vendor/ext" declared in .nipaexternals`)
	require.Contains(t, err.Error(), `path "ART" is inside external "art"`)
	require.NotContains(t, err.Error(), "ExtFoo")
}

func TestExternalsBoundary_FoldsUnicode(t *testing.T) {
	declared := []string{"Straße/Kit"} // Kelvin sign
	require400(t, externalsBoundary(declared, []*domain.PushFile{{Path: "STRAẞE/kit/a"}}), `inside external "Straße/Kit"`)
	require.NoError(t, externalsBoundary(declared, []*domain.PushFile{{Path: "straße/kitten/a"}, {Path: "straße"}}))
}

func TestPushExternals_SiblingPrefixNotRefused(t *testing.T) {
	m := &extChunks{}
	files := []*domain.PushFile{
		m.encodedFile(t, externals.FileName, validExternals),
		plainFile(t, "vendor/extfoo/a.txt"),
		plainFile(t, "vendor/ex"),
		plainFile(t, "artwork/a.png"),
	}
	require.NoError(t, firstPush(t, m, true, files))
}

func TestPushExternals_FileUnderBaseExternalRefused(t *testing.T) {
	m := &extChunks{}
	entry, expect := storedExternalsEntry(t, m, validExternals)
	root := []domain.TreeEntry{entry, {Name: "vendor", IsDir: true, ID: 101, Hash: domain.Hash{1}}}
	err := basePush(t, m, root, expect, false, []*domain.PushFile{plainFile(t, "vendor/ext/deep/a.txt")}, nil)
	require400(t, err, `path "vendor/ext/deep/a.txt" is inside external "vendor/ext" declared in .nipaexternals`)
}

func TestPushExternals_PushedFileReplacesBaseDeclarations(t *testing.T) {
	m := &extChunks{}
	entry, _ := storedExternalsEntry(t, m, "old  ../old  commit=4fz1k9q2ab\n")
	root := []domain.TreeEntry{entry}
	pushed := m.encodedFile(t, externals.FileName, "new  ../new  commit=4fz1k9q2ab\n")

	// The base file is not read: the pushed one is the new tree's.
	require.NoError(t, basePush(t, m, root, nil, true, []*domain.PushFile{pushed, plainFile(t, "old/a.txt")}, nil))
	err := basePush(t, m, root, nil, false, []*domain.PushFile{pushed, plainFile(t, "new/a.txt")}, nil)
	require400(t, err, `path "new/a.txt" is inside external "new"`)
}

func TestPushExternals_RemovalsAlwaysAllowed(t *testing.T) {
	m := &extChunks{}
	entry, expect := storedExternalsEntry(t, m, validExternals)
	root := []domain.TreeEntry{entry, {Name: "vendor", IsDir: true, ID: 101, Hash: domain.Hash{1}}}

	t.Run("removing files under an external reads nothing", func(t *testing.T) {
		uc, perm, repo, pushRepo, ctx := newPushFixture(t)
		uc.WithContentReader(m)
		perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).Return(true)
		headID := snow.ID(9)
		repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "main").
			Return(&domain.Branch{ID: 5, ProjectID: 1, Name: "main", CommitID: &headID}, nil)
		repo.EXPECT().GetCommit(gomock.Any(), headID).Return(&domain.Commit{ID: headID, TreeID: 100, Hash: domain.Hash{5}}, nil)
		repo.EXPECT().GetTreeNode(gomock.Any(), int64(100)).Return(&domain.TreeNode{ID: 100, Name: "root"}, nil)
		repo.EXPECT().ListTreeEntries(gomock.Any(), int64(100)).Return(root, nil)
		repo.EXPECT().ListTreeEntries(gomock.Any(), int64(101)).Return([]domain.TreeEntry{{Name: "ext", IsDir: true, ID: 102, Hash: domain.Hash{2}}}, nil)
		repo.EXPECT().ListTreeEntries(gomock.Any(), int64(102)).Return([]domain.TreeEntry{{Name: "a.txt", Hash: domain.Hash{3}}}, nil)
		pushRepo.EXPECT().ApplyPush(gomock.Any(), gomock.Any()).Return(nil)
		before := m.gets
		_, err := uc.Push(ctx, snow.ID(1), "main", "", "msg", nil, []string{"vendor/ext/a.txt"}, "", headID.Base36())
		require.NoError(t, err)
		require.Equal(t, before, m.gets)
	})

	t.Run("removing the file frees its paths without reading it", func(t *testing.T) {
		before := m.gets
		require.NoError(t, basePush(t, m, root, nil, true, []*domain.PushFile{plainFile(t, "vendor/ext/a.txt")}, []string{externals.FileName}))
		require.Equal(t, before, m.gets)
	})

	t.Run("a written file outside the externals reads the base file once", func(t *testing.T) {
		before := m.gets
		require.NoError(t, basePush(t, m, root, expect, true, []*domain.PushFile{plainFile(t, "src/a.txt")}, nil))
		require.Equal(t, before+1, m.gets)
	})
}

// TestPushExternals_NoFileNoExtraCalls pins the cost of a push whose tree has
// no .nipaexternals: the strict mocks allow no chunk list read, and no chunk
// is read, even without a content reader.
func TestPushExternals_NoFileNoExtraCalls(t *testing.T) {
	root := []domain.TreeEntry{{Name: "a.txt", Hash: domain.Hash{3}}, {Name: "vendor", IsDir: true, ID: 101, Hash: domain.Hash{1}}}
	require.NoError(t, basePush(t, nil, root, nil, true, []*domain.PushFile{plainFile(t, "vendor/ext/a.txt"), plainFile(t, "b.txt")}, nil))
	m := &extChunks{}
	require.NoError(t, basePush(t, m, root, nil, true, []*domain.PushFile{plainFile(t, "vendor/ext/a.txt")}, nil))
	require.Zero(t, m.gets)
	// A folder named like the file declares nothing.
	dirRoot := []domain.TreeEntry{{Name: externals.FileName, IsDir: true, ID: 103, Hash: domain.Hash{4}}}
	require.NoError(t, basePush(t, m, dirRoot, nil, true, []*domain.PushFile{plainFile(t, "x/a.txt")}, nil))
	require.Zero(t, m.gets)
}

func TestPushExternals_OversizeRefused(t *testing.T) {
	big := strings.Repeat("# padding line for the externals file size cap\n", MaxExternalsFileSize/40)
	t.Run("declared size", func(t *testing.T) {
		m := &extChunks{}
		err := firstPush(t, m, false, []*domain.PushFile{m.encodedFile(t, externals.FileName, big)})
		require400(t, err, "larger than 64 KiB")
		require.Zero(t, m.gets, "refused from the size alone")
	})
	t.Run("decoded content larger than the row claims", func(t *testing.T) {
		m := &extChunks{}
		f := m.encodedFile(t, externals.FileName, big)
		f.SizeBytes = 10
		err := firstPush(t, m, false, []*domain.PushFile{f})
		require400(t, err, "larger than 64 KiB")
		require.Greater(t, len(f.ChunkHashes), 0)
	})
}

func TestPushExternals_BrokenBaseFileDeclaresNothing(t *testing.T) {
	t.Run("malformed", func(t *testing.T) {
		m := &extChunks{}
		entry, expect := storedExternalsEntry(t, m, "a ../x commit=4fz1k9q2ab\na ../y commit=4fz1k9q2ab\n")
		require.NoError(t, basePush(t, m, []domain.TreeEntry{entry}, expect, true, []*domain.PushFile{plainFile(t, "a/b.txt")}, nil))
	})
	t.Run("oversize row is not read", func(t *testing.T) {
		m := &extChunks{}
		entry, _ := storedExternalsEntry(t, m, validExternals)
		entry.SizeBytes = MaxExternalsFileSize + 1
		require.NoError(t, basePush(t, m, []domain.TreeEntry{entry}, nil, true, []*domain.PushFile{plainFile(t, "vendor/ext/a.txt")}, nil))
		require.Zero(t, m.gets)
	})
	t.Run("oversize content", func(t *testing.T) {
		m := &extChunks{}
		big := validExternals + strings.Repeat("# padding line for the externals file size cap\n", MaxExternalsFileSize/40)
		entry, expect := storedExternalsEntry(t, m, big)
		entry.SizeBytes = 1
		require.NoError(t, basePush(t, m, []domain.TreeEntry{entry}, expect, true, []*domain.PushFile{plainFile(t, "vendor/ext/a.txt")}, nil))
	})
}

func TestPushExternals_ReadErrors(t *testing.T) {
	t.Run("no content reader", func(t *testing.T) {
		m := &extChunks{}
		err := firstPush(t, nil, false, []*domain.PushFile{m.encodedFile(t, externals.FileName, validExternals)})
		requireInternalServerError(t, err)
	})
	t.Run("chunk read fails", func(t *testing.T) {
		m := &extChunks{}
		f := m.encodedFile(t, externals.FileName, validExternals)
		m.getErr = errors.New("store down")
		require.ErrorContains(t, firstPush(t, m, false, []*domain.PushFile{f}), "store down")
	})
	t.Run("chunk list read fails", func(t *testing.T) {
		m := &extChunks{}
		entry, _ := storedExternalsEntry(t, m, validExternals)
		err := basePush(t, m, []domain.TreeEntry{entry}, func(repo *MockbranchRepository) {
			repo.EXPECT().ListChunksByFiles(gomock.Any(), []int64{77}).Return(nil, domain.NewErrorDatabase("boom"))
		}, false, []*domain.PushFile{plainFile(t, "a.txt")}, nil)
		require.ErrorContains(t, err, "database error")
	})
	t.Run("bad zstd", func(t *testing.T) {
		m := &extChunks{data: map[domain.Hash][]byte{{9}: []byte("not zstd")}}
		f := &domain.PushFile{Path: externals.FileName, Mode: 0o644, SizeBytes: 8, Encoding: chunker.EncodingZstd,
			FileHash: treehash.FileHash([]domain.Hash{{9}}), ChunkHashes: []domain.Hash{{9}}}
		require.ErrorContains(t, firstPush(t, m, false, []*domain.PushFile{f}), "decode zstd")
	})
	t.Run("multi-chunk read prefetches", func(t *testing.T) {
		m := &extChunks{data: map[domain.Hash][]byte{{1}: []byte("a ../x "), {2}: []byte("commit=4fz1k9q2ab\n")}}
		c := chunkExternalsContent{chunks: m}
		data, err := c.read(context.Background(), chunker.EncodingRaw, []domain.Hash{{1}, {2}})
		require.NoError(t, err)
		require.Equal(t, "a ../x commit=4fz1k9q2ab\n", string(data))
		require.Equal(t, 1, m.prefetch)
		m.prefetchE = errors.New("prefetch failed")
		_, err = c.read(context.Background(), chunker.EncodingRaw, []domain.Hash{{1}, {2}})
		require.ErrorContains(t, err, "prefetch failed")
	})
}

func TestExternalsBoundary_LimitsTheMessage(t *testing.T) {
	var files []*domain.PushFile
	for i := 0; i < externalsBoundaryLimit+3; i++ {
		files = append(files, &domain.PushFile{Path: "ext/" + string(rune('a'+i))})
	}
	err := externalsBoundary([]string{"ext"}, files)
	require400(t, err, "(+3 more)")
	require.NoError(t, externalsBoundary(nil, files))
}

func TestDiffExternals(t *testing.T) {
	before, err := externals.Parse([]byte(strings.Join([]string{
		"same  ../same  commit=4fz1k9q2ab",
		"bump  ../bump  commit=4fz1k9q2ab",
		"gone  ../gone  tag=v1",
		"moved  ../old  branch=main float",
		"plain  ../plain",
	}, "\n")))
	require.NoError(t, err)
	after, err := externals.Parse([]byte(strings.Join([]string{
		"same  ../same  commit=4fz1k9q2ab optional",
		"bump  ../bump  commit=9kk20xq1zz",
		"moved  ../new  branch=main float",
		"plain  ../plain",
		"added  ../added  tag=v2",
	}, "\n")))
	require.NoError(t, err)
	require.Equal(t, []ExternalChange{
		{Path: "added", URL: "../added", New: "tag=v2"},
		{Path: "bump", URL: "../bump", Old: "4fz1k9q2ab", New: "9kk20xq1zz"},
		{Path: "gone", URL: "../gone", Old: "tag=v1"},
		{Path: "moved", URL: "../new", Old: "branch=main", New: "branch=main"},
	}, diffExternals(before, after))
	require.Equal(t, []ExternalChange{{Path: "plain", URL: "../plain", Old: "head"}}, diffExternals(mustParse(t, "plain ../plain"), nil))
	require.Nil(t, diffExternals(nil, nil))
}

func mustParse(t *testing.T, s string) *externals.File {
	t.Helper()
	f, err := externals.Parse([]byte(s))
	require.NoError(t, err)
	return f
}

func TestExternalsChanges(t *testing.T) {
	m := &extChunks{}
	entry, _ := storedExternalsEntry(t, m, "a ../a commit=4fz1k9q2ab\n")
	ctrl := gomock.NewController(t)
	repo := NewMockbranchRepository(ctrl)
	repo.EXPECT().ListChunksByFiles(gomock.Any(), []int64{77}).DoAndReturn(func(context.Context, []int64) (map[int64][]domain.Chunk, error) {
		f := m.encodedFile(t, externals.FileName, "a ../a commit=4fz1k9q2ab\n")
		return map[int64][]domain.Chunk{77: {{Hash: f.ChunkHashes[0]}}}, nil
	}).Times(2)
	content := chunkExternalsContent{chunks: m, branchRepo: repo}
	ctx := context.Background()

	require.Nil(t, externalsChanges(ctx, externalsRoot{base: &entry}, nil, content), "untouched file: nothing, no read")
	row := PushFileRow{Name: externals.FileName}
	got := externalsChanges(ctx, externalsRoot{base: &entry, pushed: &row}, mustParse(t, "a ../a commit=9kk20xq1zz\n"), content)
	require.Equal(t, []ExternalChange{{Path: "a", URL: "../a", Old: "4fz1k9q2ab", New: "9kk20xq1zz"}}, got)
	got = externalsChanges(ctx, externalsRoot{base: &entry, removed: true}, nil, content)
	require.Equal(t, []ExternalChange{{Path: "a", URL: "../a", Old: "4fz1k9q2ab"}}, got)
	require.Equal(t, []ExternalChange{{Path: "b", URL: "../b", New: "head"}},
		externalsChanges(ctx, externalsRoot{pushed: &row}, mustParse(t, "b ../b"), content), "new file: everything added")

	// A base file that cannot be read counts as empty.
	failing := NewMockbranchRepository(ctrl)
	failing.EXPECT().ListChunksByFiles(gomock.Any(), gomock.Any()).Return(nil, errors.New("boom"))
	got = externalsChanges(ctx, externalsRoot{base: &entry, pushed: &row}, mustParse(t, "b ../b"), chunkExternalsContent{chunks: m, branchRepo: failing})
	require.Equal(t, []ExternalChange{{Path: "b", URL: "../b", New: "head"}}, got)
}

func TestPushExternals_WebhookCarriesTheChange(t *testing.T) {
	uc, perm, repo, pushRepo, ctx := newPushFixture(t)
	m := &extChunks{}
	uc.WithContentReader(m)
	hooks := NewMockhookPushGate(gomock.NewController(t))
	uc.WithHooks(hooks)
	perm.EXPECT().HasProjectAccess(gomock.Any(), snow.ID(1), domain.PermissionWrite).Return(true)
	repo.EXPECT().GetBranchByName(gomock.Any(), snow.ID(1), "main").Return(&domain.Branch{ID: 5, ProjectID: 1, Name: "main"}, nil)
	pushRepo.EXPECT().ApplyPush(gomock.Any(), gomock.Any()).Return(nil)
	var got PushEvent
	hooks.EXPECT().EmitPush(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, ev PushEvent) error {
		got = ev
		return nil
	})
	_, err := uc.Push(ctx, snow.ID(1), "main", "", "msg", []*domain.PushFile{m.encodedFile(t, externals.FileName, validExternals)}, nil, "", "")
	require.NoError(t, err)
	require.Equal(t, []ExternalChange{
		{Path: "art", URL: "../art", New: "tag=v1"},
		{Path: "vendor/ext", URL: "/acme/engine", New: "4fz1k9q2ab"},
	}, got.Externals)

	change := newPushChange(got.withBranch())
	require.Len(t, change.ExternalsChanged, 2)
	require.Equal(t, "vendor/ext", change.ExternalsChanged[1].Path)
	require.Equal(t, "", change.ExternalsChanged[1].Old)
}

// withBranch fills what newPushChange reads besides the externals.
func (e PushEvent) withBranch() PushEvent {
	if e.Branch == nil {
		e.Branch = &domain.Branch{ID: 5, Name: "main"}
	}
	return e
}

func TestMergeExternalsError(t *testing.T) {
	err := mergeExternalsError(domain.NewErrorUser(`path "a/b" is inside external "a" declared in .nipaexternals`), "commit 0123456789")
	require.True(t, domain.IsErrorConflict(err))
	require.Contains(t, err.Error(), `commit 0123456789: cannot merge: path "a/b" is inside external "a"`)
	require.Contains(t, mergeExternalsError(domain.NewErrorUser("x"), "").Error(), "cannot merge: x;")
	internal := domain.NewErrorInternalServer("boom")
	require.Equal(t, error(internal), mergeExternalsError(internal, ""))
}
