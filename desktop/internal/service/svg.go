package service

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"io"
	"math"
	"strconv"
	"strings"

	"github.com/nipalab/nipa/internal/client/grpc/daemonpb"
)

// maxSvgBytes bounds one SVG version read for the preview. The webview
// renders the markup itself, so this only keeps the call and the IPC payload
// reasonable.
const maxSvgBytes = 8 << 20

// SvgViewBox is the root element's viewBox: min-x, min-y, width, height.
type SvgViewBox struct {
	MinX   float64 `json:"minX"`
	MinY   float64 `json:"minY"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

// SvgSide is one version of an SVG file: the markup the webview renders
// through an <img> (never inlined into the DOM) and the root <svg> sizing
// attributes, raw as written (they may carry units or percentages).
type SvgSide struct {
	Path     string      `json:"path"`
	Size     int64       `json:"size"`
	Text     string      `json:"text"`
	Width    string      `json:"width,omitempty"`
	Height   string      `json:"height,omitempty"`
	ViewBox  *SvgViewBox `json:"viewBox"`
	Error    string      `json:"error,omitempty"`
	TooLarge bool        `json:"tooLarge,omitempty"`
}

type SvgCompare struct {
	Old *SvgSide `json:"old"`
	New *SvgSide `json:"new"`
}

// SvgDiff reads the old and/or new version of an SVG file for the preview.
// A side that is too large or not an SVG document carries an error instead
// of failing the call.
func (s *Service) SvgDiff(ctx context.Context, root string, old, new *ImageRef) (*SvgCompare, error) {
	if old == nil && new == nil {
		return nil, errors.New("nothing to compare")
	}
	client, err := s.client(ctx, root)
	if err != nil {
		return nil, err
	}
	out := &SvgCompare{}
	for _, side := range []struct {
		ref  *ImageRef
		dest **SvgSide
	}{{old, &out.Old}, {new, &out.New}} {
		if side.ref == nil {
			continue
		}
		v, err := s.loadSvg(ctx, client, root, side.ref)
		if err != nil {
			return nil, err
		}
		*side.dest = v
	}
	return out, nil
}

func (s *Service) loadSvg(ctx context.Context, client daemonpb.NipaDaemonClient, root string, ref *ImageRef) (*SvgSide, error) {
	side := &SvgSide{Path: ref.Path}
	info, data, err := s.readBlob(ctx, client, root, blobRef(ref), maxSvgBytes)
	if errors.Is(err, errBlobTooLarge) {
		side.Size, side.TooLarge, side.Error = info.GetSizeBytes(), true, "the SVG is too large to preview"
		return side, nil
	}
	if err != nil {
		return nil, err
	}
	side.Size, side.Text = int64(len(data)), string(data)
	attrs, err := svgRoot(data)
	if err != nil {
		side.Error = err.Error()
		return side, nil
	}
	side.Width, side.Height, side.ViewBox = attrs.width, attrs.height, attrs.viewBox
	return side, nil
}

type svgAttrs struct {
	width, height string
	viewBox       *SvgViewBox
}

// svgRoot reads tokens up to the first element and returns its sizing
// attributes. Nothing past the root start tag is parsed, and encoding/xml
// never loads external entities or DTDs.
func svgRoot(data []byte) (svgAttrs, error) {
	d := xml.NewDecoder(bytes.NewReader(data))
	d.Strict = false
	// Declared legacy encodings: the attributes we read are ASCII, so pass
	// the bytes through instead of refusing the document.
	d.CharsetReader = func(_ string, r io.Reader) (io.Reader, error) { return r, nil }
	for {
		tok, err := d.Token()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return svgAttrs{}, errors.New("the file has no <svg> element")
			}
			return svgAttrs{}, errors.New("the file is not valid XML")
		}
		start, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		if start.Name.Local != "svg" {
			return svgAttrs{}, errors.New("the root element is <" + start.Name.Local + ">, not <svg>")
		}
		var out svgAttrs
		for _, a := range start.Attr {
			if a.Name.Space != "" && a.Name.Space != "http://www.w3.org/2000/svg" {
				continue
			}
			switch a.Name.Local {
			case "width":
				out.width = strings.TrimSpace(a.Value)
			case "height":
				out.height = strings.TrimSpace(a.Value)
			case "viewBox":
				out.viewBox = parseViewBox(a.Value)
			}
		}
		return out, nil
	}
}

// parseViewBox parses "min-x min-y width height" (spaces and/or commas). A
// malformed box or one without a positive size is ignored, as browsers do.
func parseViewBox(v string) *SvgViewBox {
	fields := strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' || r == '\n' || r == '\r' })
	if len(fields) != 4 {
		return nil
	}
	var n [4]float64
	for i, f := range fields {
		x, err := strconv.ParseFloat(f, 64)
		if err != nil || math.IsNaN(x) || math.IsInf(x, 0) {
			return nil
		}
		n[i] = x
	}
	if n[2] <= 0 || n[3] <= 0 {
		return nil
	}
	return &SvgViewBox{MinX: n[0], MinY: n[1], Width: n[2], Height: n[3]}
}
