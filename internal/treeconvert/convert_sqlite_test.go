package treeconvert_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/chunker"
	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/repository/sqlite"
	"github.com/nipalab/nipa/internal/repository/treestore"
	"github.com/nipalab/nipa/internal/snow"
	"github.com/nipalab/nipa/internal/treeconvert"
	"github.com/nipalab/nipa/internal/treehash"
	"github.com/nipalab/nipa/internal/usecase"
)

var nodeCounter atomic.Int64

type allowAll struct{}

func (allowAll) HasProjectAccess(context.Context, snow.ID, domain.Permission) bool { return true }
func (allowAll) HasPathAccess(context.Context, snow.ID, string, domain.Permission) bool {
	return true
}
func (allowAll) CompileFilter(context.Context, snow.ID, domain.Permission) (*usecase.PathFilter, error) {
	return usecase.AllowAllFilter(), nil
}
func (allowAll) AdminHasProject(context.Context, snow.ID) bool { return true }

// file is a pushed file: its chunk contents and attributes.
type file struct {
	chunks   []string
	mode     int
	binary   bool
	encoding string
}

func txt(content string) file { return file{chunks: []string{content}} }

// history pushes commits through the push usecase onto a given layout.
type history struct {
	t     *testing.T
	d     *oldLayoutDB
	push  *usecase.Push
	heads map[string]string
}

func newHistory(t *testing.T, d *oldLayoutDB, legacy bool) *history {
	node, err := snow.NewNode(nodeCounter.Add(1) % 256)
	require.NoError(t, err)
	var push *usecase.Push
	if legacy {
		push = usecase.NewPush(allowAll{}, newLegacyBranchRepository(d.db), legacyPushRepository{db: d.db}, node)
	} else {
		push = usecase.NewPush(allowAll{}, sqlite.NewBranchRepository(d.db), sqlite.NewPushRepository(d.db), node)
	}
	return &history{t: t, d: d, push: push, heads: map[string]string{}}
}

// project creates a project with a main branch.
func (h *history) project(id int64, slug string) snow.ID {
	h.d.exec(h.t, `INSERT INTO projects (id, org_id, slug, name) VALUES (?, 1, ?, ?)`, id, slug, slug)
	h.d.exec(h.t, `INSERT INTO branches (id, project_id, name, key, is_default) VALUES (?, ?, 'main', 'main', TRUE)`, id, id)
	return snow.ID(id)
}

func (h *history) commit(project snow.ID, files map[string]file, removed ...string) {
	h.t.Helper()
	ctx := domain.ContextWithClaim(context.Background(), domain.Claims{UserID: 1, IsSuperAdmin: true})
	var pushed []*domain.PushFile
	for path, f := range files {
		var hashes []domain.Hash
		var size int64
		for _, c := range f.chunks {
			sum := chunker.Sum([]byte(c))
			hashes = append(hashes, sum)
			size += int64(len(c))
			_, err := h.d.db.ExecContext(ctx, `INSERT INTO chunks (project_id, hash, size_bytes) VALUES (?, ?, ?) ON CONFLICT (project_id, hash) DO NOTHING`,
				project.Int64(), sum.Bytes(), len(c))
			require.NoError(h.t, err)
		}
		mode := f.mode
		if mode == 0 {
			mode = 0o644
		}
		pushed = append(pushed, &domain.PushFile{Path: path, Mode: mode, SizeBytes: size, IsBinary: f.binary,
			Encoding: f.encoding, FileHash: treehash.FileHash(hashes), ChunkHashes: hashes})
	}
	key := project.Base36()
	res, err := h.push.Push(ctx, project, "main", "", fmt.Sprintf("change %d", nodeCounter.Add(1)), pushed, removed, "", h.heads[key])
	require.NoError(h.t, err)
	h.heads[key] = res.CommitID.Base36()
}

// seedOldHistory builds, on the old layout, two projects with history:
// nested and deep directories, kept siblings, modes, binary and encoding
// attributes, one content under two names, an emptied tree, a directory
// whose content project B shares with project A (B's kept rows resolve to
// A's older rows, which differ from B's in what the hash does not cover), a
// dangling reference and a legacy-format (mode-less) tree hash.
func seedOldHistory(t *testing.T, d *oldLayoutDB) (a, b snow.ID) {
	t.Helper()
	h := newHistory(t, d, true)
	a = h.project(101, "game-a")
	b = h.project(102, "game-b")

	h.commit(a, map[string]file{
		"README.md":                 txt("readme"),
		"bin/run.sh":                {chunks: []string{"#!/bin/sh"}, mode: 0o755},
		"assets/tex/hero.png":       {chunks: []string{"hero 0", "hero 1", "hero 0"}, binary: true},
		"assets/tex/hero-copy.png":  {chunks: []string{"hero 0", "hero 1", "hero 0"}, binary: true},
		"assets/data/level.json":    {chunks: []string{"level"}, encoding: "zstd"},
		"shared/lib/util.go":        txt("util"),
		"deep/a/b/c/d/e/f/g/h/i.go": txt("deep"),
		"empty.txt":                 {},
	})
	h.commit(a, map[string]file{"assets/data/level.json": {chunks: []string{"level 2"}, encoding: "zstd"}})
	h.commit(a, map[string]file{"src/main.go": txt("main")}, "README.md")
	h.commit(a, map[string]file{"deep/a/b/c/d/e/f/g/h/j.go": txt("deep 2")})

	// B holds a shared/ identical to A's (same names, modes and file hashes)
	// but stores other uncovered attributes: B's reads resolve to A's rows.
	h.commit(b, map[string]file{
		"shared/lib/util.go": {chunks: []string{"util"}, mode: 0, binary: true, encoding: "zstd"},
		"other.txt":          txt("b only"),
	})
	h.commit(b, map[string]file{"other.txt": txt("b changed")})
	// Then B removes everything: an empty root.
	h.commit(b, nil, "shared/lib/util.go", "other.txt")
	h.commit(b, map[string]file{"back.txt": txt("back")})

	// A commit of A whose root keeps a directory whose hash no content node
	// carries (a dangling reference read as an empty directory) and a
	// directory holding an executable whose stored hash is legacy (mode-less):
	// raw rows, as an older server could have left them.
	exe := chunker.Sum([]byte("tool"))
	d.exec(t, `INSERT INTO chunks (project_id, hash, size_bytes) VALUES (?, ?, 4) ON CONFLICT DO NOTHING`, a.Int64(), exe.Bytes())
	fileHash := treehash.FileHash([]domain.Hash{exe})
	legacyHash := treehash.TreeHash([]treehash.FileEntry{{Name: "tool", Mode: 0o644, Hash: fileHash}}, nil)
	require.NotEqual(t, legacyHash, treehash.TreeHash([]treehash.FileEntry{{Name: "tool", Mode: 0o755, Hash: fileHash}}, nil))
	var root, tools, fileID, commitParent int64
	require.NoError(t, d.db.QueryRow(`INSERT INTO tree_nodes (hash, name, mode) VALUES (?, 'root', 292) RETURNING id`, domain.Hash{0xaa}.Bytes()).Scan(&root))
	require.NoError(t, d.db.QueryRow(`INSERT INTO tree_nodes (hash, name, mode, parent_tree_id) VALUES (?, 'tools', 292, ?) RETURNING id`, legacyHash.Bytes(), root).Scan(&tools))
	require.NoError(t, d.db.QueryRow(`INSERT INTO files (name, mode, tree_id, hash, size_bytes) VALUES ('tool', 493, ?, ?, 4) RETURNING id`, tools, fileHash.Bytes()).Scan(&fileID))
	d.exec(t, `INSERT INTO file_chunks (file_id, chunk_id, chunk_index) SELECT ?, id, 0 FROM chunks WHERE project_id = ? AND hash = ?`, fileID, a.Int64(), exe.Bytes())
	d.exec(t, `INSERT INTO tree_nodes (hash, name, mode, parent_tree_id) VALUES (?, 'ghost', 292, ?)`, domain.Hash{0xbb}.Bytes(), root)
	require.NoError(t, d.db.QueryRow(`SELECT commit_id FROM branches WHERE id = ?`, a.Int64()).Scan(&commitParent))
	d.exec(t, `INSERT INTO commits (id, hash, project_id, tree_id, parent_1_id, user_id, message) VALUES (999001, ?, ?, ?, ?, 1, 'raw')`,
		domain.Hash{0xcc}.Bytes(), a.Int64(), root, commitParent)
	d.exec(t, `UPDATE branches SET commit_id = 999001 WHERE id = ?`, a.Int64())
	return a, b
}

func convert(t *testing.T, d *oldLayoutDB, opts treeconvert.Options) error {
	t.Helper()
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return sqlite.ConvertTrees(context.Background(), d.db, opts)
}

func requireVerified(t *testing.T, d *oldLayoutDB) treeconvert.VerifyReport {
	t.Helper()
	report, err := sqlite.VerifyTrees(context.Background(), d.db)
	require.NoError(t, err)
	require.True(t, report.OK(), "mismatches: %v", report.Details)
	return report
}

func done(t *testing.T, d *oldLayoutDB) bool {
	t.Helper()
	ok, err := sqlite.TreeConversionDone(context.Background(), d.db)
	require.NoError(t, err)
	return ok
}

// treeState is what the conversion stored, to compare runs.
func treeState(t *testing.T, d *oldLayoutDB) [5]int {
	return [5]int{
		d.count(t, `SELECT count(*) FROM trees`),
		d.count(t, `SELECT count(*) FROM file_contents`),
		d.count(t, `SELECT count(*) FROM content_chunks`),
		d.count(t, `SELECT count(*) FROM tree_conversion_projects`),
		d.count(t, `SELECT count(*) FROM tree_conversion_commits`),
	}
}

func commitTree(t *testing.T, d *oldLayoutDB, project snow.ID) int64 {
	t.Helper()
	return int64(d.count(t, `SELECT c.tree_id FROM branches br JOIN commits c ON c.id = br.commit_id WHERE br.id = ?`, project.Int64()))
}

func TestConvert_ReproducesTheOldReads(t *testing.T) {
	d := newOldLayoutDB(t)
	a, b := seedOldHistory(t, d)
	oldNodes := d.count(t, `SELECT count(*) FROM tree_nodes`)
	oldFiles := d.count(t, `SELECT count(*) FROM files`)
	oldLinks := d.count(t, `SELECT count(*) FROM file_chunks`)
	d.upgrade(t)
	require.False(t, done(t, d), "a database with commits waits for the conversion")

	require.NoError(t, convert(t, d, treeconvert.Options{}))
	require.True(t, done(t, d))

	report := requireVerified(t, d)
	require.Equal(t, 3, report.Projects, "the default project and both games")
	require.Equal(t, 9, report.Commits)
	require.Positive(t, report.Files)
	// The raw root (a made-up hash), its legacy-format tools/ and its
	// dangling ghost/ (now the empty tree).
	require.Equal(t, 3, report.Rehashed)
	require.Equal(t, oldNodes, d.count(t, `SELECT count(*) FROM tree_nodes`), "the old tables are frozen, not emptied")
	require.Equal(t, oldFiles, d.count(t, `SELECT count(*) FROM files`))
	require.Equal(t, oldLinks, d.count(t, `SELECT count(*) FROM file_chunks`))

	// Every commit points at a tree of its own project.
	require.Zero(t, d.count(t, `SELECT count(*) FROM commits c JOIN trees t ON t.id = c.tree_id WHERE t.project_id <> c.project_id`))
	require.Zero(t, d.count(t, `SELECT count(*) FROM commits c WHERE NOT EXISTS (SELECT 1 FROM trees t WHERE t.id = c.tree_id)`))
	// Every content lists chunk rows of its own project.
	require.Zero(t, d.count(t, `SELECT count(*) FROM content_chunks cc JOIN file_contents f ON f.id = cc.content_id
		JOIN chunks c ON c.id = cc.chunk_id WHERE c.project_id <> f.project_id`))

	ctx := context.Background()
	repo := sqlite.NewBranchRepository(d.db)
	// B's shared/ reads A's attributes, as before, but is B's own row.
	bShared := int64(d.count(t, `SELECT c.tree_id FROM commits c WHERE c.project_id = ? ORDER BY c.id LIMIT 1`, b.Int64()))
	shared, err := repo.GetTreeChildByName(ctx, bShared, "shared")
	require.NoError(t, err)
	lib, err := repo.GetTreeChildByName(ctx, shared.ID, "lib")
	require.NoError(t, err)
	files, err := repo.ListFilesByTree(ctx, lib.ID)
	require.NoError(t, err)
	require.Len(t, files, 1)
	require.False(t, files[0].IsBinary, "A's attributes, as the old reads returned them")
	require.Equal(t, "raw", files[0].Encoding)
	require.Equal(t, b.Int64(), int64(d.count(t, `SELECT project_id FROM trees WHERE id = ?`, lib.ID)))

	// One content under two names: each name its own File and chunk slice.
	aFirst := int64(d.count(t, `SELECT c.tree_id FROM commits c WHERE c.project_id = ? AND c.id <> 999001 ORDER BY c.id LIMIT 1`, a.Int64()))
	assets, err := repo.GetTreeChildByName(ctx, aFirst, "assets")
	require.NoError(t, err)
	tex, err := repo.GetTreeChildByName(ctx, assets.ID, "tex")
	require.NoError(t, err)
	texFiles, err := repo.ListFilesByTree(ctx, tex.ID)
	require.NoError(t, err)
	require.Len(t, texFiles, 2)
	require.Equal(t, texFiles[0].ID, texFiles[1].ID, "one content")
	require.Len(t, texFiles[0].Chunks, 3)
	texFiles[0].Chunks[0].SizeBytes = -1
	require.NotEqual(t, int64(-1), texFiles[1].Chunks[0].SizeBytes, "the names do not share a chunk slice")

	aRoot := commitTree(t, d, a)
	// B's emptied commit has the project's empty tree as its root.
	require.Equal(t, 1, d.count(t, `SELECT count(*) FROM trees WHERE project_id = ? AND hash = ?`, b.Int64(), treestore.EmptyTreeHash.Bytes()))
	// A's raw commit: the dangling ghost/ reads as an empty directory, tools/
	// carries its recomputed hash.
	ghost, err := repo.GetTreeChildByName(ctx, aRoot, "ghost")
	require.NoError(t, err)
	require.Equal(t, treestore.EmptyTreeHash, ghost.Hash)
	tools, err := repo.GetTreeChildByName(ctx, aRoot, "tools")
	require.NoError(t, err)
	exe := treehash.FileHash([]domain.Hash{chunker.Sum([]byte("tool"))})
	require.Equal(t, treehash.TreeHash([]treehash.FileEntry{{Name: "tool", Mode: 0o755, Hash: exe}}, nil), tools.Hash)

	// A push after the conversion builds on the converted trees.
	h := newHistory(t, d, false)
	h.heads[a.Base36()] = snow.ID(999001).Base36()
	h.commit(a, map[string]file{"deep/a/b/c/d/e/f/g/h/k.go": txt("deep 3")})
	newRoot := commitTree(t, d, a)
	deep, err := repo.GetTreeChildByName(ctx, newRoot, "deep")
	require.NoError(t, err)
	require.NotEqual(t, ghost.ID, deep.ID)
	keptTools, err := repo.GetTreeChildByName(ctx, newRoot, "tools")
	require.NoError(t, err)
	require.Equal(t, tools.ID, keptTools.ID, "the kept tools/ is the converted row")
	_, err = repo.GetTreeChildByName(ctx, newRoot, "ghost")
	require.True(t, domain.IsErrorNotFound(err), "a push keeps no empty directory, as before")

	// A second run is a no-op, and verifying again still holds (the new
	// commit has no old root and is not compared).
	before := treeState(t, d)
	require.NoError(t, convert(t, d, treeconvert.Options{}))
	require.Equal(t, before, treeState(t, d))
	requireVerified(t, d)
}

// TestConvert_ResumesAfterACrash interrupts the conversion after a batch
// (before its project is marked) and again between projects; the next run
// finishes with exactly what an uninterrupted run stores.
func TestConvert_ResumesAfterACrash(t *testing.T) {
	reference := newOldLayoutDB(t)
	seedOldHistory(t, reference)
	reference.upgrade(t)
	require.NoError(t, convert(t, reference, treeconvert.Options{DirBatch: 2}))
	want := treeState(t, reference)

	d := newOldLayoutDB(t)
	_, b := seedOldHistory(t, d)
	d.upgrade(t)
	crash := errors.New("simulated crash")
	err := convert(t, d, treeconvert.Options{DirBatch: 2, AfterBatch: func(projectID int64, batch int) error {
		if batch == 3 {
			return crash
		}
		return nil
	}})
	require.ErrorIs(t, err, crash)
	require.Positive(t, d.count(t, `SELECT count(*) FROM trees`), "batches before the crash are stored")
	require.Zero(t, d.count(t, `SELECT count(*) FROM tree_conversion_projects WHERE project_id <> 1`), "no game is marked")
	require.Zero(t, d.count(t, `SELECT count(*) FROM tree_conversion_commits`))
	require.False(t, done(t, d))

	err = convert(t, d, treeconvert.Options{DirBatch: 2, AfterBatch: func(projectID int64, batch int) error {
		if projectID == b.Int64() {
			return crash
		}
		return nil
	}})
	require.ErrorIs(t, err, crash)
	require.Equal(t, 2, d.count(t, `SELECT count(*) FROM tree_conversion_projects`), "the default project and A are converted")

	require.NoError(t, convert(t, d, treeconvert.Options{DirBatch: 2}))
	require.Equal(t, want, treeState(t, d))
	requireVerified(t, d)
}

// TestConvert_RefusesAChunkTheProjectDoesNotHold: a file whose chunk only
// another project holds cannot be stored under its project.
func TestConvert_RefusesAChunkTheProjectDoesNotHold(t *testing.T) {
	d := newOldLayoutDB(t)
	a, _ := seedOldHistory(t, d)
	h := newHistory(t, d, true)
	c := h.project(103, "game-c")
	h.commit(c, map[string]file{"x.txt": txt("c only")})
	d.exec(t, `UPDATE chunks SET project_id = ? WHERE project_id = ? AND hash = ?`, a.Int64(), c.Int64(), chunker.Sum([]byte("c only")).Bytes())
	d.upgrade(t)
	err := convert(t, d, treeconvert.Options{})
	require.ErrorContains(t, err, "project 103")
	require.ErrorContains(t, err, chunker.Sum([]byte("c only")).String())
	require.False(t, done(t, d))
}

// TestConvert_RefusesBrokenOldRows: a commit whose root row is gone, a chunk
// link whose chunk row is gone and a gap in a chunk list each fail the
// conversion instead of storing a different tree.
func TestConvert_RefusesBrokenOldRows(t *testing.T) {
	for name, tc := range map[string]struct {
		breakRows string
		want      string
	}{
		"missing root":  {`UPDATE commits SET tree_id = 987654 WHERE id = 999001`, "root tree node 987654 does not exist"},
		"missing chunk": {`UPDATE file_chunks SET chunk_id = 987654 WHERE file_id = (SELECT id FROM files WHERE name = 'tool')`, "has no chunk row"},
		"chunk gap":     {`UPDATE file_chunks SET chunk_index = 5 WHERE file_id = (SELECT id FROM files WHERE name = 'tool')`, "gap in its chunk list"},
	} {
		t.Run(name, func(t *testing.T) {
			d := newOldLayoutDB(t)
			seedOldHistory(t, d)
			d.exec(t, tc.breakRows)
			d.upgrade(t)
			require.ErrorContains(t, convert(t, d, treeconvert.Options{}), tc.want)
			require.False(t, done(t, d))
		})
	}
}

// TestConvert_NewDatabaseNeedsNothing: without commits the migration itself
// finishes the conversion.
func TestConvert_NewDatabaseNeedsNothing(t *testing.T) {
	d := newOldLayoutDB(t)
	d.upgrade(t)
	require.True(t, done(t, d))
	require.NoError(t, convert(t, d, treeconvert.Options{}))
	require.Zero(t, d.count(t, `SELECT count(*) FROM tree_conversion_projects`))
}

// TestMigrateUp_ConvertsAfterTheSchema: sqlite.MigrateUp (nipad startup and
// cmd/migrate up) migrates an old-layout database and converts it.
func TestMigrateUp_ConvertsAfterTheSchema(t *testing.T) {
	d := newOldLayoutDB(t)
	seedOldHistory(t, d)
	require.NoError(t, sqlite.MigrateUp(context.Background(), d.db, treeconvert.Options{}))
	require.True(t, done(t, d))
	requireVerified(t, d)
}

// TestMigrateDown_RestoresTheOldRoots: the down migration moves converted
// commits back onto their tree_nodes roots, and refuses once a commit exists
// only on the new tables.
func TestMigrateDown_RestoresTheOldRoots(t *testing.T) {
	d := newOldLayoutDB(t)
	seedOldHistory(t, d)
	before := d.count(t, `SELECT sum(tree_id) FROM commits`)
	d.upgrade(t)
	require.NoError(t, convert(t, d, treeconvert.Options{}))
	require.NotEqual(t, before, d.count(t, `SELECT sum(tree_id) FROM commits`))
	require.NoError(t, d.migrate.Migrate(oldLayoutVersion))
	require.Equal(t, before, d.count(t, `SELECT sum(tree_id) FROM commits`))
	require.Zero(t, d.count(t, `SELECT count(*) FROM sqlite_master WHERE name IN ('trees', 'file_contents', 'content_chunks', 'tree_conversion')`))

	// Up again: the old reads still hold, the conversion runs again.
	d.upgrade(t)
	require.False(t, done(t, d))
	require.NoError(t, convert(t, d, treeconvert.Options{}))
	requireVerified(t, d)

	h := newHistory(t, d, false)
	head := d.count(t, `SELECT commit_id FROM branches WHERE id = 102`)
	h.heads[snow.ID(102).Base36()] = snow.ID(head).Base36()
	h.commit(snow.ID(102), map[string]file{"new.txt": txt("new")})
	err := d.migrate.Migrate(oldLayoutVersion)
	require.ErrorContains(t, err, "cannot_be_moved_back")
}

// TestMigrateDown_BeforeTheConversion: a database migrated but not converted
// goes back without touching its commits.
func TestMigrateDown_BeforeTheConversion(t *testing.T) {
	d := newOldLayoutDB(t)
	seedOldHistory(t, d)
	before := d.count(t, `SELECT sum(tree_id) FROM commits`)
	d.upgrade(t)
	require.NoError(t, d.migrate.Migrate(oldLayoutVersion))
	require.Equal(t, before, d.count(t, `SELECT sum(tree_id) FROM commits`))
}

// TestVerify_ReportsDifferences: the verifier notices old rows and listings
// that do not match.
func TestVerify_ReportsDifferences(t *testing.T) {
	d := newOldLayoutDB(t)
	seedOldHistory(t, d)
	d.upgrade(t)
	require.NoError(t, convert(t, d, treeconvert.Options{}))
	d.exec(t, `UPDATE files SET size_bytes = size_bytes + 1 WHERE name = 'util.go'`)
	d.exec(t, `UPDATE files SET encoding = 'other' WHERE name = 'level.json'`)
	d.exec(t, `UPDATE files SET is_binary = NOT is_binary WHERE name = 'i.go'`)
	d.exec(t, `UPDATE files SET mode = 384 WHERE name = 'j.go'`)
	d.exec(t, `UPDATE files SET hash = x'00' WHERE name = 'empty.txt'`)
	d.exec(t, `UPDATE files SET name = 'renamed.go' WHERE name = 'main.go'`)
	d.exec(t, `UPDATE tree_nodes SET mode = 511 WHERE name = 'lib'`)
	d.exec(t, `UPDATE tree_nodes SET name = 'moved' WHERE name = 'bin'`)
	d.exec(t, `DELETE FROM file_chunks WHERE chunk_index = 2`)
	d.exec(t, `UPDATE file_chunks SET chunk_id = (SELECT id FROM chunks WHERE project_id = 101 AND hash = ?)
		WHERE file_id IN (SELECT id FROM files WHERE name = 'README.md')`, chunker.Sum([]byte("util")).Bytes())
	report, err := sqlite.VerifyTrees(context.Background(), d.db)
	require.NoError(t, err)
	require.False(t, report.OK())
	joined := strings.Join(report.Details, "\n")
	for _, want := range []string{"size", "encoding", "binary", "mode 600 before", "hash 00 before",
		"renamed.go: file is gone", "mode 777 before", "moved/: folder is gone", "2 chunks before, 3 now", "README.md: chunk 0 is"} {
		require.Contains(t, joined, want)
	}

	d.exec(t, `UPDATE trees SET hash = x'00' WHERE id = (SELECT tree_id FROM commits WHERE id = 999001)`)
	report, err = sqlite.VerifyTrees(context.Background(), d.db, 101)
	require.NoError(t, err)
	require.Contains(t, strings.Join(report.Details, "\n"), "lists content hashing to")

	_, err = sqlite.VerifyTrees(context.Background(), d.db, 101, 4242)
	require.NoError(t, err, "a project without converted commits has nothing to compare")
	d.exec(t, `DELETE FROM tree_nodes WHERE id = (SELECT old_tree_id FROM tree_conversion_commits WHERE commit_id = 999001)`)
	_, err = sqlite.VerifyTrees(context.Background(), d.db, 101)
	require.ErrorContains(t, err, "old root")
}

// TestConvert_ManyCommitsShareDirectories: the conversion work follows the
// distinct directories, not the commits: a hundred commits that each change
// one file convert into one new root and one new leaf per commit.
func TestConvert_ManyCommitsShareDirectories(t *testing.T) {
	d := newOldLayoutDB(t)
	h := newHistory(t, d, true)
	p := h.project(201, "many")
	h.commit(p, map[string]file{"keep/a.txt": txt("a"), "keep/sub/b.txt": txt("b"), "hot/x.txt": txt("x0")})
	const pushes = 100
	for i := 1; i <= pushes; i++ {
		h.commit(p, map[string]file{"hot/x.txt": txt(fmt.Sprintf("x%d", i))})
	}
	d.upgrade(t)
	var stats []string
	require.NoError(t, convert(t, d, treeconvert.Options{AfterBatch: func(projectID int64, batch int) error {
		stats = append(stats, fmt.Sprint(projectID, batch))
		return nil
	}}))
	// root and hot/ per commit, plus keep/ and keep/sub/ once.
	require.Equal(t, 2*(pushes+1)+2, d.count(t, `SELECT count(*) FROM trees WHERE project_id = ?`, p.Int64()))
	require.Equal(t, pushes+3, d.count(t, `SELECT count(*) FROM file_contents WHERE project_id = ?`, p.Int64()))
	require.NotEmpty(t, stats)
	report := requireVerified(t, d)
	require.Equal(t, pushes+1, report.Commits)
}

// TestConvert_JSONPayloadHelper keeps mustJSON honest (used by fixtures that
// pass JSON arguments).
func TestConvert_JSONPayloadHelper(t *testing.T) {
	require.Equal(t, `[1,"a"]`, mustJSON(t, []any{1, "a"}))
}
