-- Moves commits back onto the frozen tree_nodes rows they had before the
-- conversion. A commit stored on the new tables only (pushed after the
-- conversion) has no tree_nodes root to go back to: the down migration
-- refuses rather than point it at an unrelated row. SQLite has no RAISE
-- outside triggers: a row in the guard table fails its CHECK constraint,
-- whose name is the message.
CREATE TABLE tree_listings_down_guard (
    commit_id INTEGER,
    CONSTRAINT commits_stored_after_the_tree_conversion_have_no_tree_nodes_root_and_cannot_be_moved_back CHECK (commit_id IS NULL)
);

INSERT INTO tree_listings_down_guard (commit_id)
SELECT c.id
FROM commits c
WHERE NOT EXISTS (SELECT 1 FROM tree_conversion_commits l WHERE l.commit_id = c.id)
  AND (
      EXISTS (SELECT 1 FROM tree_conversion WHERE id = 1 AND done_at IS NOT NULL)
      OR EXISTS (SELECT 1 FROM tree_conversion_projects p WHERE p.project_id = c.project_id)
  )
LIMIT 1;

DROP TABLE tree_listings_down_guard;

UPDATE commits
SET tree_id = (SELECT l.old_tree_id FROM tree_conversion_commits l WHERE l.commit_id = commits.id)
WHERE id IN (SELECT commit_id FROM tree_conversion_commits);

DROP TABLE IF EXISTS tree_conversion_commits;
DROP TABLE IF EXISTS tree_conversion_projects;
DROP TABLE IF EXISTS tree_conversion;
DROP INDEX IF EXISTS idx_content_chunks_chunk_id;
DROP TABLE IF EXISTS content_chunks;
DROP TABLE IF EXISTS file_contents;
DROP TABLE IF EXISTS trees;
