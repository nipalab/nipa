-- Drops the old tree layout (tree_nodes, files, file_chunks), the retired
-- tree hash backfill tables and the tree conversion's state.
--
-- Irreversible: the old rows are gone after this. nipad-ee and
-- ee/cmd/migrate (internal/treeupgrade, under the conversion's advisory
-- lock) apply it only after the tree conversion (000024_tree_listings,
-- ee/treeconvert) has finished and its verifier has passed. Applied by hand,
-- it refuses unless the conversion is marked done; the file runs as one
-- transaction, so a refusal leaves every table as it was.
--
-- The conversion state goes with the old tables: tree_conversion_commits
-- only maps commits to tree_nodes roots, tree_conversion_projects only tells
-- the conversion what is left, and tree_conversion.done_at is implied by this
-- migration being applied. commits.tree_id already references trees
-- (commits_tree_id_fkey, added when the conversion finished).
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM tree_conversion WHERE id = 1 AND done_at IS NOT NULL) THEN
        RAISE EXCEPTION 'drop old tree tables: the tree conversion is not done; start nipad-ee or run ee/cmd/migrate -action up to convert first';
    END IF;
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conname = 'commits_tree_id_fkey' AND conrelid = 'commits'::regclass AND confrelid = 'trees'::regclass
    ) THEN
        RAISE EXCEPTION 'drop old tree tables: commits.tree_id does not reference trees; the tree conversion did not finish';
    END IF;
END $$;

DROP TABLE tree_conversion_commits;
DROP TABLE tree_conversion_projects;
DROP TABLE tree_conversion;

DROP TABLE tree_hash_legacy;
DROP TABLE tree_hash_rewrites;
DROP TABLE tree_hash_backfill;
DROP TABLE file_chunks;
DROP TABLE files;
DROP TABLE tree_nodes;
