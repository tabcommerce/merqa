-- name: GetThemeSchedule :one
SELECT * FROM theme_schedules WHERE id=$1;

-- name: DueThemeSchedules :many
SELECT (SELECT store_id FROM public.store_identity) AS store_id, id FROM theme_schedules WHERE state='pending' AND run_at <= sqlc.arg(run_before)::timestamptz ORDER BY updated_at LIMIT 25;

-- name: LockPublicationStore :one
SELECT COALESCE(e.phase,'connected')::text AS phase FROM stores s LEFT JOIN store_exit e ON true WHERE s.singleton FOR NO KEY UPDATE OF s;

-- name: LockPublicationBodies :exec
SELECT pg_advisory_xact_lock_shared(1464819720);

-- name: ScheduledPublicationReview :one
SELECT t.version,r.id AS candidate_id,
 m.id AS main_theme_id,mr.id AS main_revision_id,COALESCE(sr.id,'00000000-0000-0000-0000-000000000000'::uuid)::uuid AS source_revision_id,
 (o.theme_id IS NOT NULL AND sr.id IS DISTINCT FROM o.source_revision_id)::boolean AS source_drift
FROM themes t
LEFT JOIN theme_revisions r ON r.theme_id=t.id AND r.theme_version=t.version
LEFT JOIN themes m ON m.role='main'
LEFT JOIN theme_revisions mr ON mr.theme_id=m.id AND mr.theme_version=m.version
LEFT JOIN theme_origins o ON o.theme_id=t.id
LEFT JOIN LATERAL(SELECT x.id FROM theme_revisions x WHERE x.theme_id=o.source_theme_id ORDER BY theme_version DESC LIMIT 1) sr ON true
WHERE t.id=$1;

-- name: SetThemeScheduleOutcome :exec
UPDATE theme_schedules SET state=$2,last_error=$3,updated_at=now() WHERE id=$1 AND state='pending';

-- name: UnpublishScheduledMain :exec
UPDATE themes SET role='unpublished',updated_at=now() WHERE role='main' AND id<>$1;

-- name: PublishScheduledTheme :exec
UPDATE themes SET role='main',updated_at=now() WHERE id=$1;

-- name: PinScheduledPublication :exec
WITH prior AS (
 SELECT revision_id FROM theme_publication_pins WHERE slot='current' AND revision_id<>sqlc.arg(revision_id)::uuid
), previous AS (
 INSERT INTO theme_publication_pins(slot,revision_id)
 SELECT 'previous',revision_id FROM prior
 ON CONFLICT(slot) DO UPDATE SET revision_id=EXCLUDED.revision_id RETURNING revision_id
)
INSERT INTO theme_publication_pins(slot,revision_id)
SELECT 'current',sqlc.arg(revision_id)::uuid WHERE (SELECT count(*) FROM previous)>=0
ON CONFLICT(slot) DO UPDATE SET revision_id=EXCLUDED.revision_id;

-- name: CreateScheduledPublicationReceipt :exec
INSERT INTO theme_publications(id,theme_id,revision_id,previous_revision_id,theme_version,request_hash)
VALUES($1,$2,$3,$4,$5,$6);

-- name: NotifyScheduledTheme :exec
SELECT pg_notify('theme_changed',@payload::text);

-- name: EnqueueScheduledThemeSnapshot :exec
INSERT INTO theme_snapshots (theme_id, state, attempts, next_attempt_at, updated_at)
VALUES ($1, 'pending', 0, now() + interval '15 seconds', now())
ON CONFLICT (theme_id) DO UPDATE SET
  state = 'pending',
  attempts = 0,
  next_attempt_at = now() + interval '15 seconds',
  updated_at = now();
