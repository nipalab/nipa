package daemon

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/nipalab/nipa/internal/client/grpc/daemonpb"
	"github.com/nipalab/nipa/internal/client/usecase"
	"github.com/nipalab/nipa/internal/diff"
	"github.com/nipalab/nipa/internal/preview"
)

// pairRunnerServer serves thumbFiles through a SerialDiff-wrapped runner.
func pairRunnerServer(t *testing.T, files map[string]thumbFile) (*Server, string, *thumbRunner) {
	t.Helper()
	runner := &thumbRunner{files: map[string]*thumbFile{}}
	for name, f := range files {
		runner.set(name, f)
	}
	srv, root := thumbServer(t, SerialDiff(runner))
	return srv, root, runner
}

// countImageDecodes wraps the full-image decoder and counts calls per
// "path@level/face".
func countImageDecodes(t *testing.T) func(key string) int {
	t.Helper()
	var mu sync.Mutex
	counts := map[string]int{}
	stubDecoders(t, func(path string, data []byte, sel preview.Select) (*preview.Image, error) {
		mu.Lock()
		counts[fmt.Sprintf("%s@%d/%d", path, sel.Level, sel.Face)]++
		mu.Unlock()
		return preview.DecodeImageAt(path, data, sel)
	}, nil)
	return func(key string) int {
		mu.Lock()
		defer mu.Unlock()
		if key == "" {
			n := 0
			for _, c := range counts {
				n += c
			}
			return n
		}
		return counts[key]
	}
}

func runPreview(t *testing.T, srv *Server, req *daemonpb.PreviewRequest) []*daemonpb.PreviewEvent {
	t.Helper()
	stream := previewStream()
	require.NoError(t, srv.Preview(req, stream))
	return stream.all()
}

func pngPair(t *testing.T) (oldData, newData []byte) {
	t.Helper()
	oldImg := solidImage(300, 200, color.NRGBA{R: 10, A: 255})
	newImg := solidImage(300, 200, color.NRGBA{R: 10, A: 255})
	for x := 20; x < 40; x++ {
		newImg.SetNRGBA(x, 50, color.NRGBA{R: 10 + byte(x), A: 255})
	}
	return pngBytes(t, oldImg), pngBytes(t, newImg)
}

func storedPair(t *testing.T, ext string, oldData, newData []byte) map[string]thumbFile {
	t.Helper()
	return map[string]thumbFile{
		"old" + ext: {stat: storedStat("old"+ext, int64(len(oldData)), 1), data: oldData},
		"new" + ext: {stat: storedStat("new"+ext, int64(len(newData)), 2), data: newData},
	}
}

func pairReq(root, ext string, maxSize, threshold, level, face int32) *daemonpb.PreviewRequest {
	return &daemonpb.PreviewRequest{
		Root:    root,
		Old:     &daemonpb.BlobRef{Source: string(usecase.BlobSnapshot), Path: "old" + ext},
		New:     &daemonpb.BlobRef{Source: string(usecase.BlobSnapshot), Path: "new" + ext},
		MaxSize: maxSize, Threshold: threshold, Level: level, Face: face,
	}
}

// sequentialEvents is what the sequential Preview sent before decodes ran in
// parallel: old side, new side, then the diff.
func sequentialEvents(t *testing.T, files map[string]thumbFile, ext string, maxSize int, threshold uint8, sel preview.Select) []*daemonpb.PreviewEvent {
	t.Helper()
	if maxSize == 0 {
		maxSize = defaultPreviewSize
	}
	stream := previewStream()
	var imgs []*preview.Image
	for _, side := range []string{previewSideOld, previewSideNew} {
		f := files[side+ext]
		img, err := preview.DecodeImageAt(side+ext, f.data, sel)
		require.NoError(t, err)
		r, err := renderPreviewSide(decodedSide{side: side, entry: f.stat.Entry, image: img}, maxSize)
		require.NoError(t, err)
		require.NoError(t, sendRenderedSide(stream, side, r))
		imgs = append(imgs, img)
	}
	d := preview.CompareImages(imgs[0], imgs[1], threshold)
	require.NoError(t, stream.Send(&daemonpb.PreviewEvent{Event: &daemonpb.PreviewEvent_Diff{Diff: imageDiffToPB(d)}}))
	return stream.all()
}

func requireSameEvents(t *testing.T, want, got []*daemonpb.PreviewEvent) {
	t.Helper()
	require.Len(t, got, len(want))
	for i := range want {
		require.True(t, proto.Equal(want[i], got[i]), "event %d: want %v, got %v", i, want[i], got[i])
	}
}

func TestServer_PreviewPairMatchesSequentialOrder(t *testing.T) {
	oldData, newData := pngPair(t)
	files := storedPair(t, ".png", oldData, newData)
	srv, root, runner := pairRunnerServer(t, files)
	decodes := countImageDecodes(t)

	want := sequentialEvents(t, files, ".png", 100, 3, preview.Select{})
	requireSameEvents(t, want, runPreview(t, srv, pairReq(root, ".png", 100, 3, 0, 0)))
	require.Equal(t, 2, decodes(""))

	// A repeat is answered from the cache, byte for byte the same.
	requireSameEvents(t, want, runPreview(t, srv, pairReq(root, ".png", 100, 3, 0, 0)))
	require.Equal(t, 2, decodes(""), "no decode on a repeat")
	require.EqualValues(t, 2, runner.reads.Load(), "no read on a repeat")

	// A threshold change only re-evaluates the cached compare summary.
	want = sequentialEvents(t, files, ".png", 100, 30, preview.Select{})
	requireSameEvents(t, want, runPreview(t, srv, pairReq(root, ".png", 100, 30, 0, 0)))
	require.Equal(t, 2, decodes(""))

	// Another max size renders again (and so decodes), compare stays cached.
	want = sequentialEvents(t, files, ".png", 50, 30, preview.Select{})
	requireSameEvents(t, want, runPreview(t, srv, pairReq(root, ".png", 50, 30, 0, 0)))
	require.Equal(t, 4, decodes(""))
}

func TestServer_PreviewSingleSideFullSizeCached(t *testing.T) {
	oldData, _ := pngPair(t)
	srv, root, runner := pairRunnerServer(t, storedPair(t, ".png", oldData, oldData))
	decodes := countImageDecodes(t)
	req := &daemonpb.PreviewRequest{Root: root, New: &daemonpb.BlobRef{Source: "snapshot", Path: "new.png"}}
	first := runPreview(t, srv, req)
	requireSameEvents(t, first, runPreview(t, srv, req))
	require.Equal(t, 1, decodes(""))
	require.EqualValues(t, 1, runner.reads.Load())
}

// dds_cube.dds is an RGBA8 cube map with two mip levels.
func TestServer_PreviewTextureLevelSwitchReusesBytes(t *testing.T) {
	cube := fixtureBytes(t, "dds_cube.dds")
	cube2 := append([]byte(nil), cube...)
	cube2[len(cube2)-1] ^= 0x7f // change one pixel of the last surface
	files := storedPair(t, ".dds", cube, cube2)
	srv, root, runner := pairRunnerServer(t, files)
	decodes := countImageDecodes(t)

	requireSameEvents(t, sequentialEvents(t, files, ".dds", 0, 0, preview.Select{}), runPreview(t, srv, pairReq(root, ".dds", 0, 0, 0, 0)))
	require.EqualValues(t, 2, runner.reads.Load())

	// Another level and face: both sides decode that surface again, from the
	// cached texture bytes, without reading.
	sel := preview.Select{Level: 1, Face: 5}
	requireSameEvents(t, sequentialEvents(t, files, ".dds", 0, 0, sel), runPreview(t, srv, pairReq(root, ".dds", 0, 0, 1, 5)))
	require.EqualValues(t, 2, runner.reads.Load(), "texture bytes come from the cache")
	require.Equal(t, 1, decodes("old.dds@1/5"))
	require.Equal(t, 1, decodes("new.dds@1/5"))

	// Back to the first surface: nothing decodes.
	runPreview(t, srv, pairReq(root, ".dds", 0, 0, 0, 0))
	require.Equal(t, 4, decodes(""))
	require.EqualValues(t, 2, runner.reads.Load())
}

func TestServer_PreviewSingleSurfaceLevelChangeRereads(t *testing.T) {
	oldData, newData := pngPair(t)
	srv, root, runner := pairRunnerServer(t, storedPair(t, ".png", oldData, newData))
	countImageDecodes(t)
	runPreview(t, srv, pairReq(root, ".png", 0, 0, 0, 0))
	runPreview(t, srv, pairReq(root, ".png", 0, 0, 1, 0))
	require.EqualValues(t, 4, runner.reads.Load(), "a PNG's bytes are not kept")
}

func TestServer_PreviewWorkingFileChangeMisses(t *testing.T) {
	oldData, newData := pngPair(t)
	files := map[string]thumbFile{
		"old.png": {stat: storedStat("old.png", int64(len(oldData)), 1), data: oldData},
		"new.png": {stat: workingStat("new.png", int64(len(newData)), 100), data: newData},
	}
	srv, root, runner := pairRunnerServer(t, files)
	decodes := countImageDecodes(t)
	req := pairReq(root, ".png", 0, 0, 0, 0)
	req.New.Source = string(usecase.BlobWorking)

	runPreview(t, srv, req)
	runPreview(t, srv, req)
	require.Equal(t, 2, decodes(""))

	f := files["new.png"]
	f.stat.ModTimeNS = 200
	runner.set("new.png", f)
	runPreview(t, srv, req)
	// The pair compare and the new side miss; the old side's rendering is
	// still cached but the compare needs its pixels again.
	require.Equal(t, 4, decodes(""))
	require.Equal(t, 2, decodes("new.png@0/0"))
}

func TestServer_PreviewNotCachedWhenReadDiffers(t *testing.T) {
	oldData, newData := pngPair(t)
	t.Run("stored size mismatch", func(t *testing.T) {
		files := storedPair(t, ".png", oldData, newData)
		f := files["new.png"]
		f.readSize = f.stat.Entry.SizeBytes + 1
		files["new.png"] = f
		srv, root, _ := pairRunnerServer(t, files)
		decodes := countImageDecodes(t)
		runPreview(t, srv, pairReq(root, ".png", 0, 0, 0, 0))
		runPreview(t, srv, pairReq(root, ".png", 0, 0, 0, 0))
		// The compare needs both sides again; only the old rendering is kept.
		require.Equal(t, 2, decodes("new.png@0/0"))
		require.Equal(t, 2, decodes("old.png@0/0"))
		require.Len(t, srv.previews.items, 1)
		require.NotNil(t, srv.previews.rendered(renderKey("h|"+files["old.png"].stat.Entry.Hash.String()+"|.png|"+fmt.Sprint(len(oldData)), preview.Select{}, defaultPreviewSize)))
	})
	t.Run("working file changes during read", func(t *testing.T) {
		files := map[string]thumbFile{
			"old.png": {stat: storedStat("old.png", int64(len(oldData)), 1), data: oldData},
			"new.png": {stat: workingStat("new.png", int64(len(newData)), 100), data: newData},
		}
		srv, root, runner := pairRunnerServer(t, files)
		var mtime atomic.Int64
		mtime.Store(100)
		runner.afterRead = func(path string) {
			if path == "new.png" {
				f, _ := runner.file(path)
				f.stat.ModTimeNS = mtime.Add(1)
				runner.set(path, *f)
			}
		}
		decodes := countImageDecodes(t)
		req := pairReq(root, ".png", 0, 0, 0, 0)
		req.New.Source = string(usecase.BlobWorking)
		runPreview(t, srv, req)
		runPreview(t, srv, req)
		require.Equal(t, 2, decodes("new.png@0/0"))
		require.Equal(t, 2, decodes("old.png@0/0"), "the compare is not cached either")
		require.Len(t, srv.previews.items, 1, "only the old rendering is kept")
	})
}

func TestServer_PreviewErrorsNotCached(t *testing.T) {
	files := storedPair(t, ".png", []byte("not a png"), []byte("x"))
	srv, root, runner := pairRunnerServer(t, files)
	for range 2 {
		got := collectPreview(runPreview(t, srv, pairReq(root, ".png", 0, 0, 0, 0)))
		require.EqualValues(t, 415, got.failure.GetCode())
	}
	// The first failure may cancel the other side before its read; either
	// way the second request reads again.
	require.GreaterOrEqual(t, runner.reads.Load(), int32(2))
	require.Zero(t, srv.previews.usedBytes())
}

func TestServer_PreviewCacheDisabled(t *testing.T) {
	oldData, newData := pngPair(t)
	runner := &thumbRunner{files: map[string]*thumbFile{}}
	for name, f := range storedPair(t, ".png", oldData, newData) {
		runner.set(name, f)
	}
	srv, root := thumbServer(t, runner)
	srv.previews = newPreviewCache(-1)
	decodes := countImageDecodes(t)
	runPreview(t, srv, pairReq(root, ".png", 0, 0, 0, 0))
	runPreview(t, srv, pairReq(root, ".png", 0, 0, 0, 0))
	require.Equal(t, 4, decodes(""))
	require.Zero(t, runner.stats.Load(), "no stat without a cache")
}

// blockingDecoders makes every full-image decode announce itself and wait
// for release, so a test can see which decodes are in flight.
type blockingDecoders struct {
	started chan string
	release chan struct{}
	fail    map[string]error
	// failRelease, when non-nil, holds a failing decode (after it reported
	// started) until the test closes it.
	failRelease chan struct{}
}

func newBlockingDecoders(t *testing.T) *blockingDecoders {
	t.Helper()
	b := &blockingDecoders{started: make(chan string, 4), release: make(chan struct{}), fail: map[string]error{}}
	stubDecoders(t, func(path string, data []byte, sel preview.Select) (*preview.Image, error) {
		b.started <- path
		if err := b.fail[path]; err != nil {
			if b.failRelease != nil {
				<-b.failRelease
			}
			return nil, err
		}
		<-b.release
		return preview.DecodeImageAt(path, data, sel)
	}, nil)
	return b
}

func (b *blockingDecoders) waitStarted(t *testing.T, n int) []string {
	t.Helper()
	var got []string
	for range n {
		select {
		case p := <-b.started:
			got = append(got, p)
		case <-time.After(5 * time.Second):
			t.Fatalf("only %v started", got)
		}
	}
	return got
}

func TestServer_PreviewDecodesSidesConcurrently(t *testing.T) {
	oldData, newData := pngPair(t)
	srv, root, _ := pairRunnerServer(t, storedPair(t, ".png", oldData, newData))
	dec := newBlockingDecoders(t)

	done := make(chan []*daemonpb.PreviewEvent)
	go func() {
		stream := previewStream()
		_ = srv.Preview(pairReq(root, ".png", 0, 0, 0, 0), stream)
		done <- stream.all()
	}()
	// Both decodes are in flight before either is released.
	require.ElementsMatch(t, []string{"old.png", "new.png"}, dec.waitStarted(t, 2))
	close(dec.release)
	got := collectPreview(<-done)
	require.Nil(t, got.failure)
	require.Len(t, got.images, 2)
	require.NotNil(t, got.diff)
}

func TestServer_PreviewDecodeErrorCancelsOtherSide(t *testing.T) {
	oldData, newData := pngPair(t)
	t.Run("old fails while new is read", func(t *testing.T) {
		readStarted := make(chan struct{})
		runner := &stubDiffRunner{readBlob: func(ctx context.Context, _ string, req usecase.BlobRequest, fn func(diff.Entry, io.Reader) error) error {
			if req.Path == "new.png" {
				close(readStarted)
				<-ctx.Done() // only the failing old side can end this read
				return ctx.Err()
			}
			return fn(diff.Entry{Path: req.Path}, bytes.NewReader(oldData))
		}}
		srv, root := thumbServer(t, SerialDiff(runner))
		stubDecoders(t, func(path string, _ []byte, _ preview.Select) (*preview.Image, error) {
			<-readStarted
			return nil, fmt.Errorf("%w: test format", preview.ErrUnsupported)
		}, nil)
		got := collectPreview(runPreview(t, srv, pairReq(root, ".png", 0, 0, 0, 0)))
		require.EqualValues(t, 415, got.failure.GetCode())
		require.Equal(t, "old.png: test format not supported yet", got.failure.GetMessage())
		require.Empty(t, got.images)
	})
	t.Run("new fails while old decodes", func(t *testing.T) {
		srv, root, _ := pairRunnerServer(t, storedPair(t, ".png", oldData, newData))
		dec := newBlockingDecoders(t)
		dec.fail["new.png"] = preview.ErrTooLarge
		// Hold the failure until old.png is decoding too, so the failure
		// really lands while the old side decodes.
		dec.failRelease = make(chan struct{})
		done := make(chan []*daemonpb.PreviewEvent)
		go func() {
			stream := previewStream()
			_ = srv.Preview(pairReq(root, ".png", 0, 0, 0, 0), stream)
			done <- stream.all()
		}()
		dec.waitStarted(t, 2)
		close(dec.failRelease)
		close(dec.release)
		got := collectPreview(<-done)
		require.EqualValues(t, 415, got.failure.GetCode())
		require.Equal(t, "new.png is too large to preview", got.failure.GetMessage())
		require.Empty(t, got.images)
	})
}

func TestServer_PreviewCancelledMidDecodeSendsNothing(t *testing.T) {
	oldData, newData := pngPair(t)
	srv, root, _ := pairRunnerServer(t, storedPair(t, ".png", oldData, newData))
	dec := newBlockingDecoders(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stream := &eventStream[daemonpb.PreviewEvent]{ctx: ctx}
	errc := make(chan error)
	go func() { errc <- srv.Preview(pairReq(root, ".png", 0, 0, 0, 0), stream) }()
	dec.waitStarted(t, 2)
	cancel()
	close(dec.release)
	require.ErrorIs(t, <-errc, context.Canceled)
	require.Empty(t, stream.all())
}

func TestServer_PreviewRenderErrorIsRPCError(t *testing.T) {
	oldData, newData := pngPair(t)
	srv, root, _ := pairRunnerServer(t, storedPair(t, ".png", oldData, newData))
	stubDecoders(t, func(string, []byte, preview.Select) (*preview.Image, error) {
		return &preview.Image{Pixels: image.NewNRGBA(image.Rect(0, 0, 0, 0))}, nil
	}, nil)
	stream := previewStream()
	require.Error(t, srv.Preview(pairReq(root, ".png", 0, 0, 0, 0), stream))
	require.Empty(t, stream.all())
}

func TestServer_PreviewConcurrentIdenticalRequestsShareDecode(t *testing.T) {
	oldData, newData := pngPair(t)
	srv, root, _ := pairRunnerServer(t, storedPair(t, ".png", oldData, newData))
	decodes := countImageDecodes(t)
	var wg sync.WaitGroup
	results := make([][]*daemonpb.PreviewEvent, 4)
	errs := make([]error, len(results))
	for i := range results {
		wg.Add(1)
		go func() {
			defer wg.Done()
			stream := previewStream()
			errs[i] = srv.Preview(pairReq(root, ".png", 0, 0, 0, 0), stream)
			results[i] = stream.all()
		}()
	}
	wg.Wait()
	for _, err := range errs {
		require.NoError(t, err)
	}
	for _, r := range results[1:] {
		requireSameEvents(t, results[0], r)
	}
	require.LessOrEqual(t, decodes(""), 8)
	// Once settled every request is a hit.
	before := decodes("")
	runPreview(t, srv, pairReq(root, ".png", 0, 0, 0, 0))
	require.Equal(t, before, decodes(""))
}

// A follower whose shared decode was cancelled by its leader decodes again.
func TestServer_PreviewSharedDecodeLeaderCancelled(t *testing.T) {
	oldData, _ := pngPair(t)
	var reads atomic.Int32
	runner := &thumbRunner{files: map[string]*thumbFile{}}
	runner.set("new.png", thumbFile{stat: storedStat("new.png", int64(len(oldData)), 2), data: oldData})
	gate := &gatedRunner{thumbRunner: runner, reads: &reads, blocked: make(chan struct{})}
	srv, root := thumbServer(t, gate)
	req := &daemonpb.PreviewRequest{Root: root, New: &daemonpb.BlobRef{Source: "snapshot", Path: "new.png"}}

	leaderCtx, cancelLeader := context.WithCancel(context.Background())
	leaderErr := make(chan error)
	go func() { leaderErr <- srv.Preview(req, &eventStream[daemonpb.PreviewEvent]{ctx: leaderCtx}) }()
	<-gate.blocked // the leader is inside its read

	followerDone := make(chan []*daemonpb.PreviewEvent)
	go func() {
		stream := previewStream()
		_ = srv.Preview(req, stream)
		followerDone <- stream.all()
	}()
	require.Eventually(t, func() bool { return runner.stats.Load() >= 2 }, 5*time.Second, time.Millisecond)
	time.Sleep(50 * time.Millisecond) // let the follower join the shared decode
	cancelLeader()
	require.ErrorIs(t, <-leaderErr, context.Canceled)
	got := collectPreview(<-followerDone)
	require.Nil(t, got.failure)
	require.NotEmpty(t, got.pngs["new"])
}

// gatedRunner blocks the first read until its context ends.
type gatedRunner struct {
	*thumbRunner
	reads   *atomic.Int32
	blocked chan struct{}
	once    sync.Once
}

func (g *gatedRunner) ReadBlob(ctx context.Context, root string, req usecase.BlobRequest, fn func(diff.Entry, io.Reader) error) error {
	if g.reads.Add(1) == 1 {
		g.once.Do(func() { close(g.blocked) })
		<-ctx.Done()
		return ctx.Err()
	}
	return g.thumbRunner.ReadBlob(ctx, root, req, fn)
}

func TestPreviewCacheLRUByBytes(t *testing.T) {
	c := newPreviewCache(100)
	c.put("a", 1, 40)
	c.put("b", 2, 40)
	_, ok := c.get("a") // a is now the most recent
	require.True(t, ok)
	c.put("c", 3, 40) // evicts b, the least recently used
	_, ok = c.get("b")
	require.False(t, ok)
	for _, k := range []string{"a", "c"} {
		_, ok = c.get(k)
		require.True(t, ok, k)
	}
	require.EqualValues(t, 80, c.usedBytes())

	c.put("a", 9, 10) // replacing re-accounts the size
	v, _ := c.get("a")
	require.Equal(t, 9, v)
	require.EqualValues(t, 50, c.usedBytes())

	c.put("huge", 4, 51) // above half the budget: not stored
	_, ok = c.get("huge")
	require.False(t, ok)
	require.EqualValues(t, 50, c.usedBytes())

	require.Nil(t, newPreviewCache(-1))
	require.EqualValues(t, defaultPreviewCacheBytes, newPreviewCache(0).maxBytes)
}

func TestPreviewCacheTypedEntries(t *testing.T) {
	c := newPreviewCache(1 << 20)
	require.Nil(t, c.rendered("r"))
	require.Nil(t, c.summary("s"))
	_, ok := c.raw("b")
	require.False(t, ok)

	r := renderedSide{info: &daemonpb.ImagePreview{Width: 3}, png: []byte("png")}
	c.putRendered("r", r)
	require.Equal(t, r.png, c.rendered("r").png)
	img := &preview.Image{Pixels: solidImage(2, 2, color.NRGBA{A: 255})}
	s := preview.SummarizeDiff(img, img)
	c.putSummary("s", s)
	require.Same(t, s, c.summary("s"))
	c.putRaw("b", rawSide{data: []byte("dds")})
	raw, ok := c.raw("b")
	require.True(t, ok)
	require.Equal(t, []byte("dds"), raw.data)
}

func TestPreviewCacheKeys(t *testing.T) {
	sel := preview.Select{Level: 2, Face: 3}
	require.Equal(t, "r|h|x|2|3|128", renderKey("h|x", sel, 128))
	require.Equal(t, "b|h|x", rawKey("h|x"))
	require.Equal(t, "i|h|x|2|3", imageFlightKey("h|x", sel))
	require.NotEqual(t, compareKey("a|b", "c", sel), compareKey("a", "b|c", sel), "length prefixes keep pairs apart")
	require.True(t, isContextErr(context.Canceled))
	require.True(t, isContextErr(fmt.Errorf("x: %w", context.DeadlineExceeded)))
	require.False(t, isContextErr(errors.New("x")))
	require.Equal(t, "boom", renderError{errors.New("boom")}.Error())
}
