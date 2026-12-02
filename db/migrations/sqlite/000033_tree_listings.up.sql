-- Tree storage moves to immutable, per-project rows, as on postgres
-- (docs/internals/server.md "Tree storage"): one trees row per distinct
-- directory content, its entries a binary listing
-- (internal/repository/treelisting, version 1) whose sub-directory entries
-- carry the child tree id and file entries the content id; one file_contents
-- row per distinct file content with its chunk list in content_chunks. Rows
-- are never updated: a push inserts what is new and reuses the rest by
-- (project_id, hash).
--
-- tree_nodes, files, file_chunks and the tree hash backfill tables stay,
-- frozen, until they are dropped in a later release: after the conversion
-- (internal/treeconvert, run by nipad and cmd/migrate right after this
-- migration) nothing reads or writes them.
--
-- Foreign keys: the server opens SQLite without PRAGMA foreign_keys (see
-- db.OpenSQLite), so the REFERENCES clauses below, and the old
-- commits.tree_id REFERENCES tree_nodes(id) and file_chunks.chunk_id
-- REFERENCES chunks(id), document the schema but are never enforced. SQLite
-- cannot drop a constraint in place, and nothing they declare can block a
-- write, so commits keeps its declaration and its tree_id values are rewritten
-- in place to trees ids by the conversion (rebuilding commits, which many
-- tables reference, would gain nothing). The later release that drops
-- tree_nodes rebuilds commits with tree_id REFERENCES trees(id).
CREATE TABLE trees (
    -- Ids are allocated by the writer inside its (immediate, so single-writer)
    -- transaction as MAX(id) + n, so a listing can name a child before the
    -- child's row exists (treestore). Rows are never deleted.
    id         INTEGER PRIMARY KEY,
    project_id INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    hash       BLOB NOT NULL,
    entries    BLOB NOT NULL,
    UNIQUE (project_id, hash)
);

CREATE TABLE file_contents (
    id         INTEGER PRIMARY KEY,
    project_id INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    hash       BLOB NOT NULL,
    size_bytes INTEGER NOT NULL,
    UNIQUE (project_id, hash)
);

-- The chunk list of a content, written once with the content row.
CREATE TABLE content_chunks (
    content_id  INTEGER NOT NULL REFERENCES file_contents(id) ON DELETE CASCADE,
    chunk_index INTEGER NOT NULL,
    chunk_id    INTEGER NOT NULL REFERENCES chunks(id),
    PRIMARY KEY (content_id, chunk_index)
) WITHOUT ROWID;

-- Contents by chunk, for a chunk reference check (the enterprise garbage
-- collector's lookup; kept alike on both dialects).
CREATE INDEX idx_content_chunks_chunk_id ON content_chunks (chunk_id);

-- Conversion state (internal/treeconvert). done_at is set once every project
-- is converted; a database without commits needs no conversion and is done
-- right away.
CREATE TABLE tree_conversion (
    id      INTEGER PRIMARY KEY CHECK (id = 1),
    done_at DATETIME
);

INSERT INTO tree_conversion (id, done_at)
SELECT 1, CASE WHEN EXISTS (SELECT 1 FROM commits) THEN NULL ELSE CURRENT_TIMESTAMP END;

-- One row per converted project: its commits point at trees rows. A project
-- is converted in one final transaction, so it is either fully converted or
-- not at all.
CREATE TABLE tree_conversion_projects (
    project_id   INTEGER PRIMARY KEY REFERENCES projects(id) ON DELETE CASCADE,
    commits      INTEGER NOT NULL,
    trees        INTEGER NOT NULL,
    contents     INTEGER NOT NULL,
    rehashed     INTEGER NOT NULL,
    converted_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

-- The tree_nodes root a converted commit had, for the verifier and the down
-- migration, and the trees root it has now (SQLite has no UPDATE ... FROM a
-- bound array in sqlc, so the commit rewrite reads it from here).
CREATE TABLE tree_conversion_commits (
    commit_id   INTEGER PRIMARY KEY REFERENCES commits(id) ON DELETE CASCADE,
    old_tree_id INTEGER NOT NULL,
    new_tree_id INTEGER NOT NULL
);
