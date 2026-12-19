package suite_test

import (
	"context"
	"database/sql"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	_ "modernc.org/sqlite"
)

// downgradeToV0 turns the local database of a clone into the pre-versioning
// format (local schema version 0: files keyed by path, no chunk index, no
// user_version), what every nipa before the format version wrote.
func downgradeToV0(dir string) {
	GinkgoHelper()
	db, err := sql.Open("sqlite", filepath.Join(dir, ".nipa", "nipa.db")+"?_pragma=foreign_keys(ON)")
	Expect(err).NotTo(HaveOccurred())
	defer func() { _ = db.Close() }()
	ctx := context.Background()
	conn, err := db.Conn(ctx)
	Expect(err).NotTo(HaveOccurred())
	defer func() { _ = conn.Close() }()
	for _, stmt := range []string{
		`BEGIN IMMEDIATE`,
		`DROP TABLE working_root`,
		`DROP TRIGGER file_chunks_after_insert`,
		`DROP TRIGGER file_chunks_after_update`,
		`DROP TRIGGER file_chunks_after_delete`,
		`DROP TABLE file_chunks`,
		`ALTER TABLE files RENAME TO files_v1`,
		`DROP INDEX idx_files_tree`,
		`CREATE TABLE files (
    path TEXT PRIMARY KEY,
    tree_path TEXT NOT NULL REFERENCES tree_nodes(path) ON DELETE CASCADE,
    hash BLOB NOT NULL,
    size_bytes INTEGER NOT NULL,
    mode INTEGER NOT NULL DEFAULT 444,
    is_binary BOOLEAN NOT NULL DEFAULT FALSE,
    encoding TEXT NOT NULL DEFAULT 'raw',
    chunks BLOB NOT NULL DEFAULT X''
)`,
		`INSERT INTO files SELECT path, tree_path, hash, size_bytes, mode, is_binary, encoding, chunks FROM files_v1`,
		`DROP TABLE files_v1`,
		`CREATE INDEX idx_files_tree ON files(tree_path)`,
		`PRAGMA user_version = 0`,
		`COMMIT`,
	} {
		_, err := conn.ExecContext(ctx, stmt)
		Expect(err).NotTo(HaveOccurred(), stmt)
	}
}

func localFormat(dir string) (version int, indexed bool) {
	GinkgoHelper()
	db, err := sql.Open("sqlite", filepath.Join(dir, ".nipa", "nipa.db"))
	Expect(err).NotTo(HaveOccurred())
	defer func() { _ = db.Close() }()
	Expect(db.QueryRow(`PRAGMA user_version`).Scan(&version)).To(Succeed())
	var n int
	Expect(db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name = 'file_chunks'`).Scan(&n)).To(Succeed())
	return version, n == 1
}

var _ = Describe("local repository format upgrade", func() {
	It("upgrades a clone written in the old format in place on the next command", func() {
		project := newProject("local-upgrade")
		seedRepo(orgSlug, project, map[string][]byte{
			"a.txt":     []byte("alpha\n"),
			"dir/b.txt": []byte("beta\n"),
			"same.txt":  []byte("alpha\n"),
		}, "seed")
		dir := cloneRepo(workspace(), repoURLFor(orgSlug, project), "work")
		version, indexed := localFormat(dir)
		Expect(version).To(Equal(2))
		Expect(indexed).To(BeTrue())

		downgradeToV0(dir)
		version, indexed = localFormat(dir)
		Expect(version).To(Equal(0))
		Expect(indexed).To(BeFalse())

		// A read-only command upgrades too, and says so on stderr.
		res := runNipa(dir, "status")
		Expect(res.ExitCode).To(Equal(0), res.Stderr)
		Expect(res.Stderr).To(ContainSubstring("Upgrading local repository format to version 1"))
		Expect(res.Stderr).To(ContainSubstring("Upgrading local repository format to version 2"))
		version, indexed = localFormat(dir)
		Expect(version).To(Equal(2))
		Expect(indexed).To(BeTrue())
		assertCleanStatus(dir)

		// Once upgraded, nothing more is said, and the clone works as before:
		// a push, an update and a gc keep the content tracked files need.
		res = runNipa(dir, "status")
		Expect(res.Stderr).NotTo(ContainSubstring("Upgrading"))
		writeText(dir, "a.txt", "alpha changed\n")
		res = runNipa(dir, "add", "a.txt")
		Expect(res.ExitCode).To(Equal(0), res.Stderr)
		res = runNipa(dir, "push", "-m", "after upgrade")
		Expect(res.ExitCode).To(Equal(0), res.Stderr)
		seedRepo(orgSlug, project, map[string][]byte{"dir/b.txt": []byte("beta v2\n")}, "remote")
		res = runNipa(dir, "update")
		Expect(res.ExitCode).To(Equal(0), res.Stderr)
		res = runNipa(dir, "gc")
		Expect(res.ExitCode).To(Equal(0), res.Stderr)
		Expect(readText(dir, "same.txt")).To(Equal("alpha\n"))
		Expect(readText(dir, "dir/b.txt")).To(Equal("beta v2\n"))
		assertCleanStatus(dir)
	})

	It("refuses a clone written by a newer nipa", func() {
		project := newProject("local-newer")
		seedRepo(orgSlug, project, map[string][]byte{"a.txt": []byte("alpha\n")}, "seed")
		dir := cloneRepo(workspace(), repoURLFor(orgSlug, project), "work")
		db, err := sql.Open("sqlite", filepath.Join(dir, ".nipa", "nipa.db"))
		Expect(err).NotTo(HaveOccurred())
		_, err = db.Exec(`PRAGMA user_version = 99`)
		Expect(err).NotTo(HaveOccurred())
		Expect(db.Close()).To(Succeed())

		res := runNipa(dir, "status")
		Expect(res.ExitCode).NotTo(Equal(0))
		Expect(res.Output()).To(ContainSubstring("newer than this nipa supports"))
		Expect(res.Output()).To(ContainSubstring("upgrade nipa"))
	})
})
