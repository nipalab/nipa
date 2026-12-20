package domain

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestFoldPath(t *testing.T) {
	require.Equal(t, "vendor/ext", FoldPath("vendor/ext"))
	require.Equal(t, "vendor/ext", FoldPath("Vendor/EXT"))
	require.Equal(t, FoldPath("straße/k"), FoldPath("STRAẞE/\u212a"), "Kelvin sign folds with k")
	require.Equal(t, FoldPath("ſ"), FoldPath("S"), "long s folds with s")
	require.Equal(t, FoldPath("ünï/çödé"), FoldPath("ÜNÏ/ÇÖDÉ"))
	require.Equal(t, "日本/x", FoldPath("日本/X"))
	require.NotEqual(t, FoldPath("a/b"), FoldPath("a/c"))

	for _, pair := range [][2]string{{"Vendor/Ext/x", "vendor/ext/X"}, {"ΣΑΣ", "σας"}, {"ǅ", "ǆ"}, {"\u212a", "K"}} {
		require.True(t, strings.EqualFold(pair[0], pair[1]))
		require.Equal(t, FoldPath(pair[0]), FoldPath(pair[1]), pair)
	}
	// Separators stay where they are.
	require.Equal(t, strings.Count("\u212aA/ſB/c", "/"), strings.Count(FoldPath("\u212aA/ſB/c"), "/"))
}

func TestFoldPath_NoAllocationWhenFolded(t *testing.T) {
	allocs := testing.AllocsPerRun(100, func() { _ = FoldPath("vendor/ext/file.txt") })
	require.Zero(t, allocs)
}

func TestPrefixCoversFold(t *testing.T) {
	require.True(t, PrefixCoversFold("vendor/ext", "Vendor/Ext/x"))
	require.True(t, PrefixCoversFold("vendor/ext", "VENDOR/EXT"))
	require.False(t, PrefixCoversFold("vendor/ext", "Vendor/ExtFoo/x"))
	require.True(t, PrefixCoversFold("", "a"))
}
