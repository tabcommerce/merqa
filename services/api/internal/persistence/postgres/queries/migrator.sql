-- name: GetImportSession :one
-- A core migration session is the store's one run without an installation.
SELECT * FROM migrator_runs WHERE module='session';

-- name: DiscardExpiredImportSession :exec
DELETE FROM migrator_runs WHERE module='session' AND state='expired';

-- name: CreateImportSession :one
INSERT INTO migrator_runs(module,source_plugin,source_id,id,state,public_key,sealed_key)
VALUES ('session',sqlc.arg(source_plugin),sqlc.arg(source_id),sqlc.arg(id),'pairing',sqlc.arg(public_key)::text,sqlc.arg(sealed_key)::bytea)
ON CONFLICT (module) DO NOTHING RETURNING *;

-- name: UpdateImportSession :one
-- Every change is a compare-and-swap on the revision read before the source request.
UPDATE migrator_runs SET source_plugin=sqlc.arg(source_plugin), sealed_key=sqlc.arg(sealed_key), state=sqlc.arg(state),source_url=sqlc.arg(source_url),source_id=sqlc.arg(source_id),
       cursor=sqlc.arg(job),error_class=sqlc.arg(error_class),revision=revision+1,updated_at=now()
WHERE module='session' AND id=sqlc.arg(id) AND revision=sqlc.arg(revision)
AND state IN ('pairing','connected') RETURNING *;

-- name: ExpireImportSession :one
-- An idle pairing is destroyed: the key, the source address and the preview go; the row stays to say so.
UPDATE migrator_runs SET state='expired',sealed_key=NULL,source_url='',cursor='{}',error_class='',revision=revision+1,updated_at=now()
WHERE module='session' AND state IN ('pairing','connected')
AND updated_at<sqlc.arg(idle_since)::timestamptz RETURNING *;

-- name: EndImportSession :execrows
DELETE FROM migrator_runs WHERE module='session' AND id=sqlc.arg(id);
