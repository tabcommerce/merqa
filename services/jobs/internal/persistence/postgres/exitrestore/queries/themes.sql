-- name: LockExitThemeRestorePhase :one
SELECT epoch FROM theme_storage_control WHERE singleton AND phase=sqlc.arg(phase)::text AND epoch=sqlc.arg(epoch)::bigint FOR SHARE;

-- name: RestoreExitThemeLibrary :exec
INSERT INTO themes(id,name,role,version,created_at,updated_at)
SELECT r.id,r.name,r.role,r.version,r.created_at,r.updated_at
FROM jsonb_to_recordset(@facts::jsonb) r(id uuid,name text,role text,version bigint,created_at timestamptz,updated_at timestamptz);

-- name: RestoreExitThemeRevisions :exec
INSERT INTO theme_revisions(id,theme_id,theme_version,predecessor_id,actor_id,source,protocol_version,digest,created_at)
SELECT r.id,r.theme_id,r.version,r.predecessor_id,r.actor_id,r.source,r.protocol_version,decode(r.digest,'hex'),r.created_at
FROM jsonb_to_recordset(@facts::jsonb) r(id uuid,theme_id uuid,version bigint,predecessor_id uuid,actor_id uuid,source text,protocol_version int,digest text,created_at timestamptz);

-- name: RestoreExitThemeCurrentFiles :exec
INSERT INTO theme_files(theme_id,path,sha256,size)
SELECT r.parent,r.path,decode(r.sha256,'hex'),r.size
FROM jsonb_to_recordset(@facts::jsonb) r(parent uuid,path text,sha256 text,size int);

-- name: RestoreExitThemeRevisionFiles :exec
INSERT INTO theme_revision_files(revision_id,path,sha256,size)
SELECT r.parent,r.path,decode(r.sha256,'hex'),r.size
FROM jsonb_to_recordset(@facts::jsonb) r(parent uuid,path text,sha256 text,size int);

-- name: RestoreExitThemeOrigins :exec
INSERT INTO theme_origins(theme_id,source_theme_id,source_revision_id)
SELECT r.theme_id,r.source_theme_id,r.source_revision_id
FROM jsonb_to_recordset(@facts::jsonb) r(theme_id uuid,source_theme_id uuid,source_revision_id uuid);

-- name: RestoreExitThemePublicationSlots :exec
INSERT INTO theme_publication_pins(slot,revision_id)
SELECT r.slot,r.revision_id
FROM jsonb_to_recordset(@facts::jsonb) r(slot text,revision_id uuid);

-- name: RestoreExitThemeProvenance :exec
INSERT INTO theme_exit_provenance(kind,subject_id,starter_digest,starter_version,catalog_entry_id,catalog_release_id)
SELECT r.kind,r.id,decode(r.starter_digest,'hex'),r.starter_version,r.catalog_entry_id,r.catalog_release_id
FROM jsonb_to_recordset(@facts::jsonb) r(kind text,id uuid,starter_digest text,starter_version text,catalog_entry_id uuid,catalog_release_id uuid);

-- name: RestoreExitThemeGenerations :exec
INSERT INTO theme_content_objects(id,kind,sha256,size,verified,protected_until)
SELECT unnest(@ids::uuid[]),'objects',unnest(@hashes::bytea[]),unnest(@sizes::bigint[]),true,clock_timestamp();

-- name: RestoreExitThemeDocuments :exec
INSERT INTO theme_blobs(sha256,body) SELECT unnest(@hashes::bytea[]),unnest(@bodies::bytea[]);

-- name: QuiesceExitThemeEdgeState :exec
-- An offline main role is a saved selection, not a request to purge an edge.
UPDATE edge_cache_state SET purged_generation=generation WHERE singleton;
