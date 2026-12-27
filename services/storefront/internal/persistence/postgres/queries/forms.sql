-- name: ActiveForm :one
SELECT id,title,fields,success_message,revision FROM commerce.forms WHERE id=$1 AND status='active';
-- name: SaveSubmission :one
SELECT coalesce(commerce.submit_form(sqlc.arg(form_id)::bigint,sqlc.arg(revision)::bigint,sqlc.arg(values_json)::jsonb,sqlc.arg(email)::text,sqlc.arg(locale)::text,sqlc.arg(client_key)::text),0)::bigint AS id;

-- name: ActiveContactID :one
SELECT id FROM commerce.forms WHERE handle='contact' AND status='active';

-- name: SubmissionReceipt :one
SELECT coalesce(commerce.form_receipt(sqlc.arg(form_id)::bigint,sqlc.arg(revision)::bigint,sqlc.arg(values_json)::jsonb,sqlc.arg(locale)::text,sqlc.arg(client_key)::text),0)::bigint AS id;
