-- The current local repository schema (version 2, upgrade.go): what a fresh
-- clone is created with and what sqlc generates the queries from. An existing
-- database reaches it through the upgrade steps in upgrade.go; never edit a
-- step, add one, and keep this file equal to what the steps produce
-- (TestUpgrade_FreshSchemaEqualsUpgradedSchema).

CREATE TABLE IF NOT EXISTS tree_nodes (
    path TEXT PRIMARY KEY,
    parent_path TEXT NOT NULL,
    hash BLOB NOT NULL,
    mode INTEGER NOT NULL DEFAULT 444
);

CREATE TABLE IF NOT EXISTS files (
    id INTEGER PRIMARY KEY,
    path TEXT NOT NULL UNIQUE,
    tree_path TEXT NOT NULL REFERENCES tree_nodes(path) ON DELETE CASCADE,
    hash BLOB NOT NULL,
    size_bytes INTEGER NOT NULL,
    mode INTEGER NOT NULL DEFAULT 444,
    is_binary BOOLEAN NOT NULL DEFAULT FALSE,
    encoding TEXT NOT NULL DEFAULT 'raw',
    chunks BLOB NOT NULL DEFAULT X''
);

CREATE TABLE IF NOT EXISTS meta (
    key TEXT PRIMARY KEY,
    value TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS stat_cache (
    path TEXT PRIMARY KEY,
    size_bytes INTEGER NOT NULL,
    mtime_ns INTEGER NOT NULL,
    mode INTEGER NOT NULL,
    hash BLOB NOT NULL,
    cached_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS staged_files (
    path TEXT PRIMARY KEY,
    staged_at DATETIME DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS pinned_paths (
    path TEXT PRIMARY KEY,
    pinned_at INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_tree_nodes_parent ON tree_nodes(parent_path);
CREATE INDEX IF NOT EXISTS idx_files_tree ON files(tree_path);

-- file_chunks maps each chunk a tracked file lists to that file, one row per
-- position of the chunk list: chunk_key is the first 8 bytes of the chunk
-- hash, file_id is files.id, chunk_pos the position (so a chunk listed twice
-- never collides). A lookup reads the candidates by key and re-checks the
-- full hash in the files.chunks blob, so a shared key only costs a row read.
-- The triggers below are the only writers: every insert, chunk-list update
-- and delete of a files row (including the ones ON DELETE CASCADE makes)
-- updates the index in the same statement, whatever query or program wrote
-- the row.
CREATE TABLE IF NOT EXISTS file_chunks (
    chunk_key BLOB NOT NULL,
    file_id INTEGER NOT NULL,
    chunk_pos INTEGER NOT NULL,
    PRIMARY KEY (chunk_key, file_id, chunk_pos)
) WITHOUT ROWID;

CREATE TRIGGER IF NOT EXISTS file_chunks_after_insert AFTER INSERT ON files
BEGIN
    INSERT INTO file_chunks (chunk_key, file_id, chunk_pos)
    SELECT substr(CAST(NEW.chunks AS BLOB), 32 * key + 1, 8), NEW.id, key
    FROM json_each('[' || substr(replace(hex(zeroblob(length(CAST(NEW.chunks AS BLOB)) / 32)), '00', ',0'), 2) || ']');
END;

CREATE TRIGGER IF NOT EXISTS file_chunks_after_update AFTER UPDATE OF id, chunks ON files
WHEN OLD.id IS NOT NEW.id OR OLD.chunks IS NOT NEW.chunks
BEGIN
    DELETE FROM file_chunks
    WHERE file_id = OLD.id AND chunk_key IN (
        SELECT substr(CAST(OLD.chunks AS BLOB), 32 * key + 1, 8)
        FROM json_each('[' || substr(replace(hex(zeroblob(length(CAST(OLD.chunks AS BLOB)) / 32)), '00', ',0'), 2) || ']')
    );
    INSERT INTO file_chunks (chunk_key, file_id, chunk_pos)
    SELECT substr(CAST(NEW.chunks AS BLOB), 32 * key + 1, 8), NEW.id, key
    FROM json_each('[' || substr(replace(hex(zeroblob(length(CAST(NEW.chunks AS BLOB)) / 32)), '00', ',0'), 2) || ']');
END;

CREATE TRIGGER IF NOT EXISTS file_chunks_after_delete AFTER DELETE ON files
BEGIN
    DELETE FROM file_chunks
    WHERE file_id = OLD.id AND chunk_key IN (
        SELECT substr(CAST(OLD.chunks AS BLOB), 32 * key + 1, 8)
        FROM json_each('[' || substr(replace(hex(zeroblob(length(CAST(OLD.chunks AS BLOB)) / 32)), '00', ',0'), 2) || ']')
    );
END;

-- working_root holds the project folder a re-rooted working copy shows as its
-- root (nipa clone --root): at most one row (id is always 1), none for a
-- clone without a root. Paths everywhere else in this database stay project
-- paths; only the working-copy side maps them (domain.WorkingRoot).
CREATE TABLE IF NOT EXISTS working_root (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    prefix TEXT NOT NULL
);
