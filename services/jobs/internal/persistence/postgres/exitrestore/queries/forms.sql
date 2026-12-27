-- name: RestoreForms :exec
WITH records AS (SELECT jsonb_array_elements($1::jsonb) AS fact), restored AS (
 INSERT INTO commerce.forms(id,handle,title,fields,notify_emails,success_message,status,create_key,create_digest,created_at,updated_at,revision)
 SELECT f.id,f.handle,f.title,f.fields,f.notify_emails,f.success_message,f.status,f.create_key,f.create_digest,f.created_at,f.updated_at,
   CASE WHEN r.fact->>'definition_digest'=commerce.form_digest(f.title,f.fields) THEN f.revision END
 FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.forms,r.fact) f RETURNING id,revision
)
INSERT INTO commerce.form_versions(form_id,revision,title,fields)
SELECT f.id,CASE WHEN v.revision<f.revision AND v.definition_digest=
    (CASE WHEN v.revision=0 THEN '' ELSE commerce.form_digest(v.title,v.fields) END)
    THEN v.revision END,v.title,v.fields
FROM restored f JOIN records r ON (r.fact->>'id')::bigint=f.id
CROSS JOIN LATERAL jsonb_populate_recordset(NULL::commerce.form_versions,r.fact->'history') v;
-- name: RestoreFormSubmissions :exec
INSERT INTO commerce.form_submissions(id,form_id,revision,client_key,values_json,email_normalized,locale,market_id,created_at,mail_state) SELECT f.id,f.form_id,f.revision,f.client_key,f.values_json,f.email_normalized,f.locale,f.market_id,f.created_at,f.mail_state FROM jsonb_populate_recordset(NULL::commerce.form_submissions,$1::jsonb) AS f;
-- name: ResetFormsSequence :exec
SELECT setval('commerce.forms_id_seq',COALESCE(max(id),1),count(*)>0) FROM commerce.forms;
-- name: ResetFormSubmissionsSequence :exec
SELECT setval('commerce.form_submissions_id_seq',COALESCE(max(id),1),count(*)>0) FROM commerce.form_submissions;
