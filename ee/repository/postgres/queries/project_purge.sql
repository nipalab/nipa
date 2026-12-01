-- name: ListPurgeableProjects :many
SELECT id FROM projects
WHERE deleted = true AND deleted_at < sqlc.arg(cutoff)::timestamptz
ORDER BY deleted_at, id
LIMIT sqlc.arg('limit')::bigint;

-- name: LockPurgeableProject :one
SELECT id, org_id, slug, name, deleted_at FROM projects
WHERE id = sqlc.arg(id) AND deleted = true AND deleted_at < sqlc.arg(cutoff)::timestamptz
FOR UPDATE;

-- name: PurgeProjectFileLocks :execrows
DELETE FROM file_locks WHERE project_id = sqlc.arg(project_id);

-- name: PurgeProjectMergeRequests :execrows
DELETE FROM merge_requests WHERE project_id = sqlc.arg(project_id);

-- name: PurgeProjectTags :execrows
DELETE FROM tags WHERE project_id = sqlc.arg(project_id);

-- name: PurgeProjectBranches :execrows
DELETE FROM branches WHERE project_id = sqlc.arg(project_id);

-- name: DetachProjectCommitParents :execrows
UPDATE commits SET parent_1_id = NULL, parent_2_id = NULL
WHERE id IN (
    SELECT c.id FROM commits c
    WHERE c.project_id = sqlc.arg(project_id)
      AND (c.parent_1_id IS NOT NULL OR c.parent_2_id IS NOT NULL)
    LIMIT sqlc.arg('limit')::bigint
);

-- name: PurgeProjectCommitBatch :execrows
DELETE FROM commits
WHERE id IN (
    SELECT c.id FROM commits c
    WHERE c.project_id = sqlc.arg(project_id)
    ORDER BY c.id
    LIMIT sqlc.arg('limit')::bigint
);

-- Trees and contents go by project_id once the commits are gone (commits.tree_id
-- references trees). Listings reference other trees only inside their bytes,
-- so trees delete in any order; deleting a file_contents row cascades to its
-- chunk list (content_chunks), which must be gone before the chunk rows. No
-- ORDER BY: each batch takes the first remaining rows of the
-- (project_id, hash) index instead of sorting the project's rows again.
-- name: PurgeProjectTrees :execrows
DELETE FROM trees d
WHERE d.id IN (
    SELECT t.id FROM trees t
    WHERE t.project_id = sqlc.arg(project_id)
    LIMIT sqlc.arg('limit')::bigint
);

-- name: PurgeProjectFileContents :execrows
DELETE FROM file_contents d
WHERE d.id IN (
    SELECT fc.id FROM file_contents fc
    WHERE fc.project_id = sqlc.arg(project_id)
    LIMIT sqlc.arg('limit')::bigint
);

-- PurgeTreeRoots is retired until the sqlite server moves to the new tree
-- tables (it deletes frozen tree_nodes rows); postgres keeps it only for the
-- dialect parity test. Nothing calls it.
-- name: PurgeTreeRoots :execrows
DELETE FROM tree_nodes t
WHERE t.id = ANY(sqlc.arg(tree_ids)::bigint[])
  AND NOT EXISTS (SELECT 1 FROM commits c WHERE c.tree_id = t.id);

-- name: PurgeProjectChunkUploads :execrows
DELETE FROM project_chunk_uploads d
WHERE d.project_id = sqlc.arg(project_id)
  AND d.hash IN (
      SELECT u.hash FROM project_chunk_uploads u
      WHERE u.project_id = sqlc.arg(project_id)
      LIMIT sqlc.arg('limit')::bigint
  );

-- name: PurgeProjectChunkRows :execrows
DELETE FROM chunks d
WHERE d.id IN (
    SELECT c.id FROM chunks c
    WHERE c.project_id = sqlc.arg(project_id)
      AND NOT EXISTS (SELECT 1 FROM content_chunks cc WHERE cc.chunk_id = c.id)
    ORDER BY c.id
    LIMIT sqlc.arg('limit')::bigint
);

-- name: PurgeProjectChunkPacks :execrows
DELETE FROM chunk_packs d
WHERE d.id IN (
    SELECT p.id FROM chunk_packs p
    WHERE p.project_id = sqlc.arg(project_id)
      AND NOT EXISTS (SELECT 1 FROM chunks c WHERE c.pack_id = p.id)
    ORDER BY p.id
    LIMIT sqlc.arg('limit')::bigint
);

-- name: IsProjectOnOwnStorage :one
SELECT EXISTS (SELECT 1 FROM project_storage WHERE project_id = sqlc.arg(project_id))::BOOLEAN AS external;

-- name: PurgeProjectRow :execrows
DELETE FROM projects WHERE id = sqlc.arg(id) AND deleted = true;
