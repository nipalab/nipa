package domain

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// FoldPath returns a canonical case fold of the slash-separated path p: two
// paths have the same fold exactly when strings.EqualFold holds for them
// (simple Unicode case folding, so "K", "k" and the Kelvin sign all fold
// alike). Separators are kept, so the folds of p's ancestors are the
// prefixes of FoldPath(p) at its slashes. It is meant for map keys; an ASCII
// path without upper-case letters is returned as is, without allocating.
func FoldPath(p string) string {
	if !needsFold(p) {
		return p
	}
	var b strings.Builder
	b.Grow(len(p))
	for _, r := range p {
		b.WriteRune(foldRune(r))
	}
	return b.String()
}

func needsFold(p string) bool {
	for i := 0; i < len(p); i++ {
		c := p[i]
		if c >= utf8.RuneSelf || ('A' <= c && c <= 'Z') {
			return true
		}
	}
	return false
}

// foldRune maps r to one representative of its simple-fold orbit: the
// smallest rune of the orbit, lower-cased when that is an ASCII letter (so
// ASCII paths fold to lower case, as they usually are written).
func foldRune(r rune) rune {
	if r < utf8.RuneSelf {
		if 'A' <= r && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}
	least := r
	for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
		if f < least {
			least = f
		}
	}
	if 'A' <= least && least <= 'Z' {
		return least + ('a' - 'A')
	}
	return least
}

// PrefixCoversFold is PrefixCovers comparing case-insensitively
// (strings.EqualFold semantics).
func PrefixCoversFold(prefix, path string) bool {
	return PrefixCovers(FoldPath(prefix), FoldPath(path))
}
