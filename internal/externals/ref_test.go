package externals

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResolve(t *testing.T) {
	const parent = "https://nipa.acme.dev:8443/acme/game/sub"
	cases := []struct {
		in   string
		want Resolved
	}{
		{"../engine", Resolved{URL: "https://nipa.acme.dev:8443/acme/engine", Origin: "https://nipa.acme.dev:8443", Host: "nipa.acme.dev:8443", Org: "acme", Project: "engine"}},
		{"../engine/src/", Resolved{URL: "https://nipa.acme.dev:8443/acme/engine/src", Origin: "https://nipa.acme.dev:8443", Host: "nipa.acme.dev:8443", Org: "acme", Project: "engine", Path: "src"}},
		{"/other/lib", Resolved{URL: "https://nipa.acme.dev:8443/other/lib", Origin: "https://nipa.acme.dev:8443", Host: "nipa.acme.dev:8443", Org: "other", Project: "lib"}},
		{"/other/lib/a//b", Resolved{URL: "https://nipa.acme.dev:8443/other/lib/a/b", Origin: "https://nipa.acme.dev:8443", Host: "nipa.acme.dev:8443", Org: "other", Project: "lib", Path: "a/b"}},
		{"http://mirror:9000/o/p", Resolved{URL: "http://mirror:9000/o/p", Origin: "http://mirror:9000", Host: "mirror:9000", Org: "o", Project: "p"}},
		{"HTTPS://mirror/o/p/x", Resolved{URL: "https://mirror/o/p/x", Origin: "https://mirror", Host: "mirror", Org: "o", Project: "p", Path: "x"}},
		{"assets.acme.dev/acme/art", Resolved{URL: "https://assets.acme.dev/acme/art", Origin: "https://assets.acme.dev", Host: "assets.acme.dev", Org: "acme", Project: "art"}},
	}
	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			got, err := Resolve(tc.in, parent)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}

	// A scheme-less absolute URL takes the parent's scheme.
	got, err := Entry{URL: "h:1/o/p"}.Resolve("http://local:8080/a/b")
	require.NoError(t, err)
	assert.Equal(t, "http://h:1/o/p", got.URL)
}

func TestResolve_Errors(t *testing.T) {
	for _, tc := range []struct{ in, parent, msg string }{
		{"../p", "ftp://h/o/p", "invalid parent url"},
		{"../p", "https:///o/p", "invalid parent url"},
		{"../p", "::", "invalid parent url"},
		{"../p", "https://h", "no org"},
		{"", "https://h/o/p", "empty url"},
	} {
		_, err := Resolve(tc.in, tc.parent)
		require.Error(t, err, tc.in+" "+tc.parent)
		assert.Contains(t, err.Error(), tc.msg)
	}
}

func TestParseRef(t *testing.T) {
	r, err := ParseRef("https://h:1/o/p/a")
	require.NoError(t, err)
	assert.Equal(t, Ref{Kind: RefAbsolute, Scheme: "https", Host: "h:1", Org: "o", Project: "p", Path: "a"}, r)
	r, err = ParseRef("../p")
	require.NoError(t, err)
	assert.Equal(t, Ref{Kind: RefSameOrg, Project: "p"}, r)
	r, err = ParseRef("/o/p")
	require.NoError(t, err)
	assert.Equal(t, Ref{Kind: RefSameServer, Org: "o", Project: "p"}, r)

	for _, bad := range []string{
		"  ", "../", "..//x", "../p/../q", "/o", "/o/", "//h/o/p", "/../p",
		"h", "h/o", "h/o/", "/h", "ftp://h/o/p", "https://", "https:///o/p",
		"u@h/o/p", "h/o/p?x=1", "h/o/p#f", `h\o\p`, "../a b", "./p", "../..",
		"h/o/p/../../x",
	} {
		_, err := ParseRef(bad)
		assert.Error(t, err, bad)
	}
}
