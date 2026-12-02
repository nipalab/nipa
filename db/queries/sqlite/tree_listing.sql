-- Tree storage: immutable per-project trees (binary listings), file contents
-- and their chunk lists. See docs/internals/server.md "Tree storage".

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
WHERE id IN (sqlc.slice('ids'));

-- TreeListingsForProject reads the project's stored trees among the JSON
-- array of ids: the base listings a push merges its changes into.
-- name: TreeListingsForProject :many
SELECT id, hash, entries
FROM trees
WHERE project_id = sqlc.arg(project_id) AND id IN (SELECT value FROM json_each(sqlc.arg(ids)));

-- ContentChunkListByContents returns the chunk lists of the contents of the
-- JSON array of ids; callers group the rows per content_id, in chunk_index
-- order. The ids come as one JSON argument, not one bound parameter each:
-- binding tens of thousands of parameters costs the driver more than the
-- whole read.
-- project_id (a listed chunk's project is its content's) is what the tree
-- cache keeps with a chunk list.
-- name: ContentChunkListByContents :many
SELECT cc.content_id, c.project_id, c.id, c.hash, c.size_bytes, c.created_at
FROM content_chunks cc
JOIN chunks c ON c.id = cc.chunk_id
WHERE cc.content_id IN (SELECT value FROM json_each(sqlc.arg(content_ids)))
ORDER BY cc.content_id, cc.chunk_index;

-- TreeResolveOrAllocate returns, for every hash of the JSON array of hex
-- strings, the id of the project's stored tree (already_stored = 1) or a fresh id for
-- a tree the write is about to insert (already_stored = 0), so every listing of a
-- write can name its children before any row exists. Fresh ids are above both
-- every stored id and allocated_after (the highest id this transaction
-- allocated before), offset by the hash's position; the write transaction is
-- immediate, so no other writer allocates meanwhile.
-- name: TreeResolveOrAllocate :many
SELECT CAST(unhex(h.value) AS BLOB) AS hash,
       CAST(COALESCE(t.id, MAX(sqlc.arg(allocated_after), (SELECT COALESCE(MAX(m.id), 0) FROM trees m)) + h.key + 1) AS INTEGER) AS id,
       CAST(t.id IS NOT NULL AS INTEGER) AS already_stored
FROM json_each(sqlc.arg(hashes)) h
LEFT JOIN trees t ON t.project_id = sqlc.arg(project_id) AND t.hash = unhex(h.value)
ORDER BY h.key;

-- TreeInsertMany inserts the JSON array of [id, hex hash, hex entries] in
-- array (hash) order and returns the ids it inserted; a stored hash is
-- skipped.
-- name: TreeInsertMany :many
INSERT INTO trees (id, project_id, hash, entries)
SELECT json_extract(value, '$[0]'), sqlc.arg(project_id), unhex(json_extract(value, '$[1]')), unhex(json_extract(value, '$[2]'))
FROM json_each(sqlc.arg(tree_rows))
WHERE true
ORDER BY key
ON CONFLICT (project_id, hash) DO NOTHING
RETURNING id;

-- FileContentUpsertMany inserts the JSON array of [hex hash, size_bytes] in
-- array (hash) order and returns the rows it inserted; a stored hash is
-- skipped (first stored wins for size_bytes) and the store reads it with
-- FileContentsByHashes. A push sends only the files it writes, which are
-- mostly new, so inserting first saves the lookup in the common case.
-- name: FileContentUpsertMany :many
INSERT INTO file_contents (project_id, hash, size_bytes)
SELECT sqlc.arg(project_id), unhex(json_extract(value, '$[0]')), json_extract(value, '$[1]')
FROM json_each(sqlc.arg(contents))
WHERE true
ORDER BY key
ON CONFLICT (project_id, hash) DO NOTHING
RETURNING id, hash, size_bytes;

-- FileContentsByHashes reads the project's stored contents of the JSON array
-- of hex hashes.
-- name: FileContentsByHashes :many
SELECT id, hash, size_bytes
FROM file_contents
WHERE project_id = sqlc.arg(project_id) AND hash IN (SELECT unhex(value) FROM json_each(sqlc.arg(hashes)));

-- ContentChunkInsertMany inserts the JSON array of
-- [content_id, chunk_index, chunk_id].
-- name: ContentChunkInsertMany :exec
INSERT INTO content_chunks (content_id, chunk_index, chunk_id)
SELECT json_extract(value, '$[0]'), json_extract(value, '$[1]'), json_extract(value, '$[2]')
FROM json_each(sqlc.arg(links))
WHERE true;

-- name: TreeConversionDone :one
SELECT CAST(done_at IS NOT NULL AS BOOLEAN) AS done
FROM tree_conversion
WHERE id = 1;
