-- name: ActiveForm :one
SELECT id,title,fields,success_message FROM commerce.forms WHERE id=$1 AND status='active';
-- name: SaveSubmission :one
SELECT coalesce(commerce.submit_form(sqlc.arg(form_id)::bigint,sqlc.arg(expected_fields)::jsonb,sqlc.arg(values_json)::jsonb,sqlc.arg(email)::text,sqlc.arg(locale)::text,sqlc.arg(client_key)::text),0)::bigint AS id;

-- name: ActiveContactID :one
SELECT id FROM commerce.forms WHERE handle='contact' AND status='active';
