package sqlite

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/repository/dbtx"
	sqlcSqlite "github.com/nipalab/nipa/internal/repository/sqlc/sqlite"
	"github.com/nipalab/nipa/internal/repository/treecache"
	"github.com/nipalab/nipa/internal/usecase"
)

// TestTreeListing_ExternalsCost pins what the web tree's externals add to a
// directory listing (docs/EXTERNALS.md 4.9.2), cold and with the tree cache:
// for a tree without .nipaexternals, the statements of TreeAt exactly (a
// sub-directory listing reads the root listing it walks through anyway);
// with the file, its one chunk list read for a sub-directory (the root
// listing already carries it), and nothing more once its content was parsed.
func TestTreeListing_ExternalsCost(t *testing.T) {
	for _, cached := range []bool{false, true} {
		f := newPathHistoryFixture(t)
		if cached {
			f.withTreeCache(treecache.New(64 << 20))
		}
		chunks := &fixtureChunks{}
		f.push.WithContentReader(chunks)
		f.commit(map[string]string{"a/b/leaf/f.txt": "seed", "README": "readme"})

		reads := &statementLog{DBTX: dbtx.New(f.pushes.db)}
		repo := newBranchRepository(f.pushes.db, sqlcSqlite.New(reads)).WithTreeCache(f.cache)
		uc := usecase.NewBranchWithChunks(allowAllPermissions{}, repo, newTestNode(t), chunks)
		origin := usecase.ExternalsOrigin{Org: "default", Project: "default"}
		listing := func(path string) ([]string, *usecase.TreeListing) {
			reads.names = nil
			got, err := uc.TreeListing(f.ctx, 1, "main", path, false, origin)
			require.NoError(t, err)
			return reads.names, got
		}
		plain := func(path string) []string {
			reads.names = nil
			_, err := uc.TreeAt(f.ctx, 1, "main", path)
			require.NoError(t, err)
			return reads.names
		}

		for _, path := range []string{"", "a", "a/b"} {
			plain(path) // fills the tree cache, if any, for both reads below
			want := plain(path)
			got, _ := listing(path)
			require.Equal(t, want, got, "cached=%v path %q: no statement for a tree without the file", cached, path)
		}

		decl := "a/ext ../engine commit=4fz1k9q2ab\n"
		chunks.add(decl)
		f.commit(map[string]string{".nipaexternals": decl})
		chunks.gets = 0
		plain("a")
		want := plain("a")
		got, l := listing("a")
		require.Len(t, l.Externals, 1)
		require.Equal(t, "a/ext", l.Externals[0].Path)
		require.ElementsMatch(t, append(want, "ContentChunkListByContents"), got, "cached=%v: the file's chunk list", cached)
		require.Equal(t, 1, chunks.gets)
		got, _ = listing("a")
		require.Equal(t, want, got, "a parsed content is not read again")
		require.Equal(t, 1, chunks.gets)
		plain("")
		want = plain("")
		got, l = listing("")
		require.Equal(t, want, got, "the root listing carries the file and its chunk list")
		require.Empty(t, l.Externals)
	}
}
