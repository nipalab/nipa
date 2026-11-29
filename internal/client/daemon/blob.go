package daemon

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image/png"
	"io"
	"strings"
	"sync"

	"golang.org/x/sync/errgroup"
	"google.golang.org/protobuf/proto"

	clientDomain "github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/client/grpc/daemonpb"
	"github.com/nipalab/nipa/internal/client/usecase"
	"github.com/nipalab/nipa/internal/diff"
	serverDomain "github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/preview"
)

const (
	blobChunkBytes         = 64 << 10
	defaultPreviewSize     = 2048
	maxPreviewSize         = 8192
	maxPreviewInputBytes   = 512 << 20
	maxThumbnailScanBytes  = 64 << 20
	maxPreviewThreshold    = 255
	previewUnsupportedCode = 415
	previewSideOld         = "old"
	previewSideNew         = "new"
)

func blobRequest(ref *daemonpb.BlobRef) usecase.BlobRequest {
	return usecase.BlobRequest{
		Source:   usecase.BlobSource(ref.GetSource()),
		Revision: ref.GetRevision(),
		Path:     ref.GetPath(),
	}
}

func blobInfo(e diff.Entry) *daemonpb.BlobInfo {
	info := &daemonpb.BlobInfo{
		Path:      e.Path,
		SizeBytes: e.SizeBytes,
		IsBinary:  e.IsBinary,
		Kind:      string(preview.Classify(e.Path, e.IsBinary)),
	}
	if e.Hash != (serverDomain.Hash{}) {
		info.Hash = e.Hash.String()
	}
	return info
}

// ReadBlob streams one file version: its info, then its decoded content.
func (s *Server) ReadBlob(req *daemonpb.ReadBlobRequest, stream daemonpb.NipaDaemon_ReadBlobServer) error {
	ctx := stream.Context()
	rp, done, err := s.acquireDiff(ctx, req.GetRoot())
	if err != nil {
		return stream.Send(blobFailureEvent(err))
	}
	defer done()

	err = rp.diff.ReadBlob(ctx, rp.root, blobRequest(req.GetBlob()), func(e diff.Entry, r io.Reader) error {
		if err := stream.Send(&daemonpb.BlobEvent{Event: &daemonpb.BlobEvent_Info{Info: blobInfo(e)}}); err != nil {
			return err
		}
		buf := make([]byte, blobChunkBytes)
		for {
			if err := ctx.Err(); err != nil {
				return err
			}
			n, rerr := io.ReadFull(r, buf)
			if n > 0 {
				data := append([]byte(nil), buf[:n]...)
				if err := stream.Send(&daemonpb.BlobEvent{Event: &daemonpb.BlobEvent_Data{Data: data}}); err != nil {
					return err
				}
			}
			if errors.Is(rerr, io.EOF) || errors.Is(rerr, io.ErrUnexpectedEOF) {
				return nil
			}
			if rerr != nil {
				return rerr
			}
		}
	})
	if err == nil {
		return nil
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	return stream.Send(blobFailureEvent(err))
}

type decodedSide struct {
	side      string
	entry     diff.Entry
	image     *preview.Image
	thumbnail bool
}

// rawSide is one preview side as read from the repository: the entry and its
// bytes, not yet decoded.
type rawSide struct {
	entry     diff.Entry
	data      []byte
	thumbnail bool
}

// Decoders behind a seam so tests can observe when decoding runs relative to
// the repository lock.
var (
	decodeImageAt      = preview.DecodeImageAt
	decodeImageForSize = preview.DecodeImageForSize
	decodeThumbnail    = preview.DecodeThumbnail
)

// decoders is a snapshot of the decoder seams, taken once per request so
// the goroutines of a preview never read the package variables.
type decoders struct {
	imageAt   func(string, []byte, preview.Select) (*preview.Image, error)
	forSize   func(string, []byte, preview.Select, int) (*preview.Image, error)
	thumbnail func(string, []byte) (*preview.Image, error)
}

func currentDecoders() decoders {
	return decoders{imageAt: decodeImageAt, forSize: decodeImageForSize, thumbnail: decodeThumbnail}
}

// previewJob is one requested side of a Preview: its identity for the
// cache, its rendering once known (cached or produced) and, while the
// compare still needs them, its full-resolution pixels.
type previewJob struct {
	side  string
	ref   *daemonpb.BlobRef
	stat  usecase.BlobStat
	ident string // blobIdentity; empty when the side cannot be cached

	rendered *renderedSide
	image    *sideImage
}

// sideImage is a decoded side. current reports that the read matched the
// stat the identity came from, so results may be cached under it.
type sideImage struct {
	entry     diff.Entry
	image     *preview.Image
	thumbnail bool
	current   bool
}

// renderError marks a failure to encode a rendering; Preview returns it as
// an RPC error rather than a failure event, as before.
type renderError struct{ err error }

func (e renderError) Error() string { return e.err.Error() }

// Preview decodes the requested image sides, sends a downscaled PNG for each
// and, when both are present, the pixel diff statistics.
//
// Only reading the bytes holds the repository's diff lock, and the reads
// stay one after the other (old, then new). Each side decodes and renders
// in its own goroutine as soon as its bytes are in, so the old side decodes
// while the new one is read and both decodes overlap. The first failure
// cancels the other side. The compare then runs once at full resolution
// and the pixels are dropped before anything is sent; events keep their
// order (old preview, new preview, diff). A cancelled call returns its
// context error and sends nothing further.
//
// Renderings, compare summaries and multi-surface texture bytes are kept in
// the server's previewCache, keyed through StatBlob, so repeating a request
// or changing the threshold decodes nothing, and changing a texture's level
// or face decodes without reading the file again.
func (s *Server) Preview(req *daemonpb.PreviewRequest, stream daemonpb.NipaDaemon_PreviewServer) error {
	ctx := stream.Context()
	maxSize, threshold, err := previewOptions(req)
	if err != nil {
		return stream.Send(previewFailureEvent(err))
	}
	rp, done, err := s.acquireDiff(ctx, req.GetRoot())
	if err != nil {
		return stream.Send(previewFailureEvent(err))
	}
	defer done()

	sel := preview.Select{Level: int(req.GetLevel()), Face: int(req.GetFace())}
	if side, ref, ok := thumbnailRequest(req, maxSize); ok {
		return s.previewThumbnail(ctx, stream, rp, side, ref, sel, maxSize)
	}
	var jobs []*previewJob
	for _, j := range []*previewJob{{side: previewSideOld, ref: req.GetOld()}, {side: previewSideNew, ref: req.GetNew()}} {
		if j.ref != nil {
			jobs = append(jobs, j)
		}
	}
	pair := len(jobs) == 2
	summary, cmpKey := s.lookupPreview(ctx, rp, jobs, sel, maxSize)
	if err := ctx.Err(); err != nil {
		return err
	}
	needCompare := pair && summary == nil
	if needCompare || jobs[0].rendered == nil || (pair && jobs[1].rendered == nil) {
		if err := s.decodePreviewJobs(ctx, rp, jobs, sel, maxSize, needCompare, currentDecoders()); err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return ctxErr
			}
			var re renderError
			if errors.As(err, &re) {
				return re.err
			}
			return stream.Send(previewFailureEvent(err))
		}
		if needCompare {
			if err := ctx.Err(); err != nil {
				return err
			}
			summary = preview.SummarizeDiff(jobs[0].image.image, jobs[1].image.image)
			if cmpKey != "" && jobs[0].image.current && jobs[1].image.current {
				s.previews.putSummary(cmpKey, summary)
			}
		}
		for _, j := range jobs {
			j.image = nil // release the full-resolution pixels before sending
		}
	}

	for _, j := range jobs {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := sendRenderedSide(stream, j.side, *j.rendered); err != nil {
			return err
		}
	}
	if pair {
		if err := ctx.Err(); err != nil {
			return err
		}
		d := summary.At(threshold)
		return stream.Send(&daemonpb.PreviewEvent{Event: &daemonpb.PreviewEvent_Diff{Diff: imageDiffToPB(d)}})
	}
	return nil
}

// lookupPreview resolves each side's identity (StatBlob reads no content)
// and fills in what the cache already has: renderings and, for a pair, the
// compare summary. It returns the summary (nil on a miss) and the key to
// store one under (empty when a side has no identity).
func (s *Server) lookupPreview(ctx context.Context, rp *repo, jobs []*previewJob, sel preview.Select, maxSize int) (*preview.DiffSummary, string) {
	if s.previews == nil {
		return nil, ""
	}
	for _, j := range jobs {
		st, err := rp.diff.StatBlob(ctx, rp.root, blobRequest(j.ref))
		if err != nil {
			continue
		}
		if ident, ok := blobIdentity(st); ok {
			j.stat, j.ident = st, ident
			j.rendered = s.previews.rendered(renderKey(ident, sel, maxSize))
		}
	}
	if len(jobs) != 2 || jobs[0].ident == "" || jobs[1].ident == "" {
		return nil, ""
	}
	key := compareKey(jobs[0].ident, jobs[1].ident, sel)
	return s.previews.summary(key), key
}

// decodePreviewJobs decodes and renders the sides that need it, at most two
// at once. Reads are chained so they keep the request's order; a side's
// decode starts as soon as its own read is done. keepPixels leaves each
// side's full-resolution image on the job for the compare; otherwise it is
// dropped as soon as the side is rendered.
func (s *Server) decodePreviewJobs(ctx context.Context, rp *repo, jobs []*previewJob, sel preview.Select, maxSize int, keepPixels bool, dec decoders) error {
	g, gctx := errgroup.WithContext(ctx)
	prevRead := make(chan struct{})
	close(prevRead)
	for _, j := range jobs {
		if j.rendered != nil && !keepPixels {
			continue
		}
		waitFor, readDone := prevRead, make(chan struct{})
		prevRead = readDone
		g.Go(func() error {
			var once sync.Once
			markRead := func() { once.Do(func() { close(readDone) }) }
			defer markRead()
			// Wait for the previous side's read outside any shared decode, so
			// a decode shared with another request (or with the other side of
			// this one) never waits on a read that waits on it.
			select {
			case <-waitFor:
			case <-gctx.Done():
				return gctx.Err()
			}
			img, err := s.loadSideImage(gctx, rp, j, sel, dec, markRead)
			if err != nil {
				return err
			}
			if j.rendered == nil {
				if err := gctx.Err(); err != nil {
					return err
				}
				r, err := renderPreviewSide(decodedSide{side: j.side, entry: img.entry, image: img.image, thumbnail: img.thumbnail}, maxSize)
				if err != nil {
					return renderError{err}
				}
				j.rendered = &r
				if s.previews != nil && j.ident != "" && img.current {
					s.previews.putRendered(renderKey(j.ident, sel, maxSize), r)
				}
			}
			if keepPixels {
				j.image = img
			}
			return nil
		})
	}
	return g.Wait()
}

// loadSideImage decodes one side. A side with an identity shares the decode
// with concurrent requests for the same surface; when the shared decode was
// cancelled by its owner while this request still runs, it starts over.
func (s *Server) loadSideImage(ctx context.Context, rp *repo, j *previewJob, sel preview.Select, dec decoders, markRead func()) (*sideImage, error) {
	if s.previews == nil || j.ident == "" {
		return s.readDecodeSide(ctx, rp, j, sel, dec, markRead)
	}
	key := imageFlightKey(j.ident, sel)
	for {
		ch := s.previews.flight.DoChan(key, func() (any, error) {
			return s.readDecodeSide(ctx, rp, j, sel, dec, markRead)
		})
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case res := <-ch:
			if res.Err != nil {
				if isContextErr(res.Err) && ctx.Err() == nil {
					continue
				}
				return nil, res.Err
			}
			return res.Val.(*sideImage), nil
		}
	}
}

func isContextErr(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// readDecodeSide reads a side's bytes (under the runner's lock) or takes
// cached texture bytes, then decodes them outside the lock.
// Textures with several levels or faces keep their bytes in the cache so
// another surface of the same file decodes without a read.
func (s *Server) readDecodeSide(ctx context.Context, rp *repo, j *previewJob, sel preview.Select, dec decoders, markRead func()) (*sideImage, error) {
	var raw rawSide
	cached := false
	if s.previews != nil && j.ident != "" {
		raw, cached = s.previews.raw(rawKey(j.ident))
	}
	current := cached
	if cached {
		markRead()
	} else {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var err error
		raw, err = readPreviewSide(ctx, rp.diff, rp.root, j.ref)
		markRead()
		if err != nil {
			return nil, err
		}
		current = j.ident != "" && s.readStillCurrent(ctx, rp, j.ref, j.stat, raw.entry)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var img *preview.Image
	var err error
	if raw.thumbnail {
		img, err = decodeThumbnailSide(dec, raw.entry.Path, raw.data)
	} else {
		img, err = decodeImageSide(dec, raw.entry.Path, raw.data, sel, 0)
	}
	if err != nil {
		return nil, err
	}
	if !cached && current && !raw.thumbnail && (img.Levels > 1 || img.Faces > 1) {
		s.previews.putRaw(rawKey(j.ident), raw)
	}
	return &sideImage{entry: raw.entry, image: img, thumbnail: raw.thumbnail, current: current}, nil
}

func previewOptions(req *daemonpb.PreviewRequest) (int, uint8, error) {
	if req.GetOld() == nil && req.GetNew() == nil {
		return 0, 0, clientDomain.NewUserError("preview needs an old or a new side")
	}
	maxSize := int(req.GetMaxSize())
	switch {
	case maxSize == 0:
		maxSize = defaultPreviewSize
	case maxSize < 0 || maxSize > maxPreviewSize:
		return 0, 0, clientDomain.NewUserError(fmt.Sprintf("max_size must be between 1 and %d", maxPreviewSize))
	}
	threshold := req.GetThreshold()
	if threshold < 0 || threshold > maxPreviewThreshold {
		return 0, 0, clientDomain.NewUserError("threshold must be between 0 and 255")
	}
	return maxSize, uint8(threshold), nil
}

// decodePreviewSide reads one side under the runner (which holds the
// repository lock for the read only) and decodes it after the read returns.
// A positive thumbSize lets textures decode the smallest mip that covers it.
func decodePreviewSide(ctx context.Context, runner DiffRunner, root, side string, ref *daemonpb.BlobRef, sel preview.Select, thumbSize int) (decodedSide, error) {
	raw, err := readPreviewSide(ctx, runner, root, ref)
	if err != nil {
		return decodedSide{side: side}, err
	}
	if err := ctx.Err(); err != nil {
		return decodedSide{side: side}, err
	}
	out := decodedSide{side: side, entry: raw.entry, thumbnail: raw.thumbnail}
	dec := currentDecoders()
	if raw.thumbnail {
		out.image, err = decodeThumbnailSide(dec, raw.entry.Path, raw.data)
	} else {
		out.image, err = decodeImageSide(dec, raw.entry.Path, raw.data, sel, thumbSize)
	}
	return out, err
}

// readPreviewSide copies a side's bytes out of the repository, with the same
// size limits as before, and does nothing else inside the read callback.
func readPreviewSide(ctx context.Context, runner DiffRunner, root string, ref *daemonpb.BlobRef) (rawSide, error) {
	var raw rawSide
	err := runner.ReadBlob(ctx, root, blobRequest(ref), func(e diff.Entry, r io.Reader) error {
		raw.entry = e
		if preview.HasEmbeddedThumbnail(e.Path) {
			data, err := io.ReadAll(io.LimitReader(r, maxThumbnailScanBytes))
			if err != nil {
				return err
			}
			raw.data, raw.thumbnail = data, true
			return nil
		}
		if kind := preview.Classify(e.Path, true); kind != preview.KindImage {
			return unsupportedPreview(fmt.Sprintf("no preview for %s files", kind))
		}
		data, err := io.ReadAll(io.LimitReader(r, maxPreviewInputBytes+1))
		if err != nil {
			return err
		}
		if len(data) > maxPreviewInputBytes {
			return unsupportedPreview(fmt.Sprintf("%s is too large to preview", e.Path))
		}
		raw.data = data
		return nil
	})
	return raw, err
}

func decodeImageSide(dec decoders, path string, data []byte, sel preview.Select, thumbSize int) (*preview.Image, error) {
	var img *preview.Image
	var err error
	if thumbSize > 0 {
		img, err = dec.forSize(path, data, sel, thumbSize)
	} else {
		img, err = dec.imageAt(path, data, sel)
	}
	switch {
	case errors.Is(err, preview.ErrUnsupported):
		return nil, unsupportedPreview(fmt.Sprintf("%s: %s", path, unsupportedReason(err)))
	case errors.Is(err, preview.ErrTooLarge):
		return nil, unsupportedPreview(fmt.Sprintf("%s is too large to preview", path))
	case err != nil:
		return nil, clientDomain.NewUserError(err.Error())
	}
	return img, nil
}

func decodeThumbnailSide(dec decoders, path string, data []byte) (*preview.Image, error) {
	img, err := dec.thumbnail(path, data)
	switch {
	case errors.Is(err, preview.ErrNoThumbnail):
		return nil, unsupportedPreview(fmt.Sprintf("%s has no embedded thumbnail", path))
	case errors.Is(err, preview.ErrUnsupported):
		return nil, unsupportedPreview(fmt.Sprintf("%s: this file version has no readable thumbnail", path))
	case err != nil:
		return nil, unsupportedPreview(fmt.Sprintf("%s: %s", path, strings.TrimPrefix(err.Error(), "preview: ")))
	}
	return img, nil
}

func unsupportedReason(err error) string {
	if msg := strings.TrimPrefix(err.Error(), preview.ErrUnsupported.Error()+": "); msg != err.Error() {
		return msg + " not supported yet"
	}
	return "unsupported image format"
}

// renderedSide is one side as sent: its info (without the side name) and
// its encoded PNG. It is what the thumbnail cache stores.
type renderedSide struct {
	info *daemonpb.ImagePreview
	png  []byte
}

// renderPreviewSide downscales and encodes a decoded side.
func renderPreviewSide(side decodedSide, maxSize int) (renderedSide, error) {
	img := side.image
	scaled := preview.Downscale(img.Pixels, maxSize)
	previewW, previewH := scaled.Rect.Dx(), scaled.Rect.Dy()
	encoded := scaled
	if img.HDR != nil {
		f := preview.DownscaleFloat(img.HDR, maxSize)
		previewW, previewH = f.Width, f.Height
		encoded = preview.PackHDR(f)
	}
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&buf, encoded); err != nil {
		return renderedSide{}, err
	}
	width, height := img.SurfaceSize()
	info := &daemonpb.ImagePreview{
		Width:         int32(width),
		Height:        int32(height),
		Format:        img.Format,
		BitDepth:      int32(img.BitDepth),
		HasAlpha:      img.HasAlpha,
		SizeBytes:     side.entry.SizeBytes,
		PreviewWidth:  int32(previewW),
		PreviewHeight: int32(previewH),
		Encoding:      img.Encoding,
		Levels:        int32(img.Levels),
		Faces:         int32(img.Faces),
		Cube:          img.Cube,
		Level:         int32(img.Level),
		Face:          int32(img.Face),
		Hdr:           img.HDR != nil,
		Layers:        layersToPB(img.Layers),
		Thumbnail:     side.thumbnail,
	}
	return renderedSide{info: info, png: buf.Bytes()}, nil
}

// sendRenderedSide sends a side's info and then its PNG in chunks.
func sendRenderedSide(stream daemonpb.NipaDaemon_PreviewServer, side string, r renderedSide) error {
	info := proto.Clone(r.info).(*daemonpb.ImagePreview)
	info.Side = side
	if err := stream.Send(&daemonpb.PreviewEvent{Event: &daemonpb.PreviewEvent_Image{Image: info}}); err != nil {
		return err
	}
	data := r.png
	for len(data) > 0 {
		n := min(len(data), blobChunkBytes)
		chunk := &daemonpb.PreviewData{Side: side, Png: data[:n]}
		if err := stream.Send(&daemonpb.PreviewEvent{Event: &daemonpb.PreviewEvent_Data{Data: chunk}}); err != nil {
			return err
		}
		data = data[n:]
	}
	return nil
}

func layersToPB(layers []preview.Layer) []*daemonpb.ImageLayer {
	out := make([]*daemonpb.ImageLayer, 0, len(layers))
	for _, l := range layers {
		out = append(out, &daemonpb.ImageLayer{
			Name: l.Name, Kind: l.Kind, Depth: int32(l.Depth), Visible: l.Visible, Opacity: int32(l.Opacity),
			Blend: l.Blend, X: int32(l.X), Y: int32(l.Y), Width: int32(l.Width), Height: int32(l.Height), Hash: l.Hash,
		})
	}
	return out
}

func imageDiffToPB(d preview.ImageDiff) *daemonpb.ImageDiffStats {
	return &daemonpb.ImageDiffStats{
		ChangedPixels:   int64(d.ChangedPixels),
		TotalPixels:     int64(d.TotalPixels),
		ChangedRatio:    d.ChangedRatio,
		MaxDelta:        int32(d.MaxDelta),
		BoundsX:         int32(d.Bounds.Min.X),
		BoundsY:         int32(d.Bounds.Min.Y),
		BoundsWidth:     int32(d.Bounds.Dx()),
		BoundsHeight:    int32(d.Bounds.Dy()),
		SizeChanged:     d.SizeChanged,
		FormatChanged:   d.FormatChanged,
		BitDepthChanged: d.BitDepthChanged,
		AlphaChanged:    d.AlphaChanged,
	}
}

func unsupportedPreview(message string) error {
	return &clientDomain.Error{Code: previewUnsupportedCode, Message: message}
}

func blobFailureEvent(err error) *daemonpb.BlobEvent {
	code := failureCode(err)
	if code == 404 && !errors.Is(err, usecase.ErrFileMissing) {
		code = 502
	}
	return &daemonpb.BlobEvent{Event: &daemonpb.BlobEvent_Failure{
		Failure: &daemonpb.OpFailure{Code: code, Message: err.Error()},
	}}
}

func previewFailureEvent(err error) *daemonpb.PreviewEvent {
	return &daemonpb.PreviewEvent{Event: &daemonpb.PreviewEvent_Failure{
		Failure: opFailure(err),
	}}
}
