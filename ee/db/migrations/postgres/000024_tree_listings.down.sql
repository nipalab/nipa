-- Moves commits back onto the frozen tree_nodes rows they had before the
-- conversion. A commit stored on the new tables only (pushed after the
-- conversion) has no tree_nodes root to go back to: the down migration
-- refuses rather than point it at an unrelated row.
DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM commits c
        WHERE NOT EXISTS (SELECT 1 FROM tree_conversion_commits l WHERE l.commit_id = c.id)
          AND (
              EXISTS (SELECT 1 FROM tree_conversion WHERE id = 1 AND done_at IS NOT NULL)
              OR EXISTS (SELECT 1 FROM tree_conversion_projects p WHERE p.project_id = c.project_id)
          )
    ) THEN
        RAISE EXCEPTION 'tree listings: commits were stored after the tree conversion and have no tree_nodes root; they cannot be moved back';
    END IF;
END $$;

ALTER TABLE commits DROP CONSTRAINT IF EXISTS commits_tree_id_fkey;

UPDATE commits c SET tree_id = l.old_tree_id
FROM tree_conversion_commits l
WHERE l.commit_id = c.id;

ALTER TABLE commits ADD CONSTRAINT commits_tree_id_fkey FOREIGN KEY (tree_id) REFERENCES tree_nodes(id);

-- Chunk rows deleted since the conversion may have left frozen links behind;
-- the old schema never checked them again either.
ALTER TABLE file_chunks ADD CONSTRAINT file_chunks_chunk_id_fkey FOREIGN KEY (chunk_id) REFERENCES chunks(id) NOT VALID;

DROP TABLE IF EXISTS tree_conversion_commits;
DROP TABLE IF EXISTS tree_conversion_projects;
DROP TABLE IF EXISTS tree_conversion;
DROP TABLE IF EXISTS content_chunks;
DROP TABLE IF EXISTS file_contents;
DROP TABLE IF EXISTS trees;
