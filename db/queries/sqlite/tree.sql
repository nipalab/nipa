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
