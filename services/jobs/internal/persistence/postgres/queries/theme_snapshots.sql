-- name: SeedMissingThemeSnapshots :exec
INSERT INTO theme_snapshots (theme_id, state, next_attempt_at, updated_at)
SELECT t.id, 'pending', sqlc.arg(now)::timestamptz, sqlc.arg(now)::timestamptz
FROM themes t
LEFT JOIN store_exit e ON true
WHERE COALESCE(e.phase, 'connected') = 'connected'
  AND NOT EXISTS (
    SELECT 1 FROM theme_snapshots s WHERE s.theme_id = t.id
  )
ORDER BY (t.role = 'main') DESC, t.updated_at DESC
LIMIT sqlc.arg(batch_limit)::integer
ON CONFLICT (theme_id) DO NOTHING;

-- name: ClaimDueThemeSnapshots :many
WITH due AS (
  SELECT s.theme_id, t.version AS theme_version, s.attempts
  FROM theme_snapshots s
  JOIN themes t ON t.id = s.theme_id
  LEFT JOIN store_exit e ON true
  WHERE COALESCE(e.phase, 'connected') = 'connected'
    AND (
      (s.state = 'pending' AND s.next_attempt_at <= sqlc.arg(now)::timestamptz)
      OR (s.state = 'failed' AND s.attempts < sqlc.arg(max_attempts)::integer AND s.next_attempt_at <= sqlc.arg(now)::timestamptz)
      OR (s.state = 'capturing' AND s.next_attempt_at <= sqlc.arg(now)::timestamptz)
    )
  ORDER BY (t.role = 'main') DESC, s.next_attempt_at ASC, s.theme_id
  LIMIT sqlc.arg(batch_limit)::integer
  FOR UPDATE OF s SKIP LOCKED
)
UPDATE theme_snapshots s
SET state = 'capturing',
    next_attempt_at = sqlc.arg(lease_until)::timestamptz,
    updated_at = sqlc.arg(now)::timestamptz
FROM due
WHERE s.theme_id = due.theme_id
RETURNING (SELECT store_id FROM public.store_identity) AS store_id, s.theme_id, due.theme_version, due.attempts;

-- name: CreateSnapshotPreviewSession :one
INSERT INTO preview_sessions (theme_id, token_hash, kind, expires_at, revision_id)
VALUES (
  $1,
  $2,
  'link',
  $3,
  (SELECT r.id FROM theme_revisions r WHERE r.theme_id = $1 ORDER BY r.theme_version DESC LIMIT 1)
)
RETURNING id;

-- name: DeleteSnapshotPreviewSession :exec
DELETE FROM preview_sessions WHERE id = $1;

-- name: ReserveThemeSnapshotObject :one
INSERT INTO theme_content_objects(kind, sha256, size, protected_until)
VALUES ('snapshots', $1, $2, clock_timestamp() + interval '2 minutes')
ON CONFLICT (kind, sha256) DO UPDATE SET
  protected_until = GREATEST(theme_content_objects.protected_until, EXCLUDED.protected_until),
  candidate_at = NULL
WHERE NOT theme_content_objects.retiring AND theme_content_objects.size = EXCLUDED.size
RETURNING id, protected_until;

-- name: VerifyThemeSnapshotObject :execrows
UPDATE theme_content_objects
SET verified = true
WHERE id = $1 AND kind = 'snapshots' AND NOT retiring AND sqlc.arg(lease_end)::timestamptz > clock_timestamp();

-- name: LockThemeSnapshotObject :one
SELECT id
FROM theme_content_objects
WHERE id = $1 AND kind = 'snapshots' AND verified AND NOT retiring AND sqlc.arg(lease_end)::timestamptz > clock_timestamp()
FOR UPDATE;

-- name: CommitThemeSnapshot :execrows
UPDATE theme_snapshots s
SET object_id = sqlc.arg(object_id)::uuid,
    content_type = sqlc.arg(content_type)::text,
    captured_version = sqlc.arg(captured_version)::bigint,
    captured_at = sqlc.arg(now)::timestamptz,
    last_error = '',
    attempts = 0,
    state = CASE WHEN t.version > sqlc.arg(captured_version)::bigint THEN 'pending' ELSE 'ready' END,
    next_attempt_at = CASE WHEN t.version > sqlc.arg(captured_version)::bigint THEN sqlc.arg(requeue_at)::timestamptz ELSE sqlc.arg(now)::timestamptz END,
    updated_at = sqlc.arg(now)::timestamptz
FROM themes t
WHERE s.theme_id = sqlc.arg(theme_id)::uuid
  AND t.id = s.theme_id;

-- name: FailThemeSnapshot :exec
UPDATE theme_snapshots
SET state = 'failed',
    attempts = attempts + 1,
    last_error = sqlc.arg(last_error)::text,
    next_attempt_at = sqlc.arg(next_attempt_at)::timestamptz,
    updated_at = sqlc.arg(now)::timestamptz
WHERE theme_id = sqlc.arg(theme_id)::uuid;
