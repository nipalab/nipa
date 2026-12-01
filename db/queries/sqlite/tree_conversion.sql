-- The one-time conversion of tree_nodes / files / file_chunks into trees /
-- file_contents / content_chunks (internal/treeconvert), and its verifier
-- (with TreeNodeGet, TreeNodeListChildrenByTrees, FileListByTrees and
-- ChunkListByContentTrees in tree.sql). These are the only statements that
-- still read the frozen tables.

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
WHERE id IN (sqlc.slice('ids'));

-- TreeConversionResolveHashes resolves the hashes of the JSON array of hex
-- strings the way the old readers did: the lowest tree_nodes id with the hash
-- that owns files or child rows, in any project. A hash without such a node
-- read as an empty directory and has no row here.
-- name: TreeConversionResolveHashes :many
SELECT CAST(r.hash AS BLOB) AS hash, CAST(r.id AS INTEGER) AS id
FROM (
    SELECT unhex(h.value) AS hash,
           (SELECT content.id
            FROM tree_nodes content
            WHERE content.hash = unhex(h.value)
              AND (
                  EXISTS (SELECT 1 FROM files f WHERE f.tree_id = content.id)
                  OR EXISTS (SELECT 1 FROM tree_nodes c WHERE c.parent_tree_id = content.id)
              )
            ORDER BY content.id
            LIMIT 1) AS id
    FROM json_each(sqlc.arg(hashes)) h
) r
WHERE r.id IS NOT NULL;

-- name: TreeConversionChildren :many
SELECT CAST(parent_tree_id AS INTEGER) AS parent_id, name, hash, mode
FROM tree_nodes
WHERE parent_tree_id IN (sqlc.slice('parent_ids'))
ORDER BY parent_tree_id, name;

-- name: TreeConversionFiles :many
SELECT CAST(tree_id AS INTEGER) AS tree_id, id, name, mode, hash, size_bytes, is_binary, encoding
FROM files
WHERE tree_id IN (sqlc.slice('tree_ids'))
ORDER BY tree_id, name;

-- TreeConversionFileChunks lists the chunks of the files of the given nodes.
-- The chunk row is left joined: a link to a row that is gone comes back with
-- a NULL hash and fails the conversion instead of shortening a file.
-- name: TreeConversionFileChunks :many
SELECT fc.file_id, fc.chunk_index, c.hash AS chunk_hash, c.size_bytes AS chunk_size
FROM files f
JOIN file_chunks fc ON fc.file_id = f.id
LEFT JOIN chunks c ON c.id = fc.chunk_id
WHERE f.tree_id IN (sqlc.slice('tree_ids'))
ORDER BY fc.file_id, fc.chunk_index;

-- TreeConversionSaveCommits takes a JSON array of
-- [commit_id, old_tree_id, new_tree_id].
-- name: TreeConversionSaveCommits :exec
INSERT INTO tree_conversion_commits (commit_id, old_tree_id, new_tree_id)
SELECT json_extract(value, '$[0]'), json_extract(value, '$[1]'), json_extract(value, '$[2]')
FROM json_each(sqlc.arg(commit_rows))
WHERE true
ON CONFLICT (commit_id) DO UPDATE SET new_tree_id = excluded.new_tree_id;

-- TreeConversionRewriteCommits points the commits of the JSON array of ids at
-- the new_tree_id TreeConversionSaveCommits saved for them.
-- name: TreeConversionRewriteCommits :execrows
UPDATE commits
SET tree_id = (SELECT l.new_tree_id FROM tree_conversion_commits l WHERE l.commit_id = commits.id)
WHERE project_id = sqlc.arg(project_id)
  AND id IN (SELECT json_extract(value, '$') FROM json_each(sqlc.arg(commit_ids)));

-- name: TreeConversionMarkProject :exec
INSERT INTO tree_conversion_projects (project_id, commits, trees, contents, rehashed)
VALUES (sqlc.arg(project_id), sqlc.arg(commits), sqlc.arg(trees), sqlc.arg(contents), sqlc.arg(rehashed));

-- name: TreeConversionUnconvertedCommits :one
SELECT COUNT(*) AS commits
FROM commits c
WHERE NOT EXISTS (SELECT 1 FROM tree_conversion_projects t WHERE t.project_id = c.project_id);

-- name: TreeConversionFinish :exec
UPDATE tree_conversion SET done_at = CURRENT_TIMESTAMP WHERE id = 1;

-- name: TreeConversionCommits :many
SELECT c.id, c.tree_id, l.old_tree_id
FROM commits c
JOIN tree_conversion_commits l ON l.commit_id = c.id
WHERE c.project_id = sqlc.arg(project_id)
ORDER BY c.id;
