-- name: EnqueueThemeSnapshot :exec
INSERT INTO theme_snapshots (theme_id, state, attempts, next_attempt_at, updated_at)
VALUES ( $1, 'pending', 0, now() + interval '15 seconds', now())
ON CONFLICT (theme_id) DO UPDATE SET
  state = 'pending',
  attempts = 0,
  next_attempt_at = now() + interval '15 seconds',
  updated_at = now();

-- name: ListStoreThemeSnapshots :many
SELECT s.theme_id, s.object_id, s.content_type, s.captured_version, s.state, s.captured_at
FROM theme_snapshots s
;

-- name: GetThemeSnapshot :one
SELECT s.theme_id, s.object_id, s.content_type, s.captured_version, s.state, s.captured_at,
  o.sha256, o.size
FROM theme_snapshots s
LEFT JOIN theme_content_objects o
  ON o.id = s.object_id AND o.kind = 'snapshots' AND o.verified AND NOT o.retiring
WHERE s.theme_id = $1;
