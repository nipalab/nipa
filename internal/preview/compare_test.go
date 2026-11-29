package preview

import (
	"image"
	"image/color"
	"math/rand/v2"
	"testing"

	"github.com/stretchr/testify/assert"
)

func wrap(img *image.NRGBA) *Image {
	return &Image{Pixels: img, Format: "png", BitDepth: 8, HasAlpha: hasAlpha(img)}
}

func TestCompareImagesIdentical(t *testing.T) {
	a := wrap(sampleNRGBA(4, 3))
	d := CompareImages(a, wrap(sampleNRGBA(4, 3)), 0)
	assert.Zero(t, d.ChangedPixels)
	assert.Equal(t, 12, d.TotalPixels)
	assert.Zero(t, d.ChangedRatio)
	assert.True(t, d.Bounds.Empty())
	assert.False(t, d.SizeChanged || d.FormatChanged || d.BitDepthChanged || d.AlphaChanged)
}

func TestCompareImagesChangedRegion(t *testing.T) {
	oldImg := sampleNRGBA(4, 4)
	newImg := sampleNRGBA(4, 4)
	newImg.SetNRGBA(1, 2, color.NRGBA{R: 1, G: 2, B: 3, A: 255})
	newImg.SetNRGBA(3, 3, color.NRGBA{R: 40 * 3, G: 60 * 3, B: 95, A: 255})

	d := CompareImages(wrap(oldImg), wrap(newImg), 0)
	assert.Equal(t, 2, d.ChangedPixels)
	assert.Equal(t, image.Rect(1, 2, 4, 4), d.Bounds)
	assert.InDelta(t, 2.0/16, d.ChangedRatio, 1e-9)
	assert.Equal(t, uint8(118), d.MaxDelta)

	d = CompareImages(wrap(oldImg), wrap(newImg), 5)
	assert.Equal(t, 1, d.ChangedPixels)
	assert.Equal(t, image.Rect(1, 2, 2, 3), d.Bounds)
}

func TestCompareImagesTransparentPixelsEqual(t *testing.T) {
	oldImg := image.NewNRGBA(image.Rect(0, 0, 1, 1))
	newImg := image.NewNRGBA(image.Rect(0, 0, 1, 1))
	newImg.SetNRGBA(0, 0, color.NRGBA{R: 200})
	d := CompareImages(wrap(oldImg), wrap(newImg), 0)
	assert.Zero(t, d.ChangedPixels)
}

func TestCompareImagesMetadataChanges(t *testing.T) {
	oldImg := wrap(sampleNRGBA(4, 4))
	newImg := wrap(sampleNRGBA(8, 4))
	newImg.Format = "tga"
	newImg.BitDepth = 16
	newImg.HasAlpha = true

	d := CompareImages(oldImg, newImg, 0)
	assert.True(t, d.SizeChanged)
	assert.True(t, d.FormatChanged)
	assert.True(t, d.BitDepthChanged)
	assert.True(t, d.AlphaChanged)
	assert.Zero(t, d.TotalPixels)
	assert.Equal(t, 8, d.NewWidth)
	assert.Equal(t, 4, d.OldWidth)
}

// referenceCompare is the original per-threshold scan, kept to check that
// DiffSummary.At reports exactly the same statistics.
func referenceCompare(a, b *image.NRGBA, threshold uint8) ImageDiff {
	w, h := b.Rect.Dx(), b.Rect.Dy()
	d := ImageDiff{TotalPixels: w * h}
	for y := range h {
		for x := range w {
			delta := pixelDelta(a.Pix[y*a.Stride+x*4:], b.Pix[y*b.Stride+x*4:])
			d.MaxDelta = max(d.MaxDelta, delta)
			if delta > threshold {
				d.ChangedPixels++
				d.Bounds = d.Bounds.Union(image.Rect(x, y, x+1, y+1))
			}
		}
	}
	d.ChangedRatio = float64(d.ChangedPixels) / float64(d.TotalPixels)
	return d
}

func TestDiffSummaryMatchesPerThresholdScan(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	for range 20 {
		w, h := 1+r.IntN(17), 1+r.IntN(13)
		a, b := image.NewNRGBA(image.Rect(0, 0, w, h)), image.NewNRGBA(image.Rect(0, 0, w, h))
		for i := range a.Pix {
			a.Pix[i] = byte(r.UintN(256))
			b.Pix[i] = a.Pix[i]
			if r.IntN(4) == 0 {
				b.Pix[i] = byte(r.UintN(256))
			}
		}
		s := SummarizeDiff(wrap(a), wrap(b))
		for _, th := range []uint8{0, 1, 7, 64, 128, 200, 254, 255} {
			got, want := s.At(th), referenceCompare(a, b, th)
			assert.Equal(t, want.ChangedPixels, got.ChangedPixels, "threshold %d", th)
			assert.Equal(t, want.MaxDelta, got.MaxDelta, "threshold %d", th)
			assert.Equal(t, want.Bounds, got.Bounds, "threshold %d", th)
			assert.InDelta(t, want.ChangedRatio, got.ChangedRatio, 1e-12, "threshold %d", th)
			assert.Equal(t, want.TotalPixels, got.TotalPixels)
			assert.Equal(t, got, CompareImages(wrap(a), wrap(b), th))
		}
	}
}

func TestDiffSummarySizeChanged(t *testing.T) {
	s := SummarizeDiff(wrap(sampleNRGBA(4, 4)), wrap(sampleNRGBA(4, 3)))
	d := s.At(0)
	assert.True(t, d.SizeChanged)
	assert.Zero(t, d.TotalPixels)
	assert.Zero(t, d.MaxDelta)
}
