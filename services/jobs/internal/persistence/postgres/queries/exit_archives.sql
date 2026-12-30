-- name: ClaimExitArchive :one
-- Expired builds must go through failure accounting before another claim.
WITH due AS (
    SELECT a.singleton FROM commerce.exit_archives a
    WHERE a.state='requested' AND a.retry_at<=now() AND a.attempts<sqlc.arg(budget)::integer
    ORDER BY a.retry_at FOR UPDATE SKIP LOCKED LIMIT 1
)
UPDATE commerce.exit_archives a SET state='building',
    build_format=coalesce(a.build_format,CASE WHEN a.attempts>0 THEN 2 ELSE sqlc.arg(build_format)::smallint END),
    generation=sqlc.arg(token)::uuid,
    lease_until=clock_timestamp()+sqlc.arg(lease_seconds)::integer*interval '1 second',attempts=a.attempts+1
FROM due
RETURNING (SELECT store_id FROM public.store_identity) AS store_id,a.request_id,a.attempts,coalesce(a.build_format,2)::smallint AS build_format;

-- name: RecordExitArchivePuts :execrows
-- Intent before bytes: each page of objects is recorded, and the
-- lease extended over the bounded upload, in one statement. No row means the
-- lease was lost and nothing may be sent.
WITH lease AS (
    UPDATE commerce.exit_archives a SET lease_until=CASE WHEN sqlc.arg(first_page)::boolean
        THEN clock_timestamp()+sqlc.arg(upload_seconds)::integer*interval '1 second' ELSE a.lease_until END
    WHERE a.generation=sqlc.arg(token)::uuid AND a.state='building' AND a.lease_until>clock_timestamp()
    RETURNING a.generation,a.lease_until
)
INSERT INTO commerce.exit_archive_objects(generation,name,bytes,sha256,gc_after)
SELECT l.generation,unnest(sqlc.arg(names)::text[]),unnest(sqlc.arg(sizes)::bigint[]),unnest(sqlc.arg(digests)::bytea[]),l.lease_until+interval '2 minutes'
FROM lease l;

-- name: CheckExitArchivePuts :one
-- Jobs has no UPDATE grant on the names, sizes or digests. An unexpired
-- generation cannot be collected while its immutable receipts are checked.
SELECT count(*)::integer FROM commerce.exit_archive_objects o
JOIN (SELECT unnest(sqlc.arg(names)::text[]) AS name,unnest(sqlc.arg(sizes)::bigint[]) AS bytes,
             unnest(sqlc.arg(digests)::bytea[]) AS sha256) expected USING(name,bytes,sha256)
WHERE generation=sqlc.arg(token)::uuid;

-- name: PublishExitArchive :execrows
-- Only the unexpired holder of the current generation publishes. Erasure,
-- a newer request and a later claim all replace the generation first.
-- Publishing ends this generation's uploads, so its objects no longer need
-- the in-flight grace once the slot lets go of them. Counts those objects.
WITH published AS (
    UPDATE commerce.exit_archives a SET state='ready',verified_generation=a.generation,lease_until=NULL,manifest_sha256=sqlc.arg(manifest_sha256)::bytea,
        archive_bytes=sqlc.arg(archive_bytes)::bigint,archive_files=sqlc.arg(archive_files)::integer,
        ready_at=clock_timestamp(),expires_at=clock_timestamp()+sqlc.arg(keep_seconds)::integer*interval '1 second'
    WHERE a.generation=sqlc.arg(token)::uuid AND a.state='building' AND a.lease_until>clock_timestamp()
      AND (SELECT count(*)=sqlc.arg(archive_files)::integer AND sum(o.bytes)=sqlc.arg(archive_bytes)::bigint
           AND bool_or(o.name='manifest.json' AND o.sha256=sqlc.arg(manifest_sha256)::bytea)
           FROM commerce.exit_archive_objects o WHERE o.generation=a.generation)
    RETURNING a.generation
)
UPDATE commerce.exit_archive_objects o SET gc_after=now()
FROM published p WHERE o.generation=p.generation;

-- name: ReleaseExitArchive :execrows
-- Serialize crash recovery and normal completion on the same slot. Only a
-- live holder can refund an attempt. A successor never inherits that right.
WITH due AS (
    SELECT a.singleton, a.attempts >= sqlc.arg(budget)::integer AS exhausted,
        sqlc.arg(refund)::boolean AND NOT sqlc.arg(recover_expired)::boolean
            AND a.lease_until>clock_timestamp() AS interrupted
    FROM commerce.exit_archives a
    WHERE (sqlc.arg(recover_expired)::boolean AND (
        (a.state='building' AND a.lease_until<=clock_timestamp()) OR
        (a.state='requested' AND a.attempts>=sqlc.arg(budget)::integer)))
       OR (NOT sqlc.arg(recover_expired)::boolean AND a.state='building'
           AND a.generation=sqlc.arg(token)::uuid)
    FOR UPDATE
)
UPDATE commerce.exit_archives a SET
    state=CASE WHEN due.exhausted AND NOT due.interrupted THEN 'withdrawn' ELSE 'requested' END,
    reason=CASE WHEN due.exhausted AND NOT due.interrupted THEN 'failed' ELSE '' END,
    attempts=CASE WHEN due.interrupted THEN greatest(a.attempts-1,0) ELSE a.attempts END,
    generation=NULL,lease_until=NULL,
    retry_at=clock_timestamp()+CASE WHEN due.interrupted OR due.exhausted THEN interval '0 seconds'
        ELSE interval '30 seconds' * (1 << greatest(0,least(a.attempts-1, 6))) END
FROM due WHERE a.singleton=due.singleton;

-- name: RevokeExitArchives :exec
-- Runs inside the erasing transaction. A generated archive is withdrawn; a
-- request still being built starts again from a snapshot taken after the
-- erasure commits. The slot row is created if absent so that an owner request
-- arriving before that commit waits for it instead of snapshotting old rows.
INSERT INTO commerce.exit_archives AS a (request_id,state,reason)
VALUES (gen_random_uuid(),'withdrawn','erasure')
ON CONFLICT (singleton) DO UPDATE SET
    state=CASE WHEN a.state IN ('requested','building') THEN 'requested' ELSE 'withdrawn' END,
    reason=CASE WHEN a.state IN ('requested','building') THEN '' WHEN a.state='ready' THEN 'erasure' ELSE a.reason END,
    attempts=CASE WHEN a.state='building' THEN greatest(a.attempts-1,0) ELSE a.attempts END,
    retry_at=CASE WHEN a.state='building' THEN now() ELSE a.retry_at END,
    generation=NULL,lease_until=NULL,manifest_sha256=NULL,archive_bytes=NULL,archive_files=NULL,ready_at=NULL,expires_at=NULL;

-- name: ExpireExitArchives :execrows
UPDATE commerce.exit_archives SET state='withdrawn',reason='expired',generation=NULL,
    manifest_sha256=NULL,archive_bytes=NULL,archive_files=NULL,ready_at=NULL,expires_at=NULL
WHERE state='ready' AND expires_at<=now();

-- name: PickExitArchiveGarbage :many
-- One generation that no slot holds any longer, after every upload that
-- could still be writing to it has passed its deadline. The claim hides the
-- batch from other workers for two minutes; an unconfirmed deletion returns.
WITH victim AS (
    SELECT o.generation FROM commerce.exit_archive_objects o
    WHERE o.gc_after<=now() AND NOT EXISTS (
        SELECT FROM commerce.exit_archives a WHERE a.generation=o.generation)
    ORDER BY o.gc_after LIMIT 1
), batch AS (
    SELECT o.generation,o.name FROM commerce.exit_archive_objects o
    JOIN victim v ON o.generation=v.generation
    WHERE o.gc_after<=now() ORDER BY o.name FOR UPDATE OF o SKIP LOCKED LIMIT 64
)
UPDATE commerce.exit_archive_objects o SET gc_after=now()+interval '2 minutes'
FROM batch b WHERE o.generation=b.generation AND o.name=b.name
RETURNING (SELECT store_id FROM public.store_identity) AS store_id,o.generation,o.name;

-- name: AckExitArchiveGarbage :execrows
-- Forget only objects whose deletion the store confirmed, and only while
-- their generation is still unreferenced.
DELETE FROM commerce.exit_archive_objects o
WHERE o.generation=sqlc.arg(generation)::uuid AND o.name=ANY(sqlc.arg(names)::text[])
  AND NOT EXISTS (SELECT FROM commerce.exit_archives a WHERE a.generation=o.generation);
