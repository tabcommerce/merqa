-- name: RestoreForms :exec
INSERT INTO commerce.forms(id,handle,title,fields,notify_emails,success_message,status,create_key,create_digest,created_at,updated_at) SELECT f.id,f.handle,f.title,f.fields,f.notify_emails,f.success_message,f.status,f.create_key,f.create_digest,f.created_at,f.updated_at FROM jsonb_populate_recordset(NULL::commerce.forms,$1::jsonb) AS f;
-- name: RestoreFormSubmissions :exec
INSERT INTO commerce.form_submissions(id,form_id,client_key,values_json,email_normalized,locale,market_id,created_at,mail_state) SELECT f.id,f.form_id,f.client_key,f.values_json,f.email_normalized,f.locale,f.market_id,f.created_at,f.mail_state FROM jsonb_populate_recordset(NULL::commerce.form_submissions,$1::jsonb) AS f;
-- name: ResetFormsSequence :exec
SELECT setval('commerce.forms_id_seq',COALESCE(max(id),1),count(*)>0) FROM commerce.forms;
-- name: ResetFormSubmissionsSequence :exec
SELECT setval('commerce.form_submissions_id_seq',COALESCE(max(id),1),count(*)>0) FROM commerce.form_submissions;
