-- name: RequestExitArchive :one
-- The store's one archive slot. A request that is queued or being built, or
-- an archive generated in the last ten minutes, is kept: no row is returned
-- and the caller reads the current one. A slot locked by an erasing
-- transaction makes this statement wait for that commit. Only a current,
-- unsuspended owner of the store can leave a request.
INSERT INTO commerce.exit_archives AS a (request_id,requested_by,state)
SELECT gen_random_uuid(),sqlc.arg(owner_id)::uuid,'requested'
WHERE EXISTS (SELECT FROM memberships m WHERE m.user_id=sqlc.arg(owner_id)::uuid AND m.role='owner' AND m.suspended_at IS NULL)
ON CONFLICT (singleton) DO UPDATE SET request_id=EXCLUDED.request_id,requested_by=EXCLUDED.requested_by,requested_at=now(),
    state='requested',reason='',build_format=NULL,generation=NULL,lease_until=NULL,attempts=0,retry_at=now(),
    manifest_sha256=NULL,archive_bytes=NULL,archive_files=NULL,ready_at=NULL,expires_at=NULL
WHERE a.state='withdrawn' OR (a.state='ready' AND (a.verified_generation IS DISTINCT FROM a.generation OR a.expires_at<=now() OR a.ready_at<=now()-interval '10 minutes'))
RETURNING a.request_id;

-- name: ExitArchive :one
-- Only the current writer can attest to the portable profile and schema.
-- Preserve unverified receipts for diagnosis but never offer such a generation
-- for restore, including during the ten-minute reuse window.
SELECT a.request_id,a.requested_at,a.ready_at,a.expires_at,
    coalesce(a.manifest_sha256,''::bytea) AS manifest_sha256,
    coalesce(a.archive_bytes,0)::bigint AS archive_bytes,coalesce(a.archive_files,0)::integer AS archive_files,
    (CASE WHEN a.state='ready' AND (a.expires_at<=now() OR a.verified_generation IS DISTINCT FROM a.generation) THEN 'withdrawn' ELSE a.state END)::text AS state,
    (CASE WHEN a.state='ready' AND a.expires_at<=now() THEN 'expired'
          WHEN a.state='ready' AND a.verified_generation IS DISTINCT FROM a.generation THEN 'failed' ELSE a.reason END)::text AS reason
FROM commerce.exit_archives a
WHERE a.requested_by IS NOT NULL
  AND EXISTS (SELECT FROM memberships m WHERE m.user_id=sqlc.arg(owner_id)::uuid AND m.role='owner' AND m.suspended_at IS NULL);

-- name: ExitArchiveObject :one
-- Authorizes one object read at statement time: the authenticated store's
-- current, unexpired archive, a name recorded for that exact generation, and
-- a caller who is an owner of the store now. Run again after the object is
-- read: an archive withdrawn, or an owner removed or suspended, during the
-- read releases no byte.
SELECT o.generation,o.bytes,o.sha256
FROM commerce.exit_archives a
JOIN commerce.exit_archive_objects o ON o.generation=a.generation
WHERE a.request_id=sqlc.arg(request_id)::uuid
  AND a.state='ready' AND a.verified_generation=a.generation AND a.expires_at>now() AND o.name=sqlc.arg(name)::text
  AND EXISTS (SELECT FROM memberships m WHERE m.user_id=sqlc.arg(owner_id)::uuid AND m.role='owner' AND m.suspended_at IS NULL);
