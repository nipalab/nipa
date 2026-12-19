package externals

import (
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const sample = `# path                 url                                    pin and options
third_party/engine     /acme/engine                           commit=4fz1k9q2ab branch=main

Packages/com.acme.ui   ../ui-kit                              tag=v2.1.0 commit=9kk20xq1zz
art/shared             https://assets.acme.dev/acme/art-lib   commit=7qq1x0aa2b sparse=textures,materials optional
vendor/physics         ../physics                             commit=2bb9k1m0qq root=src   # trailing
"Art Shared/lib"       ../lib                                 branch=main float future=1
`

func TestParse_Sample(t *testing.T) {
	f, err := Parse([]byte(sample))
	require.NoError(t, err)
	entries := f.Entries()
	require.Len(t, entries, 5)

	assert.Equal(t, Entry{Path: "third_party/engine", URL: "/acme/engine", Commit: "4fz1k9q2ab", Branch: "main", Line: 2}, entries[0])
	assert.Equal(t, "Packages/com.acme.ui", entries[1].Path)
	assert.Equal(t, "v2.1.0", entries[1].Tag)
	assert.Equal(t, 4, entries[1].Line)
	assert.Equal(t, []string{"textures", "materials"}, entries[2].Sparse)
	assert.True(t, entries[2].Optional)
	assert.Equal(t, "src", entries[3].Root)
	assert.True(t, entries[3].Pinned())
	assert.Equal(t, "Art Shared/lib", entries[4].Path)
	assert.True(t, entries[4].Floating())
	assert.Equal(t, []Option{{Key: "future", Value: "1"}}, entries[4].Unknown)

	warns := f.Warnings()
	require.Len(t, warns, 1)
	assert.Equal(t, 7, warns[0].Line)
	assert.Contains(t, warns[0].String(), ".nipaexternals:7: unknown option")

	assert.Equal(t, sample, string(f.Bytes()))
	assert.Equal(t, []string{"third_party/engine", "Packages/com.acme.ui", "art/shared", "vendor/physics", "Art Shared/lib"}, f.Paths())

	got, ok := f.Lookup("/vendor//physics/")
	require.True(t, ok)
	assert.Equal(t, "../physics", got.URL)
	_, ok = f.Lookup("nope")
	assert.False(t, ok)
	_, ok = f.Lookup("../x")
	assert.False(t, ok)
}

func TestParse_Empty(t *testing.T) {
	for _, in := range []string{"", "\n", "# only a comment\n", "   \t\n\n"} {
		f, err := Parse([]byte(in))
		require.NoError(t, err, in)
		assert.Empty(t, f.Entries())
		assert.Equal(t, in, string(f.Bytes()))
	}
}

func TestParse_Errors(t *testing.T) {
	cases := []struct {
		name string
		in   string
		line int
		msg  string
	}{
		{"one field", "a\n", 1, "expected"},
		{"path with eq", "a=b url\n", 1, "path and url come first"},
		{"url with eq", "a u=1\n", 1, "path and url come first"},
		{"root path", "/ ../x commit=4fz1k9q2ab\n", 1, "must not be the project root"},
		{"dotdot", "a/../../b ../x\n", 1, ".. segment"},
		{"nipa segment", "a/.nipa/b ../x\n", 1, "reserved"},
		{"nipa case", "a/.NIPA ../x\n", 1, "reserved"},
		{"externals file", ".nipaexternals ../x\n", 1, "externals file itself"},
		{"duplicate", "a ../x\n# c\na/ ../y\n", 3, "duplicate external path \"a\" (also on line 1)"},
		{"overlap", "a/b ../x\na ../y\n", 2, "is inside external \"a\""},
		{"branch no pin", "a ../x branch=main\n", 1, "add commit=<id>"},
		{"float commit", "a ../x branch=main float commit=4fz1k9q2ab\n", 1, "float cannot be combined"},
		{"float no branch", "a ../x float\n", 1, "float needs branch"},
		{"float value", "a ../x float=1\n", 1, "bare keyword"},
		{"optional value", "a ../x optional=yes\n", 1, "bare keyword"},
		{"no value", "a ../x commit\n", 1, "needs a value"},
		{"empty value", "a ../x tag=\n", 1, "needs a value"},
		{"twice", "a ../x tag=a tag=b\n", 1, "given twice"},
		{"bad commit", "a ../x commit=!!\n", 1, "invalid commit"},
		{"root and url path", "a ../x/src root=lib\n", 1, "root= cannot be combined"},
		{"bad root", "a ../x root=..\n", 1, "invalid root"},
		{"root slash", "a ../x root=/\n", 1, "invalid root"},
		{"bad sparse", "a ../x sparse=a,,b\n", 1, "invalid sparse prefix"},
		{"space segment", "\"a /b\" ../x\n", 1, "starts or ends with a space"},
		{"unnamed option", "a ../x =v\n", 1, "option without a name"},
		{"unterminated", "\"a b ../x\n", 1, "unterminated quote"},
		{"conflict start", "a ../x\n<<<<<<< ours\n", 2, "resolve the conflict"},
		{"conflict mid", "=======\n", 1, "conflict marker"},
		{"conflict end", ">>>>>>> theirs\n", 1, "conflict marker"},
		{"conflict base", "||||||| base\n", 1, "conflict marker"},
		{"bad url", "a ftp://h/o/p\n", 1, "scheme must be http or https"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(tc.in))
			require.Error(t, err)
			var pe *ParseError
			require.True(t, errors.As(err, &pe), "%T", err)
			assert.Equal(t, tc.line, pe.Line)
			assert.Contains(t, err.Error(), tc.msg)
		})
	}
}

func TestParse_Quoting(t *testing.T) {
	in := "\"My Art/lib\" \"../x\" root=\"Sub Dir\" tag=\"a\\\"b\\\\c\" \"weird key\"=\"v v\" \"bare word\"\n"
	f, err := Parse([]byte(in))
	require.NoError(t, err)
	e := f.Entries()[0]
	assert.Equal(t, "My Art/lib", e.Path)
	assert.Equal(t, "Sub Dir", e.Root)
	assert.Equal(t, `a"b\c`, e.Tag)
	assert.Equal(t, []Option{{Key: "weird key", Value: "v v"}, {Key: "bare word", Bare: true}}, e.Unknown)
	assert.Len(t, f.Warnings(), 2)

	line := Format(e)
	assert.Equal(t, `"My Art/lib" ../x tag="a\"b\\c" root="Sub Dir" "weird key"="v v" "bare word"`, line)
	f2, err := Parse([]byte(line))
	require.NoError(t, err)
	e.Line = 1
	assert.Equal(t, e, f2.Entries()[0])
}

func TestParse_CRLFAndNoTrailingNewline(t *testing.T) {
	in := "# c\r\na ../x commit=4fz1k9q2ab\r\nb ../y commit=4fz1k9q2ab"
	f, err := Parse([]byte(in))
	require.NoError(t, err)
	require.Len(t, f.Entries(), 2)
	assert.Equal(t, in, string(f.Bytes()))

	require.NoError(t, f.Set(Entry{Path: "c", URL: "../z", Tag: "v1"}))
	assert.Equal(t, in+"\nc ../z tag=v1\r\n", string(f.Bytes()))
}

func TestFile_SetReplaceAppendRemove(t *testing.T) {
	f, err := Parse([]byte(sample))
	require.NoError(t, err)

	// Replace keeps every other line verbatim.
	e, ok := f.Lookup("vendor/physics")
	require.True(t, ok)
	e.Commit = "3cc0aa1bbb"
	require.NoError(t, f.Set(e))
	want := strings.Replace(sample,
		"vendor/physics         ../physics                             commit=2bb9k1m0qq root=src   # trailing",
		"vendor/physics ../physics commit=3cc0aa1bbb root=src", 1)
	assert.Equal(t, want, string(f.Bytes()))
	got, _ := f.Lookup("vendor/physics")
	assert.Equal(t, 6, got.Line)

	// Append.
	require.NoError(t, f.Set(Entry{Path: "/tools/x/", URL: "host:8080/o/p", Commit: "3cc0aa1bbb", Optional: true, Sparse: []string{"a/", "b"}}))
	assert.True(t, strings.HasSuffix(string(f.Bytes()), "\ntools/x host:8080/o/p commit=3cc0aa1bbb sparse=a,b optional\n"))
	got, _ = f.Lookup("tools/x")
	assert.Equal(t, 8, got.Line)

	// Invalid Set leaves the file unchanged.
	before := string(f.Bytes())
	require.Error(t, f.Set(Entry{Path: "tools/x/y", URL: "../q"}))
	require.Error(t, f.Set(Entry{Path: "tools", URL: "../q"}))
	require.Error(t, f.Set(Entry{Path: "z", URL: ""}))
	require.Error(t, f.Set(Entry{Path: "z", URL: "../q", Branch: "main"}))
	assert.Equal(t, before, string(f.Bytes()))

	// Remove shifts later line numbers.
	assert.True(t, f.Remove("third_party/engine"))
	assert.False(t, f.Remove("third_party/engine"))
	got, _ = f.Lookup("tools/x")
	assert.Equal(t, 7, got.Line)
	assert.NotContains(t, string(f.Bytes()), "third_party")
}

func TestFile_SetOnEmptyAndRemoveAll(t *testing.T) {
	f, err := Parse(nil)
	require.NoError(t, err)
	require.NoError(t, f.Set(Entry{Path: "a", URL: "../x", Branch: "main", Float: true}))
	assert.Equal(t, "a ../x branch=main float\n", string(f.Bytes()))
	assert.True(t, f.Remove("a"))
	assert.Equal(t, "", string(f.Bytes()))
}

func TestEntry_ValidateNormalizes(t *testing.T) {
	e := Entry{Path: `a\b/`, URL: "../x", Root: "/src/", Sparse: []string{"/t/"}}
	require.NoError(t, e.Validate())
	assert.Equal(t, "a/b", e.Path)
	assert.Equal(t, "src", e.Root)
	assert.Equal(t, []string{"t"}, e.Sparse)

	e = Entry{Path: "a", URL: "../x", Sparse: []string{}}
	err := e.Validate()
	require.Error(t, err)
	assert.Equal(t, ".nipaexternals: external \"a\": sparse= needs at least one prefix", err.Error())

	e = Entry{Path: "a", URL: "../x", Commit: "0"}
	require.Error(t, e.Validate())
	e = Entry{Path: "a", URL: "../x", Commit: strings.Repeat("ab", 32)}
	require.NoError(t, e.Validate())
}

func TestFormat_QuotesSpecials(t *testing.T) {
	assert.Equal(t, `"" "#x" "a=b" "\\"`, strings.Join([]string{quote(""), quote("#x"), quote("a=b"), quote(`\`)}, " "))
	assert.Equal(t, "plain", quote("plain"))
	assert.Equal(t, `"<<<<<<<x"`, quote("<<<<<<<x"))
}
