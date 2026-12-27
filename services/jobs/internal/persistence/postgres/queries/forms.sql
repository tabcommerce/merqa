-- name: ClaimFormMail :one
UPDATE commerce.form_submissions s SET mail_state='skipped' FROM commerce.forms f WHERE s.id=$1 AND f.id=s.form_id AND s.mail_state='pending'
RETURNING f.notify_emails,s.id;
-- name: FinishFormMail :exec
UPDATE commerce.form_submissions SET mail_state=$2 WHERE id=$1 AND mail_state='skipped';
-- name: ExitFormsPage :many
SELECT (to_jsonb(f)||jsonb_build_object('definition_digest',current_version.definition_digest,'history',coalesce(
 (SELECT jsonb_agg(to_jsonb(v)-'form_id' ORDER BY v.revision)
  FROM commerce.form_versions v WHERE v.form_id=f.id AND v.revision<f.revision),'[]'::jsonb)))::jsonb AS record
 FROM commerce.forms f JOIN commerce.form_versions current_version ON (current_version.form_id,current_version.revision)=(f.id,f.revision)
 WHERE f.id>$1 ORDER BY f.id LIMIT 250;
-- name: ExitFormSubmissionsPage :many
SELECT to_jsonb(s)::jsonb AS record FROM commerce.form_submissions s WHERE id>$1 ORDER BY id LIMIT 250;
