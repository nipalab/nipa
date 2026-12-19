package service

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

const (
	oldSvg = `<?xml version="1.0"?><!-- logo --><svg xmlns="http://www.w3.org/2000/svg" width="64" height="32px" viewBox="0 0 64 32"><rect width="64" height="32"/></svg>`
	newSvg = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="-1,-2, 10 20"><circle r="4"/></svg>`
)

func TestService_SvgDiffReadsBothSides(t *testing.T) {
	svc, d := newModels(t, map[string]string{"ui/old.svg": oldSvg, "ui/logo.svg": newSvg})
	out, err := svc.SvgDiff(ctx, "/r", &ImageRef{Source: "snapshot", Path: "ui/old.svg"}, &ImageRef{Source: "working", Path: "ui/logo.svg"})
	require.NoError(t, err)
	require.Equal(t, &SvgSide{Path: "ui/old.svg", Size: int64(len(oldSvg)), Text: oldSvg, Width: "64", Height: "32px", ViewBox: &SvgViewBox{Width: 64, Height: 32}}, out.Old)
	require.Equal(t, &SvgViewBox{MinX: -1, MinY: -2, Width: 10, Height: 20}, out.New.ViewBox)
	require.Empty(t, out.New.Width)
	require.Empty(t, out.New.Error)
	require.Len(t, d.reads, 2)
	require.Equal(t, "snapshot", d.reads[0].GetBlob().GetSource())
}

func TestService_SvgDiffSingleSideAndErrors(t *testing.T) {
	svc, d := newModels(t, map[string]string{
		"add.svg":   newSvg,
		"big.svg":   "x",
		"html.svg":  "<html><body/></html>",
		"bad.svg":   "<svg <<",
		"empty.svg": "  <!-- nothing -->  ",
		"box.svg":   `<svg viewBox="0 0 0 10" width=" 5 "/>`,
	})
	d.sizes["big.svg"] = maxSvgBytes + 1

	out, err := svc.SvgDiff(ctx, "/r", nil, &ImageRef{Source: "working", Path: "add.svg"})
	require.NoError(t, err)
	require.Nil(t, out.Old)
	require.Equal(t, newSvg, out.New.Text)

	out, err = svc.SvgDiff(ctx, "/r", &ImageRef{Source: "snapshot", Path: "big.svg"}, nil)
	require.NoError(t, err)
	require.Nil(t, out.New)
	require.True(t, out.Old.TooLarge)
	require.Empty(t, out.Old.Text)
	require.Equal(t, int64(maxSvgBytes+1), out.Old.Size)
	require.NotEmpty(t, out.Old.Error)

	for path, want := range map[string]string{
		"html.svg":  "the root element is <html>, not <svg>",
		"bad.svg":   "the file is not valid XML",
		"empty.svg": "the file has no <svg> element",
	} {
		out, err = svc.SvgDiff(ctx, "/r", nil, &ImageRef{Source: "working", Path: path})
		require.NoError(t, err, path)
		require.Equal(t, want, out.New.Error, path)
		require.NotEmpty(t, out.New.Text, "the source stays available for %s", path)
	}

	out, err = svc.SvgDiff(ctx, "/r", nil, &ImageRef{Source: "working", Path: "box.svg"})
	require.NoError(t, err)
	require.Nil(t, out.New.ViewBox, "a viewBox without a size is ignored")
	require.Equal(t, "5", out.New.Width)

	_, err = svc.SvgDiff(ctx, "/r", nil, nil)
	require.Error(t, err)
	_, err = svc.SvgDiff(ctx, "/r", nil, &ImageRef{Source: "working", Path: "gone.svg"})
	require.ErrorIs(t, err, errBlobMissing)

	d.err = errors.New("daemon down")
	_, err = svc.SvgDiff(ctx, "/r", &ImageRef{Path: "add.svg"}, nil)
	require.Error(t, err)
}

func TestSvgRootAttributes(t *testing.T) {
	got, err := svgRoot([]byte(`<?xml version="1.0" encoding="ISO-8859-1"?>
<!DOCTYPE svg [<!ENTITY ext SYSTEM "file:///etc/passwd">]>
<s:svg xmlns:s="http://www.w3.org/2000/svg" xmlns:x="urn:other" x:width="1" s:width="7" height="8"><text>&ext;</text></s:svg>`))
	require.NoError(t, err)
	require.Equal(t, svgAttrs{width: "7", height: "8"}, got)
}

func TestParseViewBox(t *testing.T) {
	require.Equal(t, &SvgViewBox{MinX: 1, MinY: 2, Width: 3, Height: 4}, parseViewBox(" 1\t2\n3,4 "))
	for _, bad := range []string{"", "1 2 3", "1 2 3 4 5", "a b c d", "0 0 -1 4", "0 0 4 0", "0 0 NaN 4", "0 0 Inf 4"} {
		require.Nil(t, parseViewBox(bad), bad)
	}
}
