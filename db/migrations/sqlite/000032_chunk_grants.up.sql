-- Chunks a path-restricted caller may be told the project holds (see
-- docs/internals/protocol.md "Chunk protocol and per-project scope"): the
-- chunks they proved to hold by uploading them through the server (a bundle
-- receipt) or that confirm recorded from their own upload. A caller whose read
-- right covers only some paths gets "already stored" at upload presign, and
-- may reference a chunk in a push, only for a granted chunk (or, at push, one
-- visible to them in the commits the push builds on); whole-project callers
-- never read or write this table.
--
-- Keyed by the chunk row, not the hash: a grant goes away with its row, and
-- chunk ids are never reused, so a grant can never vouch for content stored
-- again later under a new row.
CREATE TABLE chunk_grants (
    chunk_id INTEGER NOT NULL REFERENCES chunks(id) ON DELETE CASCADE,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (chunk_id, user_id)
) WITHOUT ROWID;
