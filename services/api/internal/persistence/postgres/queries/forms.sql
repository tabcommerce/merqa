-- name: CreateForm :one
INSERT INTO commerce.forms(handle,title,fields,notify_emails,success_message,status,create_key,create_digest) VALUES($1,$2,$3,$4,$5,$6,$7,$8) ON CONFLICT(create_key) DO UPDATE SET create_key=excluded.create_key WHERE commerce.forms.create_digest=excluded.create_digest RETURNING *;
-- name: UpdateForm :one
UPDATE commerce.forms SET handle=$2,title=$3,fields=$4,notify_emails=$5,success_message=$6,status=$7,updated_at=now() WHERE id=$1 AND updated_at=sqlc.arg(expected_updated_at) RETURNING *;
-- name: DeleteForm :execrows
DELETE FROM commerce.forms WHERE id=$1 AND updated_at=sqlc.arg(expected_updated_at);
-- name: GetForm :one
SELECT * FROM commerce.forms WHERE id=$1;
-- name: ListForms :many
SELECT * FROM commerce.forms WHERE (sqlc.arg(status_filter)::text='' OR status=sqlc.arg(status_filter)) AND (strpos(lower(title),lower(sqlc.arg(search)::text))>0 OR strpos(lower(handle),lower(sqlc.arg(search)::text))>0) ORDER BY id DESC LIMIT sqlc.arg(page_size) OFFSET sqlc.arg(page_offset);
-- name: ListFormSubmissions :many
SELECT * FROM commerce.form_submissions WHERE form_id=$1 AND (sqlc.arg(before_id)::bigint=0 OR id<sqlc.arg(before_id)) ORDER BY id DESC LIMIT sqlc.arg(page_size);
-- name: HistoricalFormKeys :many
SELECT DISTINCT jsonb_object_keys(values_json)::text AS field_key FROM commerce.form_submissions WHERE form_id=$1 AND revision=0 ORDER BY 1;
-- name: SubmissionDefinitions :many
SELECT v.* FROM commerce.form_versions v
WHERE v.form_id=$1 AND v.revision>0 AND EXISTS (
 SELECT FROM commerce.form_submissions s WHERE s.form_id=v.form_id AND s.revision=v.revision)
ORDER BY v.revision DESC;

-- name: CountForms :one
SELECT count(*) FROM commerce.forms WHERE (sqlc.arg(status_filter)::text='' OR status=sqlc.arg(status_filter)) AND (strpos(lower(title),lower(sqlc.arg(search)::text))>0 OR strpos(lower(handle),lower(sqlc.arg(search)::text))>0);
-- name: AdminFormSubmissions :many
SELECT * FROM commerce.form_submissions WHERE form_id=sqlc.arg(form_id) AND (sqlc.arg(submission_id)::bigint=0 OR id=sqlc.arg(submission_id)) AND strpos(lower(values_json::text),lower(sqlc.arg(search)::text))>0 ORDER BY id DESC LIMIT sqlc.arg(page_size) OFFSET sqlc.arg(page_offset);
-- name: CountAdminFormSubmissions :one
SELECT count(*) FROM commerce.form_submissions WHERE form_id=sqlc.arg(form_id) AND (sqlc.arg(submission_id)::bigint=0 OR id=sqlc.arg(submission_id)) AND strpos(lower(values_json::text),lower(sqlc.arg(search)::text))>0;
-- name: FormActivity :one
SELECT count(*) AS submissions,coalesce(max(created_at),'1970-01-01'::timestamptz)::timestamptz AS last_at FROM commerce.form_submissions WHERE form_id=$1;
