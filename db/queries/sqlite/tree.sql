-- name: CommitGet :one
SELECT *
FROM commits
WHERE id = :id
LIMIT 1;

-- name: CommitGetByHash :one
SELECT *
FROM commits
WHERE project_id = :project_id AND hash = :hash
LIMIT 1;

-- name: CommitLog :many
WITH RECURSIVE commit_chain(id, depth) AS (
    SELECT :start_commit_id AS id, 0 AS depth
    UNION ALL
    SELECT c.parent_1_id, cc.depth + 1 FROM commits c JOIN commit_chain cc ON c.id = cc.id
    WHERE c.parent_1_id IS NOT NULL AND cc.depth + 1 < :limit
)
SELECT c.id, c.hash, c.project_id, c.tree_id, c.parent_1_id, c.parent_2_id, c.user_id, c.message, c.created_at,
       u.name AS author_name, u.email AS author_email,
       c.author_name AS commit_author_name, c.author_email AS commit_author_email, c.origin
FROM commits c
JOIN users u ON c.user_id = u.id
JOIN commit_chain cc ON c.id = cc.id
WHERE c.project_id = :project_id
ORDER BY cc.depth ASC, c.id DESC
LIMIT :limit;

-- CommitLogUntil walks the first-parent chain from start_commit_id and stops
-- before stop_commit_id, which a merge request passes as its merge base. Zero
-- means "no stop". It is a separate query from CommitLog so the recursive stop
-- stays out of the plain branch history.
-- name: CommitLogUntil :many
WITH RECURSIVE commit_chain(id, depth) AS (
    SELECT :start_commit_id AS id, 0 AS depth
    UNION ALL
    SELECT c.parent_1_id, cc.depth + 1 FROM commits c JOIN commit_chain cc ON c.id = cc.id
    WHERE c.parent_1_id IS NOT NULL AND c.id <> :stop_commit_id AND cc.depth + 1 < :limit
)
SELECT c.id, c.hash, c.project_id, c.tree_id, c.parent_1_id, c.parent_2_id, c.user_id, c.message, c.created_at,
       u.name AS author_name, u.email AS author_email,
       c.author_name AS commit_author_name, c.author_email AS commit_author_email, c.origin
FROM commits c
JOIN users u ON c.user_id = u.id
JOIN commit_chain cc ON c.id = cc.id
WHERE c.project_id = :project_id AND c.id <> :stop_commit_id
ORDER BY cc.depth ASC, c.id DESC
LIMIT :limit;

-- name: TreeNodeGet :one
SELECT *
FROM tree_nodes
WHERE id = :id
LIMIT 1;

-- name: TreeNodeGetChildByName :one
SELECT t.*
FROM tree_nodes t
WHERE t.parent_tree_id = (
        SELECT content.id
        FROM tree_nodes content
        JOIN tree_nodes ref ON ref.hash = content.hash
        WHERE ref.id = :parent_tree_id
          AND (
              EXISTS (SELECT 1 FROM files f WHERE f.tree_id = content.id)
              OR EXISTS (SELECT 1 FROM tree_nodes c WHERE c.parent_tree_id = content.id)
          )
        ORDER BY content.id
        LIMIT 1
    )
    AND t.name = :name
LIMIT 1;

-- name: TreeNodeListChildren :many
SELECT t.*
FROM tree_nodes t
WHERE t.parent_tree_id = (
        SELECT content.id
        FROM tree_nodes content
        JOIN tree_nodes ref ON ref.hash = content.hash
        WHERE ref.id = :parent_tree_id
          AND (
              EXISTS (SELECT 1 FROM files f WHERE f.tree_id = content.id)
              OR EXISTS (SELECT 1 FROM tree_nodes c WHERE c.parent_tree_id = content.id)
          )
        ORDER BY content.id
        LIMIT 1
    )
ORDER BY t.name;

-- name: FileListByTree :many
SELECT f.*
FROM files f
WHERE f.tree_id = (
        SELECT content.id
        FROM tree_nodes content
        JOIN tree_nodes ref ON ref.hash = content.hash
        WHERE ref.id = :tree_id
          AND (
              EXISTS (SELECT 1 FROM files cf WHERE cf.tree_id = content.id)
              OR EXISTS (SELECT 1 FROM tree_nodes cc WHERE cc.parent_tree_id = content.id)
          )
        ORDER BY content.id
        LIMIT 1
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
                SELECT content.id
                FROM tree_nodes content
                JOIN tree_nodes ref ON ref.hash = content.hash
                WHERE ref.id = :tree_id
                  AND (
                      EXISTS (SELECT 1 FROM files cf WHERE cf.tree_id = content.id)
                      OR EXISTS (SELECT 1 FROM tree_nodes cc WHERE cc.parent_tree_id = content.id)
                  )
                ORDER BY content.id
                LIMIT 1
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
JOIN tree_nodes t ON t.parent_tree_id = (
        SELECT content.id
        FROM tree_nodes content
        WHERE content.hash = ref.hash
          AND (
              EXISTS (SELECT 1 FROM files f WHERE f.tree_id = content.id)
              OR EXISTS (SELECT 1 FROM tree_nodes c WHERE c.parent_tree_id = content.id)
          )
        ORDER BY content.id
        LIMIT 1
    )
WHERE ref.id IN (sqlc.slice('tree_ids'))
ORDER BY ref.id, t.name;

-- name: FileListByTrees :many
SELECT ref.id AS ref_id, f.*
FROM tree_nodes ref
JOIN files f ON f.tree_id = (
        SELECT content.id
        FROM tree_nodes content
        WHERE content.hash = ref.hash
          AND (
              EXISTS (SELECT 1 FROM files cf WHERE cf.tree_id = content.id)
              OR EXISTS (SELECT 1 FROM tree_nodes cc WHERE cc.parent_tree_id = content.id)
          )
        ORDER BY content.id
        LIMIT 1
    )
WHERE ref.id IN (sqlc.slice('tree_ids'))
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
WHERE f.tree_id IN (sqlc.slice('tree_ids'))
ORDER BY f.tree_id, f.name, file_chunks.chunk_index;

-- ChunkListByFiles returns the chunk lists of the given files only, for
-- callers that already hold the file rows (the delta manifest loads chunks
-- just for added and modified files). Callers group the rows per file_id.
-- name: ChunkListByFiles :many
SELECT chunks.id, chunks.hash, chunks.size_bytes, chunks.created_at, file_chunks.file_id
FROM file_chunks
JOIN chunks ON chunks.id = file_chunks.chunk_id
WHERE file_chunks.file_id IN (sqlc.slice('file_ids'))
ORDER BY file_chunks.file_id, file_chunks.chunk_index;

-- name: CommitAncestors :many
WITH RECURSIVE anc(id) AS (
    SELECT :start_commit_id AS id
    UNION
    SELECT c.parent_1_id FROM anc JOIN commits c ON c.id = anc.id WHERE c.parent_1_id IS NOT NULL
    UNION
    SELECT c.parent_2_id FROM anc JOIN commits c ON c.id = anc.id WHERE c.parent_2_id IS NOT NULL
    LIMIT :limit
)
SELECT c.*
FROM anc
JOIN commits c ON c.id = anc.id
WHERE c.project_id = :project_id;

-- name: CommitListByOrigins :many
SELECT *
FROM commits
WHERE project_id = sqlc.arg(project_id) AND origin IN (sqlc.slice('origins'));

-- name: CommitGetByOrigin :one
SELECT *
FROM commits
WHERE project_id = sqlc.arg(project_id) AND origin = sqlc.arg(origin)
LIMIT 1;
