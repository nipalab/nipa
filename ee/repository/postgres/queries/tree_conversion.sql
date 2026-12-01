-- The one-time conversion of tree_nodes / files / file_chunks into trees /
-- file_contents / content_chunks (internal/treeconvert, run on postgres by
-- ee/treeconvert), and its verifier (with TreeNodeGet,
-- TreeNodeListChildrenByTrees, FileListByTrees and ChunkListByContentTrees in
-- tree.sql). These are the only statements that still read the frozen tables.

-- name: TreeConversionPendingProjects :many
SELECT p.id
FROM projects p
WHERE NOT EXISTS (SELECT 1 FROM tree_conversion_projects t WHERE t.project_id = p.id)
ORDER BY p.id;

-- name: TreeConversionProjectCommits :many
SELECT id, tree_id
FROM commits
WHERE project_id = sqlc.arg(project_id)
ORDER BY id;

-- name: TreeConversionNodeHashes :many
SELECT id, hash
FROM tree_nodes
WHERE id = ANY(sqlc.arg(ids)::bigint[]);

-- TreeConversionResolveHashes resolves hashes the way the old readers did:
-- the lowest tree_nodes id with the hash that owns files or child rows, in any
-- project. A hash without such a node read as an empty directory.
-- name: TreeConversionResolveHashes :many
SELECT h.hash::bytea AS hash, x.id
FROM unnest(sqlc.arg(hashes)::bytea[]) AS h(hash)
CROSS JOIN LATERAL (
    SELECT content.id
    FROM tree_nodes content
    WHERE content.hash = h.hash
      AND (
          EXISTS (SELECT 1 FROM files f WHERE f.tree_id = content.id)
          OR EXISTS (SELECT 1 FROM tree_nodes c WHERE c.parent_tree_id = content.id)
      )
    ORDER BY content.id
    LIMIT 1
) x;

-- name: TreeConversionChildren :many
SELECT parent_tree_id::bigint AS parent_id, name, hash, mode
FROM tree_nodes
WHERE parent_tree_id = ANY(sqlc.arg(parent_ids)::bigint[])
ORDER BY parent_tree_id, name;

-- name: TreeConversionFiles :many
SELECT tree_id::bigint AS tree_id, id, name, mode, hash, size_bytes, is_binary, encoding
FROM files
WHERE tree_id = ANY(sqlc.arg(tree_ids)::bigint[])
ORDER BY tree_id, name;

-- TreeConversionFileChunks lists the chunks of the files of the given nodes.
-- The chunk row is left joined: a link to a row that is gone comes back with
-- a NULL hash and fails the conversion instead of shortening a file.
-- name: TreeConversionFileChunks :many
SELECT fc.file_id, fc.chunk_index, c.hash AS chunk_hash, c.size_bytes AS chunk_size
FROM files f
JOIN file_chunks fc ON fc.file_id = f.id
LEFT JOIN chunks c ON c.id = fc.chunk_id
WHERE f.tree_id = ANY(sqlc.arg(tree_ids)::bigint[])
ORDER BY fc.file_id, fc.chunk_index;

-- name: TreeConversionSaveCommits :exec
INSERT INTO tree_conversion_commits (commit_id, old_tree_id)
SELECT i.commit_id, i.old_tree_id
FROM (
    SELECT unnest(sqlc.arg(commit_ids)::bigint[]) AS commit_id,
           unnest(sqlc.arg(old_tree_ids)::bigint[]) AS old_tree_id
) AS i
ON CONFLICT (commit_id) DO NOTHING;

-- name: TreeConversionRewriteCommits :execrows
UPDATE commits c
SET tree_id = i.tree_id
FROM (
    SELECT unnest(sqlc.arg(commit_ids)::bigint[]) AS commit_id,
           unnest(sqlc.arg(tree_ids)::bigint[]) AS tree_id
) AS i
WHERE c.id = i.commit_id AND c.project_id = sqlc.arg(project_id);

-- name: TreeConversionMarkProject :exec
INSERT INTO tree_conversion_projects (project_id, commits, trees, contents, rehashed)
VALUES (sqlc.arg(project_id), sqlc.arg(commits), sqlc.arg(trees), sqlc.arg(contents), sqlc.arg(rehashed));

-- name: TreeConversionUnconvertedCommits :one
SELECT COUNT(*)::bigint AS commits
FROM commits c
WHERE NOT EXISTS (SELECT 1 FROM tree_conversion_projects t WHERE t.project_id = c.project_id);

-- name: TreeConversionFinish :exec
UPDATE tree_conversion SET done_at = now() WHERE id = 1;

-- name: TreeConversionCommits :many
SELECT c.id, c.tree_id, l.old_tree_id
FROM commits c
JOIN tree_conversion_commits l ON l.commit_id = c.id
WHERE c.project_id = sqlc.arg(project_id)
ORDER BY c.id;
