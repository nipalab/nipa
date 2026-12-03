-- Drops the old tree layout (tree_nodes, files, file_chunks), the retired
-- tree hash backfill tables and the tree conversion's state, and rebuilds
-- commits so tree_id references trees.
--
-- Irreversible: the old rows are gone after this. nipad and cmd/migrate
-- (internal/treeupgrade) apply it only after the tree conversion
-- (000033_tree_listings, internal/treeconvert) has finished and its verifier
-- has passed. Applied by hand, it refuses unless the conversion is marked done
-- (SQLite has no RAISE outside triggers: a row in a guard table fails its
-- CHECK constraint, whose name is the message; the migration runs in one
-- transaction, so a refusal leaves every table as it was).
--
-- The conversion state goes with the old tables: tree_conversion_commits
-- only maps commits to tree_nodes roots, tree_conversion_projects only tells
-- the conversion what is left, and tree_conversion.done_at is implied by this
-- migration being applied.
CREATE TABLE drop_old_tree_tables_guard (
    ok INTEGER,
    CONSTRAINT the_tree_conversion_is_not_done_start_nipad_or_run_cmd_migrate_up_to_convert_first CHECK (ok = 1)
);

INSERT INTO drop_old_tree_tables_guard (ok)
SELECT CASE WHEN EXISTS (SELECT 1 FROM tree_conversion WHERE id = 1 AND done_at IS NOT NULL) THEN 1 ELSE 0 END;

-- With foreign keys enforced, DROP TABLE commits below would delete every
-- commit first and cascade into the tables that reference it. The server never
-- enables them (db.OpenSQLite); refuse rather than guess.
CREATE TABLE drop_old_tree_tables_fk_guard (
    ok INTEGER,
    CONSTRAINT foreign_keys_must_be_off_to_rebuild_commits CHECK (ok = 1)
);

INSERT INTO drop_old_tree_tables_fk_guard (ok)
SELECT CASE WHEN foreign_keys = 0 THEN 1 ELSE 0 END FROM pragma_foreign_keys;

DROP TABLE drop_old_tree_tables_fk_guard;
DROP TABLE drop_old_tree_tables_guard;

DROP TABLE tree_conversion_commits;
DROP TABLE tree_conversion_projects;
DROP TABLE tree_conversion;

DROP TABLE tree_hash_legacy;
DROP TABLE tree_hash_rewrites;
DROP TABLE tree_hash_backfill;
DROP TABLE file_chunks;
DROP TABLE files;
DROP TABLE tree_nodes;

-- commits declared tree_id REFERENCES tree_nodes(id). SQLite cannot change a
-- constraint in place, so the table is rebuilt the documented way
-- (https://www.sqlite.org/lang_altertable.html#otheralter): create the new
-- table, copy, drop the old one, rename the new one into place, recreate its
-- indexes. Never the other way round (renaming the old table away would
-- rewrite every other table's REFERENCES commits clause to the old name).
-- Every column, default, constraint and index is the old one; only the
-- reference changes. No trigger or view mentions commits. Ten tables
-- reference commits(id); with foreign keys off (checked above) the drop
-- leaves their rows alone and their clauses name commits again after the
-- rename.
CREATE TABLE commits_rebuilt (
    id INTEGER PRIMARY KEY,
    hash BLOB NOT NULL,
    project_id INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    tree_id INTEGER NOT NULL REFERENCES trees(id),
    parent_1_id INTEGER REFERENCES commits(id),
    parent_2_id INTEGER REFERENCES commits(id),
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    message TEXT NOT NULL,
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP, author_name TEXT, author_email TEXT, origin TEXT,
    UNIQUE (project_id, hash)
);

INSERT INTO commits_rebuilt (id, hash, project_id, tree_id, parent_1_id, parent_2_id, user_id, message, created_at, author_name, author_email, origin)
SELECT id, hash, project_id, tree_id, parent_1_id, parent_2_id, user_id, message, created_at, author_name, author_email, origin
FROM commits;

DROP TABLE commits;

ALTER TABLE commits_rebuilt RENAME TO commits;

CREATE INDEX idx_commits_tree_id ON commits (tree_id);
CREATE UNIQUE INDEX commits_project_origin ON commits (project_id, origin) WHERE origin IS NOT NULL;
