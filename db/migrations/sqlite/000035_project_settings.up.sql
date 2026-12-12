-- Per-project settings as one JSON object. A missing key means the default, so
-- there is no backfill: existing projects become lock_scope "global".
-- Adding a defaulted column keeps an older binary working during a deploy.
ALTER TABLE projects ADD COLUMN settings TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(settings));

-- Locks become project-global, so branch-scoped locks that would now collide
-- are dropped first: a branch-scoped lock goes when it overlaps any global
-- lock, or any other branch-scoped lock with an earlier (acquired_at, id).
-- Overlap = same project and equal paths, or one path under the other
-- (path + '/' prefix), mirroring domain.PrefixCovers. This can over-delete in
-- chains (A overlaps B overlaps C removes B and C though B alone would do);
-- that is accepted. Pending release requests go through the
-- file_lock_requests_cleanup trigger.
DELETE FROM file_locks
WHERE branch_id IS NOT NULL
  AND EXISTS (
      SELECT 1 FROM file_locks o
      WHERE o.project_id = file_locks.project_id
        AND o.id <> file_locks.id
        AND (
            o.branch_id IS NULL
            OR o.acquired_at < file_locks.acquired_at
            OR (o.acquired_at = file_locks.acquired_at AND o.id < file_locks.id)
        )
        AND (
            o.path = file_locks.path
            OR substr(o.path, 1, length(file_locks.path) + 1) = file_locks.path || '/'
            OR substr(file_locks.path, 1, length(o.path) + 1) = o.path || '/'
        )
  );

UPDATE file_locks SET branch_id = NULL WHERE branch_id IS NOT NULL;
