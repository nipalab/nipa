-- The old tree rows are gone for good: nothing can rebuild tree_nodes, files
-- and file_chunks from the listings without inventing what the old layout
-- stored (one row per file per pushed directory, the oldest node's
-- attributes per hash). So the down migration only goes back on a database
-- without commits, where the old tables are empty anyway and 000033's down
-- migration has nothing to move back; with commits it refuses (SQLite has no
-- RAISE outside triggers: a row in a guard table fails its CHECK constraint,
-- whose name is the message). Restore the backup taken before the upgrade
-- instead.
CREATE TABLE drop_old_tree_tables_down_guard (
    commit_id INTEGER,
    CONSTRAINT the_old_tree_tables_were_dropped_with_commits_in_them_restore_the_backup_taken_before_the_upgrade CHECK (commit_id IS NULL)
);

INSERT INTO drop_old_tree_tables_down_guard (commit_id)
SELECT id FROM commits LIMIT 1;

CREATE TABLE drop_old_tree_tables_fk_guard (
    ok INTEGER,
    CONSTRAINT foreign_keys_must_be_off_to_rebuild_commits CHECK (ok = 1)
);

INSERT INTO drop_old_tree_tables_fk_guard (ok)
SELECT CASE WHEN foreign_keys = 0 THEN 1 ELSE 0 END FROM pragma_foreign_keys;

DROP TABLE drop_old_tree_tables_fk_guard;
DROP TABLE drop_old_tree_tables_down_guard;

-- The tables as 000033 left them (empty).
CREATE TABLE "tree_nodes" (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    hash BLOB NOT NULL,
    name TEXT NOT NULL,
    mode INTEGER NOT NULL DEFAULT 444,
    parent_tree_id INTEGER REFERENCES tree_nodes(id) ON DELETE CASCADE,
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(parent_tree_id, name)
);

CREATE INDEX idx_tree_nodes_hash ON tree_nodes(hash);

CREATE TABLE files (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    name TEXT NOT NULL,
    mode INTEGER NOT NULL DEFAULT 444, -- OS file mode (0444, 0644, 0755)
    tree_id INTEGER REFERENCES tree_nodes(id) ON DELETE CASCADE,
    hash BLOB NOT NULL,
    size_bytes INTEGER NOT NULL,
    is_binary BOOLEAN NOT NULL DEFAULT FALSE,
    encoding TEXT NOT NULL DEFAULT 'raw',
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(tree_id, name)
);

CREATE TABLE file_chunks (
    file_id INTEGER NOT NULL REFERENCES files(id) ON DELETE CASCADE,
    chunk_id INTEGER NOT NULL REFERENCES chunks(id),
    chunk_index INTEGER NOT NULL,
    PRIMARY KEY (file_id, chunk_index)
);

CREATE INDEX idx_file_chunks_chunk_id ON file_chunks (chunk_id);

CREATE TABLE tree_hash_backfill (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    watermark INTEGER NOT NULL DEFAULT 0,
    started_at DATETIME
);

INSERT INTO tree_hash_backfill (id, watermark) VALUES (1, 0);

CREATE TABLE tree_hash_legacy (
    tree_id INTEGER PRIMARY KEY REFERENCES tree_nodes(id) ON DELETE CASCADE,
    hash BLOB NOT NULL
);

CREATE TABLE tree_hash_rewrites (
    old_hash BLOB PRIMARY KEY,
    new_hash BLOB NOT NULL
);

-- Without commits the conversion is done (as 000033 marks a new database).
CREATE TABLE tree_conversion (
    id      INTEGER PRIMARY KEY CHECK (id = 1),
    done_at DATETIME
);

INSERT INTO tree_conversion (id, done_at) VALUES (1, CURRENT_TIMESTAMP);

CREATE TABLE tree_conversion_projects (
    project_id   INTEGER PRIMARY KEY REFERENCES projects(id) ON DELETE CASCADE,
    commits      INTEGER NOT NULL,
    trees        INTEGER NOT NULL,
    contents     INTEGER NOT NULL,
    rehashed     INTEGER NOT NULL,
    converted_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE tree_conversion_commits (
    commit_id   INTEGER PRIMARY KEY REFERENCES commits(id) ON DELETE CASCADE,
    old_tree_id INTEGER NOT NULL,
    new_tree_id INTEGER NOT NULL
);

-- commits back to its old declaration (it is empty; rebuilt the same way as
-- in the up migration).
CREATE TABLE commits_rebuilt (
    id INTEGER PRIMARY KEY,
    hash BLOB NOT NULL,
    project_id INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    tree_id INTEGER NOT NULL REFERENCES tree_nodes(id),
    parent_1_id INTEGER REFERENCES commits(id),
    parent_2_id INTEGER REFERENCES commits(id),
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    message TEXT NOT NULL,
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP, author_name TEXT, author_email TEXT, origin TEXT,
    UNIQUE (project_id, hash)
);

DROP TABLE commits;

ALTER TABLE commits_rebuilt RENAME TO commits;

CREATE INDEX idx_commits_tree_id ON commits (tree_id);
CREATE UNIQUE INDEX commits_project_origin ON commits (project_id, origin) WHERE origin IS NOT NULL;
