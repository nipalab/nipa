package preview

import "image"

type ImageDiff struct {
	OldWidth, OldHeight int
	NewWidth, NewHeight int
	SizeChanged         bool
	FormatChanged       bool
	BitDepthChanged     bool
	AlphaChanged        bool
	ChangedPixels       int
	TotalPixels         int
	ChangedRatio        float64
	MaxDelta            uint8
	Bounds              image.Rectangle
}

// CompareImages counts pixels whose largest channel delta exceeds threshold.
// Fully transparent pixels compare equal whatever their color. Images of
// different sizes report no pixel statistics.
func CompareImages(oldImg, newImg *Image, threshold uint8) ImageDiff {
	return SummarizeDiff(oldImg, newImg).At(threshold)
}

// DiffSummary is the outcome of one pixel compare for every threshold at
// once: per delta value, how many pixels have it and their bounding box. It
// is a few kilobytes whatever the image size, so a caller can keep it and
// answer a threshold change without the pixels.
type DiffSummary struct {
	base   ImageDiff
	counts [256]int
	bounds [256]image.Rectangle
}

// SummarizeDiff scans both images once; At then reports what CompareImages
// would for a given threshold.
func SummarizeDiff(oldImg, newImg *Image) *DiffSummary {
	s := &DiffSummary{base: ImageDiff{
		OldWidth: oldImg.Width(), OldHeight: oldImg.Height(),
		NewWidth: newImg.Width(), NewHeight: newImg.Height(),
		FormatChanged:   oldImg.Format != newImg.Format,
		BitDepthChanged: oldImg.BitDepth != newImg.BitDepth,
		AlphaChanged:    oldImg.HasAlpha != newImg.HasAlpha,
	}}
	d := &s.base
	if d.OldWidth != d.NewWidth || d.OldHeight != d.NewHeight {
		d.SizeChanged = true
		return s
	}
	a, b := oldImg.Pixels, newImg.Pixels
	w, h := d.NewWidth, d.NewHeight
	d.TotalPixels = w * h
	// Bounds per delta value as inclusive min/max corners; a delta of zero
	// never exceeds a threshold, so it only needs counting.
	var minX, minY, maxX, maxY [256]int
	for v := range 256 {
		minX[v], minY[v], maxX[v], maxY[v] = w, h, -1, -1
	}
	for y := range h {
		ra := a.Pix[y*a.Stride : y*a.Stride+w*4]
		rb := b.Pix[y*b.Stride : y*b.Stride+w*4]
		for x := range w {
			delta := pixelDelta(ra[x*4:x*4+4], rb[x*4:x*4+4])
			s.counts[delta]++
			if delta == 0 {
				continue
			}
			minX[delta] = min(minX[delta], x)
			maxX[delta] = max(maxX[delta], x)
			if maxY[delta] < 0 {
				minY[delta] = y
			}
			maxY[delta] = y
		}
	}
	for v := 1; v < 256; v++ {
		if maxY[v] >= 0 {
			s.bounds[v] = image.Rect(minX[v], minY[v], maxX[v]+1, maxY[v]+1)
		}
	}
	return s
}

// At returns the statistics for one threshold.
func (s *DiffSummary) At(threshold uint8) ImageDiff {
	d := s.base
	if d.SizeChanged {
		return d
	}
	for v := 255; v > 0; v-- {
		if s.counts[v] > 0 {
			d.MaxDelta = uint8(v)
			break
		}
	}
	for v := int(threshold) + 1; v < 256; v++ {
		d.ChangedPixels += s.counts[v]
		d.Bounds = d.Bounds.Union(s.bounds[v])
	}
	if d.TotalPixels > 0 {
		d.ChangedRatio = float64(d.ChangedPixels) / float64(d.TotalPixels)
	}
	return d
}

func pixelDelta(p, q []byte) uint8 {
	if p[3] == 0 && q[3] == 0 {
		return 0
	}
	var m uint8
	for i := range 4 {
		v := p[i] - q[i]
		if q[i] > p[i] {
			v = q[i] - p[i]
		}
		m = max(m, v)
	}
	return m
}
