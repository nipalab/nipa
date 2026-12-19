package localrepo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/client/domain"
)

// writeV1Database is writeV0Database brought to version 1 by the first
// upgrade step alone: what every nipa between the chunk index and the working
// root left on disk.
func writeV1Database(t *testing.T, target string, extraFiles int) map[string][]string {
	t.Helper()
	before := writeV0Database(t, target, extraFiles)
	db, err := openDB(filepath.Join(target, ConfigDir, DBFile))
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	ctx := context.Background()
	conn, err := db.Conn(ctx)
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()
	require.NoError(t, upgradeSteps[0].run(ctx, conn))
	_, err = conn.ExecContext(ctx, "PRAGMA user_version = 1")
	require.NoError(t, err)
	return before
}

func TestUpgrade_V1DatabaseGetsTheWorkingRoot(t *testing.T) {
	notices := captureNotices(t)
	target := t.TempDir()
	before := writeV1Database(t, target, 20)

	lr := NewLocalRepo()
	require.NoError(t, lr.Init(target))
	t.Cleanup(func() { _ = lr.Close() })
	require.Equal(t, schemaVersion, userVersion(t, lr.db))
	require.Equal(t, before, dumpTables(t, lr.db), "every row survives")
	requireChunkIndexConsistent(t, lr)
	require.Equal(t, []string{"Upgrading local repository format to version 2 (working root)..."}, notices())

	root, err := lr.WorkingRoot()
	require.NoError(t, err)
	require.True(t, root.IsIdentity(), "an upgraded clone has no root")

	// Same schema as a fresh clone.
	fresh := NewLocalRepo()
	require.NoError(t, fresh.Init(t.TempDir()))
	t.Cleanup(func() { _ = fresh.Close() })
	require.Equal(t, schemaObjects(t, fresh.db), schemaObjects(t, lr.db))

	// Idempotent.
	require.NoError(t, lr.Close())
	require.NoError(t, lr.Init(target))
	require.Len(t, notices(), 1)
}

func TestUpgrade_V1FailedStepLeavesVersion1(t *testing.T) {
	captureNotices(t)
	target := t.TempDir()
	writeV1Database(t, target, 0)
	real := upgradeSteps[1].run
	upgradeSteps[1].run = func(ctx context.Context, conn *sql.Conn) error {
		require.NoError(t, real(ctx, conn))
		return errors.New("disk on fire")
	}
	lr := NewLocalRepo()
	err := lr.Init(target)
	upgradeSteps[1].run = real
	require.ErrorContains(t, err, "upgrade local repository to version 2 (working root)")

	db, err := openDB(filepath.Join(target, ConfigDir, DBFile))
	require.NoError(t, err)
	require.Equal(t, 1, userVersion(t, db))
	var n int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name = 'working_root'`).Scan(&n))
	require.Zero(t, n, "rolled back")
	require.NoError(t, db.Close())

	require.NoError(t, lr.Init(target))
	t.Cleanup(func() { _ = lr.Close() })
	require.Equal(t, schemaVersion, userVersion(t, lr.db))
}

// An older nipa (version 1) meets a clone this one opened: the version-2
// database is refused, so a re-rooted copy is never read with project paths
// taken for disk paths.
func TestUpgrade_Version1ClientRefusesARerootedClone(t *testing.T) {
	target := t.TempDir()
	lr := NewLocalRepo()
	require.NoError(t, lr.Init(target))
	root, err := domain.NewWorkingRoot("src")
	require.NoError(t, err)
	require.NoError(t, lr.SetWorkingRoot(root))
	require.NoError(t, lr.Close())

	db, err := openDB(filepath.Join(target, ConfigDir, DBFile))
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	require.Equal(t, 2, userVersion(t, db), "a version 1 nipa reads this as newer than it supports")
	var userErr *domain.Error
	require.ErrorAs(t, newerSchemaError(2), &userErr)
	require.Contains(t, userErr.Message, fmt.Sprintf("format version %d", 2))
}

func TestWorkingRoot_RoundTripAndRegistry(t *testing.T) {
	target := t.TempDir()
	lr := NewLocalRepo()
	require.NoError(t, lr.Init(target))
	t.Cleanup(func() { _ = lr.Close() })
	require.True(t, domain.WorkingRootOf(target).IsIdentity())
	got, err := lr.WorkingRoot()
	require.NoError(t, err)
	require.True(t, got.IsIdentity())

	require.NoError(t, lr.SaveConfig(domain.Config{Url: "http://h/o/p", Branch: "main", Root: "ignored"}))
	cfg, err := lr.LoadConfig()
	require.NoError(t, err)
	require.Empty(t, cfg.Root, "the file never carries a root the database does not have")

	src, err := domain.NewWorkingRoot("/src/lib/")
	require.NoError(t, err)
	require.NoError(t, lr.SetWorkingRoot(src))
	require.NoError(t, lr.SetWorkingRoot(src), "setting the same root again is a no-op")
	require.Equal(t, "src/lib", domain.WorkingRootOf(target).Prefix())

	require.NoError(t, lr.SaveConfig(domain.Config{Url: "http://h/o/p", Branch: "main"}))
	data, err := os.ReadFile(filepath.Join(target, ConfigDir, ConfigFile))
	require.NoError(t, err)
	var onDisk map[string]any
	require.NoError(t, json.Unmarshal(data, &onDisk))
	require.Equal(t, "src/lib", onDisk["root"], "config keeps a display copy")

	// A hand-edited config does not change the root: the database wins.
	onDisk["root"] = "other"
	data, err = json.Marshal(onDisk)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(target, ConfigDir, ConfigFile), data, 0o644))
	cfg, err = lr.LoadConfig()
	require.NoError(t, err)
	require.Equal(t, "src/lib", cfg.Root)

	// Without a database the file's copy is all there is.
	cfg, err = NewLocalRepoWithTarget(target).LoadConfig()
	require.NoError(t, err)
	require.Equal(t, "other", cfg.Root)

	other, err := domain.NewWorkingRoot("docs")
	require.NoError(t, err)
	var userErr *domain.Error
	require.ErrorAs(t, lr.SetWorkingRoot(other), &userErr, "the root is fixed")
	require.Contains(t, userErr.Message, `"src/lib/"`)
	require.ErrorAs(t, lr.SetWorkingRoot(domain.WorkingRoot{}), &userErr)

	// Reopening registers the stored root again.
	domain.SetWorkingRoot(target, domain.WorkingRoot{})
	require.NoError(t, lr.Close())
	require.NoError(t, lr.Init(target))
	require.Equal(t, "src/lib", domain.WorkingRootOf(target).Prefix())
}

func TestWorkingRoot_RefusesARootOnATrackedClone(t *testing.T) {
	target := t.TempDir()
	lr := NewLocalRepo()
	require.NoError(t, lr.Init(target))
	t.Cleanup(func() { _ = lr.Close() })
	require.NoError(t, lr.SaveTree(manifestTree(map[string]pushSpec{"x.txt": spec(5)})))
	src, err := domain.NewWorkingRoot("src")
	require.NoError(t, err)
	var userErr *domain.Error
	require.ErrorAs(t, lr.SetWorkingRoot(src), &userErr)
	require.Contains(t, userErr.Message, `"/"`)
}

func TestWorkingRoot_Uninitialized(t *testing.T) {
	lr := NewLocalRepo()
	_, err := lr.WorkingRoot()
	require.Error(t, err)
	require.Error(t, lr.SetWorkingRoot(domain.WorkingRoot{}))
}

func TestWorkingRoot_BadRowFailsTheOpen(t *testing.T) {
	target := t.TempDir()
	lr := NewLocalRepo()
	require.NoError(t, lr.Init(target))
	_, err := lr.db.Exec(`INSERT INTO working_root (id, prefix) VALUES (1, '../escape')`)
	require.NoError(t, err)
	_, err = lr.db.Exec(`INSERT INTO working_root (id, prefix) VALUES (2, 'x')`)
	require.Error(t, err, "one row at most")
	require.NoError(t, lr.Close())
	require.Error(t, lr.Init(target))
	require.Nil(t, lr.db)
}
