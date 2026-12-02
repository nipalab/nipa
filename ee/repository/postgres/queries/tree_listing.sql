-- Tree storage: immutable per-project trees (binary listings), file contents
-- and their chunk lists. See docs/internals/server.md "Tree storage".

-- TreeRootGet reads a tree's hash without its listing (a large listing lives
-- out of line, and a root lookup never needs it).
-- name: TreeRootGet :one
SELECT id, hash
FROM trees
WHERE id = sqlc.arg(id);

-- TreeListingGet and TreeListingsByIDs also return project_id, which the
-- tree cache keeps with a listing (a push accepts a cached base listing only
-- from its own project).
-- name: TreeListingGet :one
SELECT id, project_id, hash, entries
FROM trees
WHERE id = sqlc.arg(id);

-- TreeListingsByIDs serves a whole tree level in one statement.
-- name: TreeListingsByIDs :many
SELECT id, project_id, hash, entries
FROM trees
WHERE id = ANY(sqlc.arg(ids)::bigint[]);

-- TreeListingsForProject reads the project's stored trees among ids: the
-- base listings a push merges its changes into.
-- name: TreeListingsForProject :many
SELECT id, hash, entries
FROM trees
WHERE project_id = sqlc.arg(project_id)::bigint AND id = ANY(sqlc.arg(ids)::bigint[]);

-- ContentChunkListByContents returns the chunk lists of the given contents;
-- callers group the rows per content_id, in chunk_index order.
-- project_id (a listed chunk's project is its content's) is what the tree
-- cache keeps with a chunk list.
-- name: ContentChunkListByContents :many
SELECT cc.content_id, c.project_id, c.id, c.hash, c.size_bytes, c.created_at
FROM content_chunks cc
JOIN chunks c ON c.id = cc.chunk_id
WHERE cc.content_id = ANY(sqlc.arg(content_ids)::bigint[])
ORDER BY cc.content_id, cc.chunk_index;

-- TreeResolveOrAllocate returns, for every hash, the id of the project's
-- stored tree (stored = true) or a fresh id from the trees sequence for a tree
-- the write is about to insert (stored = false), so every listing of a write
-- can name its children before any row exists. COALESCE evaluates nextval
-- only for the hashes without a row.
-- name: TreeResolveOrAllocate :many
SELECT h.hash::bytea AS hash,
       COALESCE(t.id, nextval('trees_id_seq'))::bigint AS id,
       (t.id IS NOT NULL)::boolean AS stored
FROM unnest(sqlc.arg(hashes)::bytea[]) AS h(hash)
LEFT JOIN trees t ON t.project_id = sqlc.arg(project_id)::bigint AND t.hash = h.hash;

-- TreeInsertMany inserts trees in hash order (every writer locks keys in the
-- same order, so concurrent writes cannot deadlock) and returns the ids it
-- inserted; a hash another transaction stored meanwhile is skipped.
-- name: TreeInsertMany :many
INSERT INTO trees (id, project_id, hash, entries)
SELECT i.id, sqlc.arg(project_id)::bigint, i.hash, i.entries
FROM (
    SELECT unnest(sqlc.arg(ids)::bigint[]) AS id,
           unnest(sqlc.arg(hashes)::bytea[]) AS hash,
           unnest(sqlc.arg(entries)::bytea[]) AS entries
) AS i
ORDER BY i.hash
ON CONFLICT (project_id, hash) DO NOTHING
RETURNING id;

-- FileContentUpsertMany inserts the contents that are new (in hash order) and
-- returns every input content: inserted ones with created = true, existing
-- ones as stored (first stored wins for size_bytes). A content a concurrent
-- transaction committed after this statement's snapshot is in neither half;
-- FileContentsByHashes picks it up.
-- name: FileContentUpsertMany :many
WITH input AS (
    SELECT i.hash, i.size_bytes
    FROM (
        SELECT unnest(sqlc.arg(hashes)::bytea[]) AS hash,
               unnest(sqlc.arg(sizes)::bigint[]) AS size_bytes
    ) AS i
), ins AS (
    INSERT INTO file_contents (project_id, hash, size_bytes)
    SELECT sqlc.arg(project_id)::bigint, input.hash, input.size_bytes
    FROM input
    ORDER BY input.hash
    ON CONFLICT (project_id, hash) DO NOTHING
    RETURNING file_contents.id, file_contents.hash, file_contents.size_bytes
)
SELECT ins.id, ins.hash, ins.size_bytes, TRUE AS created FROM ins
UNION ALL
SELECT fc.id, fc.hash, fc.size_bytes, FALSE AS created
FROM file_contents fc
JOIN input ON fc.hash = input.hash
WHERE fc.project_id = sqlc.arg(project_id)::bigint;

-- name: FileContentsByHashes :many
SELECT id, hash, size_bytes
FROM file_contents
WHERE project_id = sqlc.arg(project_id) AND hash = ANY(sqlc.arg(hashes)::bytea[]);

-- name: ContentChunkInsertMany :exec
INSERT INTO content_chunks (content_id, chunk_index, chunk_id)
SELECT i.content_id, i.chunk_index, i.chunk_id
FROM (
    SELECT unnest(sqlc.arg(content_ids)::bigint[]) AS content_id,
           unnest(sqlc.arg(chunk_indexes)::bigint[]) AS chunk_index,
           unnest(sqlc.arg(chunk_ids)::bigint[]) AS chunk_id
) AS i;

-- name: TreeConversionDone :one
SELECT (done_at IS NOT NULL)::boolean AS done
FROM tree_conversion
WHERE id = 1;
