-- name: CommitGet :one
SELECT *
FROM commits
WHERE id = sqlc.arg(id)
LIMIT 1;

-- name: CommitGetByHash :one
SELECT *
FROM commits
WHERE project_id = sqlc.arg(project_id) AND hash = sqlc.arg(hash)
LIMIT 1;

-- name: CommitLog :many
WITH RECURSIVE commit_chain(id, depth) AS (
    SELECT sqlc.arg(start_commit_id)::bigint AS id, 0 AS depth
    UNION ALL
    SELECT c.parent_1_id, cc.depth + 1 FROM commits c JOIN commit_chain cc ON c.id = cc.id
    WHERE c.parent_1_id IS NOT NULL AND cc.depth + 1 < sqlc.arg('limit')::bigint
)
SELECT c.id, c.hash, c.project_id, c.tree_id, c.parent_1_id, c.parent_2_id, c.user_id, c.message, c.created_at,
       u.name AS author_name, u.email AS author_email,
       c.author_name AS commit_author_name, c.author_email AS commit_author_email, c.origin
FROM commits c
JOIN users u ON c.user_id = u.id
JOIN commit_chain cc ON c.id = cc.id
WHERE c.project_id = sqlc.arg(project_id)
ORDER BY cc.depth ASC, c.id DESC
LIMIT sqlc.arg('limit')::bigint;

-- CommitLogUntil walks the first-parent chain from start_commit_id and stops
-- before stop_commit_id, which a merge request passes as its merge base. Zero
-- means "no stop". It is a separate query from CommitLog so the recursive stop
-- stays out of the plain branch history.
-- name: CommitLogUntil :many
WITH RECURSIVE commit_chain(id, depth) AS (
    SELECT sqlc.arg(start_commit_id)::bigint AS id, 0 AS depth
    UNION ALL
    SELECT c.parent_1_id, cc.depth + 1 FROM commits c JOIN commit_chain cc ON c.id = cc.id
    WHERE c.parent_1_id IS NOT NULL AND c.id <> sqlc.arg(stop_commit_id)::bigint AND cc.depth + 1 < sqlc.arg('limit')::bigint
)
SELECT c.id, c.hash, c.project_id, c.tree_id, c.parent_1_id, c.parent_2_id, c.user_id, c.message, c.created_at,
       u.name AS author_name, u.email AS author_email,
       c.author_name AS commit_author_name, c.author_email AS commit_author_email, c.origin
FROM commits c
JOIN users u ON c.user_id = u.id
JOIN commit_chain cc ON c.id = cc.id
WHERE c.project_id = sqlc.arg(project_id) AND c.id <> sqlc.arg(stop_commit_id)::bigint
ORDER BY cc.depth ASC, c.id DESC
LIMIT sqlc.arg('limit')::bigint;

-- RETIRED until the sqlite server moves to the new tree tables: the
-- TreeNode*, FileListBy*, ChunkListByTree, ChunkListByContentTrees and
-- ChunkListByFiles queries below read the frozen tree_nodes / files /
-- file_chunks tables. Postgres keeps them only for the dialect parity test
-- (ee/repository/parity) and the conversion verifier (ee/treeconvert); the
-- repositories read trees / content_chunks (tree_listing.sql).
-- name: TreeNodeGet :one
SELECT *
FROM tree_nodes
WHERE id = sqlc.arg(id)
LIMIT 1;

-- name: TreeNodeGetChildByName :one
SELECT t.*
FROM tree_nodes t
WHERE t.parent_tree_id = (
        SELECT x.id
        FROM tree_nodes ref
        CROSS JOIN LATERAL (
            SELECT content.id
            FROM tree_nodes content
            WHERE content.hash = ref.hash
              AND (
                  EXISTS (SELECT 1 FROM files f WHERE f.tree_id = content.id)
                  OR EXISTS (SELECT 1 FROM tree_nodes c WHERE c.parent_tree_id = content.id)
              )
            ORDER BY content.id
            LIMIT 1
        ) x
        WHERE ref.id = sqlc.arg(parent_tree_id)
    )
    AND t.name = sqlc.arg(name)
LIMIT 1;

-- name: TreeNodeListChildren :many
SELECT t.*
FROM tree_nodes t
WHERE t.parent_tree_id = (
        SELECT x.id
        FROM tree_nodes ref
        CROSS JOIN LATERAL (
            SELECT content.id
            FROM tree_nodes content
            WHERE content.hash = ref.hash
              AND (
                  EXISTS (SELECT 1 FROM files f WHERE f.tree_id = content.id)
                  OR EXISTS (SELECT 1 FROM tree_nodes c WHERE c.parent_tree_id = content.id)
              )
            ORDER BY content.id
            LIMIT 1
        ) x
        WHERE ref.id = sqlc.arg(parent_tree_id)
    )
ORDER BY t.name;

-- name: FileListByTree :many
SELECT f.*
FROM files f
WHERE f.tree_id = (
        SELECT x.id
        FROM tree_nodes ref
        CROSS JOIN LATERAL (
            SELECT content.id
            FROM tree_nodes content
            WHERE content.hash = ref.hash
              AND (
                  EXISTS (SELECT 1 FROM files cf WHERE cf.tree_id = content.id)
                  OR EXISTS (SELECT 1 FROM tree_nodes cc WHERE cc.parent_tree_id = content.id)
              )
            ORDER BY content.id
            LIMIT 1
        ) x
        WHERE ref.id = sqlc.arg(tree_id)
    )
ORDER BY f.name;

-- name: ChunkListByTree :many
SELECT chunks.id, chunks.hash, chunks.size_bytes, chunks.created_at, file_chunks.file_id
FROM chunks
JOIN file_chunks ON file_chunks.chunk_id = chunks.id
WHERE file_chunks.file_id IN (
        SELECT f.id
        FROM files f
        WHERE f.tree_id = (
                SELECT x.id
                FROM tree_nodes ref
                CROSS JOIN LATERAL (
                    SELECT content.id
                    FROM tree_nodes content
                    WHERE content.hash = ref.hash
                      AND (
                          EXISTS (SELECT 1 FROM files cf WHERE cf.tree_id = content.id)
                          OR EXISTS (SELECT 1 FROM tree_nodes cc WHERE cc.parent_tree_id = content.id)
                      )
                    ORDER BY content.id
                    LIMIT 1
                ) x
                WHERE ref.id = sqlc.arg(tree_id)
            )
    )
ORDER BY file_chunks.file_id, file_chunks.chunk_index;

-- The *ByTrees queries are the batched twins of TreeNodeListChildren,
-- FileListByTree and ChunkListByTree: one statement serves a whole tree level.
-- Each requested id is a "ref" and is resolved to its content node exactly as
-- the single-directory queries do: the lowest id sharing the hash that owns
-- rows (files or children). Rows carry ref_id so the caller can group them per
-- requested node.
--
-- The files queries resolve the content node by files OR children too, not by
-- files alone: nodes that share a hash hold the same files and subdirectories
-- (the hash covers both), so the oldest node with any rows holds the files if
-- any node of the hash does. Resolving by files alone scanned every node of
-- the hash for a directory without files (a root or a folder of folders),
-- and every push writes one more such node for each directory it keeps, so
-- the read grew with the number of pushes (~10,000 nodes and ~32 ms for one
-- top-level folder after 40,000 pushes).
-- name: TreeNodeListChildrenByTrees :many
SELECT ref.id AS ref_id, t.*
FROM tree_nodes ref
CROSS JOIN LATERAL (
    SELECT content.id
    FROM tree_nodes content
    WHERE content.hash = ref.hash
      AND (
          EXISTS (SELECT 1 FROM files f WHERE f.tree_id = content.id)
          OR EXISTS (SELECT 1 FROM tree_nodes c WHERE c.parent_tree_id = content.id)
      )
    ORDER BY content.id
    LIMIT 1
) x
JOIN tree_nodes t ON t.parent_tree_id = x.id
WHERE ref.id = ANY(sqlc.arg(tree_ids)::bigint[])
ORDER BY ref.id, t.name;

-- name: FileListByTrees :many
SELECT ref.id AS ref_id, f.*
FROM tree_nodes ref
CROSS JOIN LATERAL (
    SELECT content.id
    FROM tree_nodes content
    WHERE content.hash = ref.hash
      AND (
          EXISTS (SELECT 1 FROM files cf WHERE cf.tree_id = content.id)
          OR EXISTS (SELECT 1 FROM tree_nodes cc WHERE cc.parent_tree_id = content.id)
      )
    ORDER BY content.id
    LIMIT 1
) x
JOIN files f ON f.tree_id = x.id
WHERE ref.id = ANY(sqlc.arg(tree_ids)::bigint[])
ORDER BY ref.id, f.name;

-- ChunkListByContentTrees takes the content node ids FileListByTrees returned
-- as files.tree_id, so the refs are not resolved a second time. Callers group
-- the rows per file_id; only the chunk_index order within a file matters, and
-- ordering by the (tree_id, name) index order first spares SQLite a sort.
-- name: ChunkListByContentTrees :many
SELECT chunks.id, chunks.hash, chunks.size_bytes, chunks.created_at, file_chunks.file_id
FROM files f
JOIN file_chunks ON file_chunks.file_id = f.id
JOIN chunks ON chunks.id = file_chunks.chunk_id
WHERE f.tree_id = ANY(sqlc.arg(tree_ids)::bigint[])
ORDER BY f.tree_id, f.name, file_chunks.chunk_index;

-- ChunkListByFiles returns the chunk lists of the given files only, for
-- callers that already hold the file rows (the delta manifest loads chunks
-- just for added and modified files). Callers group the rows per file_id.
-- name: ChunkListByFiles :many
SELECT chunks.id, chunks.hash, chunks.size_bytes, chunks.created_at, file_chunks.file_id
FROM file_chunks
JOIN chunks ON chunks.id = file_chunks.chunk_id
WHERE file_chunks.file_id = ANY(sqlc.arg(file_ids)::bigint[])
ORDER BY file_chunks.file_id, file_chunks.chunk_index;

-- name: CommitAncestors :many
WITH RECURSIVE anc(id) AS (
    SELECT sqlc.arg(start_commit_id)::bigint
    UNION
    SELECT p.id
    FROM anc
    JOIN commits c ON c.id = anc.id
    CROSS JOIN LATERAL (VALUES (c.parent_1_id), (c.parent_2_id)) AS p(id)
    WHERE p.id IS NOT NULL
)
SELECT c.*
FROM (SELECT anc.id FROM anc LIMIT sqlc.arg('limit')::bigint) a
JOIN commits c ON c.id = a.id
WHERE c.project_id = sqlc.arg(project_id);

-- name: CommitListByOrigins :many
SELECT *
FROM commits
WHERE project_id = sqlc.arg(project_id) AND origin = ANY(sqlc.arg('origins')::text[]);

-- name: CommitGetByOrigin :one
SELECT *
FROM commits
WHERE project_id = sqlc.arg(project_id) AND origin = sqlc.arg(origin)
LIMIT 1;
