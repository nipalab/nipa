package domain

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewWorkingRoot(t *testing.T) {
	tests := []struct {
		in, want string
		err      bool
	}{
		{in: "", want: ""},
		{in: "/", want: ""},
		{in: ".", want: ""},
		{in: "src", want: "src"},
		{in: "/src/", want: "src"},
		{in: "./src/lib", want: "src/lib"},
		{in: `src\lib`, want: "src/lib"},
		{in: "../src", err: true},
		{in: "src/../..", err: true},
		{in: ".nipa", err: true},
		{in: "src/.NIPA/x", err: true},
		{in: "src/a\x00b", err: true},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			wr, err := NewWorkingRoot(tt.in)
			if tt.err {
				require.Error(t, err)
				var ue *Error
				require.ErrorAs(t, err, &ue)
				assert.Equal(t, 400, ue.Code)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, wr.Prefix())
			assert.Equal(t, tt.want == "", wr.IsIdentity())
		})
	}
}

func TestWorkingRoot_ToDisk(t *testing.T) {
	src := mustRoot(t, "src")
	nested := mustRoot(t, "games/core")
	tests := []struct {
		name   string
		wr     WorkingRoot
		server string
		disk   string
		ok     bool
	}{
		{"identity", WorkingRoot{}, "src/a.go", "src/a.go", true},
		{"identity root", WorkingRoot{}, "", "", true},
		{"below", src, "src/solver.cpp", "solver.cpp", true},
		{"deep", src, "src/a/b/c.txt", "a/b/c.txt", true},
		{"root itself", src, "src", "", true},
		{"sibling sharing a prefix", src, "srcx/a.go", "", false},
		{"sibling", src, "docs/readme.md", "", false},
		{"project root", src, "", "", false},
		{"above a nested root", nested, "games", "", false},
		{"nested", nested, "games/core/x.bin", "x.bin", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			disk, ok := tt.wr.ToDisk(tt.server)
			assert.Equal(t, tt.ok, ok)
			assert.Equal(t, tt.disk, disk)
		})
	}
}

func TestWorkingRoot_ToServerAndRoundTrip(t *testing.T) {
	src := mustRoot(t, "src")
	assert.Equal(t, "src", src.ToServer(""))
	assert.Equal(t, "src", src.ToServer("."))
	assert.Equal(t, "src/a/b.go", src.ToServer("a/b.go"))
	assert.Equal(t, "a/b.go", WorkingRoot{}.ToServer("a/b.go"))

	for _, disk := range []string{"a.go", "dir/b.bin", ""} {
		back, ok := src.ToDisk(src.ToServer(disk))
		require.True(t, ok)
		assert.Equal(t, disk, back)
	}

	assert.Equal(t, []string{"src/a", "src/b"}, src.ToServerAll([]string{"a", "b"}))
	assert.Nil(t, src.ToServerAll(nil))
	in := []string{"a"}
	assert.Equal(t, in, WorkingRoot{}.ToServerAll(in))
}

func TestWorkingRoot_DiskOrServer(t *testing.T) {
	src := mustRoot(t, "src")
	assert.Equal(t, "a.go", src.DiskOrServer("src/a.go"))
	assert.Equal(t, "/docs/a.md", src.DiskOrServer("docs/a.md"))
	assert.Equal(t, "docs/a.md", WorkingRoot{}.DiskOrServer("docs/a.md"))
}

func TestWorkingRoot_Sparse(t *testing.T) {
	src := mustRoot(t, "src")
	assert.Equal(t, []string{"src"}, src.SparseToServer(nil))
	assert.Equal(t, []string{"src/lib", "src/tools"}, src.SparseToServer([]string{"lib", "tools"}))
	assert.Equal(t, []string{"lib"}, WorkingRoot{}.SparseToServer([]string{"lib"}))
	assert.Nil(t, WorkingRoot{}.SparseToServer(nil))

	assert.Nil(t, src.SparseToDisk([]string{"src"}))
	assert.Equal(t, []string{"lib", "tools"}, src.SparseToDisk([]string{"src/lib", "src/tools"}))
	assert.Equal(t, []string{"lib"}, src.SparseToDisk([]string{"docs", "src/lib"}), "prefixes outside the root are dropped")
	assert.Equal(t, []string{"docs"}, WorkingRoot{}.SparseToDisk([]string{"docs"}))
}

func TestWorkingRoot_Registry(t *testing.T) {
	dir := t.TempDir()
	src := mustRoot(t, "src")
	assert.True(t, WorkingRootOf(dir).IsIdentity())

	SetWorkingRoot(dir+string(filepath.Separator), src)
	t.Cleanup(func() { SetWorkingRoot(dir, WorkingRoot{}) })
	assert.Equal(t, "src", WorkingRootOf(dir).Prefix(), "keys are cleaned")
	assert.Equal(t, "src", WorkingRootOf(filepath.Join(dir, "x", "..")).Prefix())
	assert.True(t, WorkingRootOf(t.TempDir()).IsIdentity(), "other folders keep the identity")

	// A relative folder resolves against the working directory.
	wd, err := os.Getwd()
	require.NoError(t, err)
	rel, err := filepath.Rel(wd, dir)
	if err == nil {
		assert.Equal(t, "src", WorkingRootOf(rel).Prefix())
	}

	SetWorkingRoot(dir, WorkingRoot{})
	assert.True(t, WorkingRootOf(dir).IsIdentity(), "the identity forgets the entry")
}

func TestWorkingRoot_RegistryRelativeKey(t *testing.T) {
	wd, err := os.Getwd()
	require.NoError(t, err)
	src := mustRoot(t, "lib")
	SetWorkingRoot("rel-clone", src)
	t.Cleanup(func() { SetWorkingRoot("rel-clone", WorkingRoot{}) })
	assert.Equal(t, "lib", WorkingRootOf("rel-clone").Prefix())
	assert.Equal(t, "lib", WorkingRootOf(filepath.Join(wd, "rel-clone")).Prefix(), "registered relative, asked absolute")
}

func mustRoot(t *testing.T, prefix string) WorkingRoot {
	t.Helper()
	wr, err := NewWorkingRoot(prefix)
	require.NoError(t, err)
	return wr
}
