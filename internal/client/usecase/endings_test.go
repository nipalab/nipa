package usecase

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/chunker"
	"github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/diff"
	serverDomain "github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/merge"
)

type endingProgress struct {
	stubProgress
	reports []EndingReport
}

func (p *endingProgress) LineEndings(report EndingReport) {
	p.reports = append(p.reports, report)
}

// endingFiles is a checkout with a file of every line ending style, and
// changeEndings gives each a change that does or does not call for a warning.
var endingFiles = map[string]string{
	"lf.txt":        "a\nb\n",
	"lf-edited.txt": "a\nb\n",
	"crlf.txt":      "a\r\nb\r\n",
	"to-mixed.txt":  "a\nb\n",
	"mixed.txt":     "a\r\nb\n",
	"unmixed.txt":   "a\r\nb\n",
	"one-line.txt":  "a",
	"was.bin":       "\x00a\nb\n",
	"touched.txt":   "a\r\nb\n",
}

func changeEndings(t *testing.T, fx *smallRepo) {
	t.Helper()
	fx.write(t, "lf.txt", "a\r\nb\r\n")
	fx.write(t, "lf-edited.txt", "a\nB\n")
	fx.write(t, "crlf.txt", "a\nb\nc\n")
	fx.write(t, "to-mixed.txt", "a\r\nb\n")
	fx.write(t, "mixed.txt", "A\r\nb\n")
	fx.write(t, "unmixed.txt", "a\r\nb\r\n")
	fx.write(t, "one-line.txt", "a\r\nb\r\n")
	fx.write(t, "was.bin", "a\r\nb\r\n")
	fx.write(t, "touched.txt", "a\r\nb\n")
	fx.write(t, "new/crlf.txt", "a\r\nb\r\n")
	fx.write(t, "new/mixed.txt", "a\r\nb\n")
	fx.write(t, "new/data.bin", "\x00a\r\nb\n")
	fx.write(t, "new/empty.txt", "")
}

var wantEndings = EndingReport{
	Mixed:  EndingFiles{Count: 2, Examples: []string{"new/mixed.txt", "to-mixed.txt"}},
	ToCRLF: EndingFiles{Count: 1, Examples: []string{"lf.txt"}},
	ToLF:   EndingFiles{Count: 1, Examples: []string{"crlf.txt"}},
}

func addEndings(t *testing.T, fx *smallRepo, targets ...string) EndingReport {
	t.Helper()
	wc, err := NewWorkingCopy(fx.lr, fx.root)
	require.NoError(t, err)
	rep, err := wc.AddWithReport(context.Background(), targets, AddOptions{NoProvenance: true, CheckEndings: true})
	require.NoError(t, err)
	return rep.Endings
}

func pushEndings(t *testing.T, fx *smallRepo, targets ...string) []EndingReport {
	t.Helper()
	wc, err := NewWorkingCopy(fx.lr, fx.root)
	require.NoError(t, err)
	rep, err := wc.AddWithReport(context.Background(), targets, AddOptions{NoProvenance: true})
	require.NoError(t, err)
	require.True(t, rep.Endings.Empty(), "add only looks when asked to")
	prog := &endingProgress{}
	require.NoError(t, newTestPush(t, fx.lr, &scalePushClient{lr: fx.lr}).Run(context.Background(), fx.root, "msg", prog))
	return prog.reports
}

func TestAdd_ReportsLineEndings(t *testing.T) {
	fx := newSmallRepo(t, endingFiles)
	changeEndings(t, fx)
	got := addEndings(t, fx, ".")
	// Changed files come before new ones.
	require.Equal(t, []string{"to-mixed.txt", "new/mixed.txt"}, got.Mixed.Examples)
	got.Mixed.Examples = wantEndings.Mixed.Examples
	require.Equal(t, wantEndings, got)
}

func TestPush_ReportsLineEndings(t *testing.T) {
	fx := newSmallRepo(t, endingFiles)
	changeEndings(t, fx)
	require.Equal(t, []EndingReport{wantEndings}, pushEndings(t, fx, "."))

	fx.write(t, "lf-edited.txt", "a\nlonger\n")
	require.Empty(t, pushEndings(t, fx, "."), "nothing to report means no call")
}

func TestAdd_DeletedFileHasNoEndings(t *testing.T) {
	fx := newSmallRepo(t, endingFiles)
	fx.remove(t, "lf.txt")
	require.True(t, addEndings(t, fx, "lf.txt").Empty())
}

func TestEndings_BaseNotCachedGivesNoWarning(t *testing.T) {
	fx := newSmallRepo(t, map[string]string{"lf.txt": "a\nb\n", "to-mixed.txt": "a\nb\n"})
	require.NoError(t, os.RemoveAll(filepath.Join(fx.root, ".nipa", "objects")))
	fx.write(t, "lf.txt", "a\r\nb\r\n")
	fx.write(t, "to-mixed.txt", "a\r\nb\n")
	fx.write(t, "new.txt", "a\r\nb\n")
	want := EndingReport{Mixed: EndingFiles{Count: 1, Examples: []string{"new.txt"}}}
	require.Equal(t, want, addEndings(t, fx, "."))
	require.Equal(t, []EndingReport{want}, pushEndings(t, fx, "."))
}

func TestEndings_ManyFilesAreAggregated(t *testing.T) {
	files := map[string]string{}
	for i := range 40 {
		files[fmt.Sprintf("f%02d.txt", i)] = fmt.Sprintf("%d\nb\n", i)
	}
	fx := newSmallRepo(t, files)
	for p, content := range files {
		fx.write(t, p, strings.ReplaceAll(content, "\n", "\r\n"))
	}
	want := EndingReport{ToCRLF: EndingFiles{Count: 40, Examples: []string{"f00.txt", "f01.txt", "f02.txt"}}}
	require.Equal(t, want, addEndings(t, fx, "."))
	require.Equal(t, []EndingReport{want}, pushEndings(t, fx, "."))
}

func TestAdd_LineEndingBudget(t *testing.T) {
	oldFiles, oldBytes := maxAddEndingFiles, maxAddEndingBytes
	t.Cleanup(func() { maxAddEndingFiles, maxAddEndingBytes = oldFiles, oldBytes })

	fx := newSmallRepo(t, map[string]string{"z.txt": "a\nb\n"})
	fx.write(t, "a.txt", "a\r\nb\n")
	fx.write(t, "b.txt", "a\r\nb\n")
	fx.write(t, "z.txt", "a\r\nb\r\n")

	maxAddEndingFiles = 2
	got := addEndings(t, fx, ".")
	require.Equal(t, []string{"z.txt"}, got.ToCRLF.Examples, "changed files are checked first")
	require.Equal(t, []string{"a.txt"}, got.Mixed.Examples)

	maxAddEndingFiles, maxAddEndingBytes = 10, 6
	got = addEndings(t, fx, ".")
	require.Equal(t, 1, got.ToCRLF.Count)
	require.Zero(t, got.Mixed.Count, "a file above the remaining bytes is left to push")
}

func TestCheckEndings_StopsWhenCancelled(t *testing.T) {
	fx := newSmallRepo(t, endingFiles)
	changeEndings(t, fx)
	wc, err := NewWorkingCopy(fx.lr, fx.root)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	require.True(t, wc.checkEndings(ctx, nil, []string{"new/mixed.txt"}, nil).Empty())
	require.True(t, wc.checkEndings(context.Background(), nil, []string{"missing.txt", "new"}, nil).Empty())
}

// A push that reads by the whole-file fallback of a large text sees the
// content twice and still reports it once, correctly.
func TestScanPushFile_LargeTextEndings(t *testing.T) {
	// The first pass of the chunker ends right after a "\r", the first byte
	// of the second is a "\n".
	line := strings.Repeat("x", 62) + "\r\n"
	content := "\n" + strings.Repeat("y", chunker.TextSingleBlobRawMax-1) + "\r" + line
	root := t.TempDir()
	writeRepoFile(t, root, "big.txt", "\n"+strings.Repeat("y\n", chunker.TextSingleBlobRawMax/2))
	writeRepoFile(t, root, "mixed.txt", content)
	for p, want := range map[string]diff.EndingStyle{"big.txt": diff.EndingsLF, "mixed.txt": diff.EndingsMixed} {
		info, err := os.Stat(filepath.Join(root, p))
		require.NoError(t, err)
		sf := stagedFile{path: p, root: root, info: statOf(info), cfg: chunker.DefaultConfig}
		plain, none, err := scanPushFile(sf, newPlanCollector(), false)
		require.NoError(t, err)
		require.Equal(t, diff.EndingsNone, none)
		watched, style, err := scanPushFile(sf, newPlanCollector(), true)
		require.NoError(t, err)
		require.Equal(t, want, style, p)
		require.Equal(t, plain, watched, "watching the endings changes nothing that is pushed")
	}
}

type mapChunks map[serverDomain.Hash]string

func (m mapChunks) OpenChunk(hash serverDomain.Hash) (io.ReadCloser, error) {
	data, ok := m[hash]
	if !ok {
		return nil, errors.New("chunk not found in cache")
	}
	return io.NopCloser(strings.NewReader(data)), nil
}

func TestCachedEndings(t *testing.T) {
	h := func(b byte) serverDomain.Hash { return serverDomain.Hash{b} }
	raw := domain.SnapshotFile{Encoding: chunker.EncodingRaw, Chunks: []serverDomain.Hash{h(1), h(2)}}

	style, ok := cachedEndings(raw, diff.EndingsLF, mapChunks{h(1): "a\r", h(2): "\nb"})
	require.True(t, ok)
	require.Equal(t, diff.EndingsCRLF, style, "an ending cut by a chunk boundary")

	style, ok = cachedEndings(raw, diff.EndingsLF, mapChunks{h(1): "a\n"})
	require.True(t, ok, "the second chunk is not needed")
	require.Equal(t, diff.EndingsLF, style)

	_, ok = cachedEndings(raw, diff.EndingsCRLF, mapChunks{h(1): "a\n"})
	require.False(t, ok)

	zstd := domain.SnapshotFile{Encoding: chunker.EncodingZstd, Chunks: []serverDomain.Hash{h(1)}}
	_, ok = cachedEndings(zstd, diff.EndingsCRLF, mapChunks{h(1): "not zstd"})
	require.False(t, ok)

	_, ok = cachedEndings(raw, diff.EndingsCRLF, nil)
	require.False(t, ok)
}

func TestFileEndings_Unreadable(t *testing.T) {
	style, read := fileEndings(filepath.Join(t.TempDir(), "missing"))
	require.Equal(t, diff.EndingsNone, style)
	require.Zero(t, read)
}

func TestMerge_Run_FlippedEndingsMergeCleanly(t *testing.T) {
	client, local, _ := setupThreeWaySeed(t, "a\nb\nc\n", "a\r\nb\r\nc\r\n", "a\nX\nc\n")
	merged := "a\r\nX\r\nc\r\n"
	mergedHash, _ := cacheContent(t, local, client, merged)
	client.pushResult = &serverDomain.PushResult{CommitHash: mergedHash, TreeHash: mergedHash}
	root := t.TempDir()

	outcome, err := newTestMerge(t, client, local, nil).Run(context.Background(), root, "feature", MergeOptions{})
	require.NoError(t, err)
	require.Empty(t, outcome.Conflicts)
	data, err := os.ReadFile(filepath.Join(root, "a.txt"))
	require.NoError(t, err)
	require.Equal(t, merged, string(data))
}

func addAddFile(t *testing.T, local *stubLocalRepo, p, content string) merge.File {
	t.Helper()
	f, err := storeMergedFile(local, p, []byte(content), 2, false)
	require.NoError(t, err)
	return f
}

func TestApplyThreeWay_AddAddWithOtherEndings(t *testing.T) {
	local := &stubLocalRepo{}
	ours := map[string]merge.File{
		"same.txt":  addAddFile(t, local, "same.txt", "a\r\nb\r\n"),
		"other.txt": addAddFile(t, local, "other.txt", "a\nb\n"),
	}
	theirs := map[string]merge.File{
		"same.txt":  addAddFile(t, local, "same.txt", "a\nb\n"),
		"other.txt": addAddFile(t, local, "other.txt", "a\r\nB\r\n"),
	}
	for _, write := range []bool{false, true} {
		root := t.TempDir()
		res := merge.ThreeWay(nil, ours, theirs)
		require.Len(t, res.Conflicts, 2)
		out, err := applyThreeWay(context.Background(), noDownload{}, local, root, ours, nil, res, domain.ChunkScope{}, write)
		require.NoError(t, err)
		require.Equal(t, []string{"other.txt"}, out.Conflicted)
		require.Equal(t, ours["same.txt"], out.Files["same.txt"], "ours wins")
		require.Empty(t, out.Staged)
	}
}

func TestSettleAddAdds_OtherEndingsErrors(t *testing.T) {
	seed := &stubLocalRepo{}
	ours := addAddFile(t, seed, "a.txt", "a\r\nb\r\n")
	theirs := addAddFile(t, seed, "a.txt", "a\nb\n")
	settle := func(local *stubLocalRepo) error {
		res := merge.ThreeWay(nil, map[string]merge.File{"a.txt": ours}, map[string]merge.File{"a.txt": theirs})
		return settleAddAdds(context.Background(), noDownload{}, local, res, domain.ChunkScope{})
	}
	boom := errors.New("boom")
	require.ErrorIs(t, settle(&stubLocalRepo{missingChunksErr: boom}), boom)
	require.ErrorContains(t, settle(&stubLocalRepo{missingChunks: theirs.ChunkHashes}), "not cached locally")
	require.Error(t, settle(&stubLocalRepo{}), "ours cannot be read")
	onlyOurs := &stubLocalRepo{storedChunks: map[serverDomain.Hash][]byte{ours.ChunkHashes[0]: seed.storedChunks[ours.ChunkHashes[0]]}}
	require.Error(t, settle(onlyOurs), "theirs cannot be read")
	require.NoError(t, settle(seed))
}
