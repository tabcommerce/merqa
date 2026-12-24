-- name: LockAttachmentOrder :one
SELECT id FROM commerce.orders WHERE id=$1 AND order_state <> 'checkout-draft' FOR UPDATE;

-- name: AttachmentLine :one
SELECT concat_ws(' · ',nullif(title,''),nullif(variant_title,''))::text AS label FROM commerce.order_lines
WHERE order_id=$1 AND id=$2;

-- name: AttachmentReplay :one
SELECT * FROM commerce.order_attachments WHERE request_id=$1;

-- name: AttachmentCurrent :one
SELECT * FROM commerce.order_attachments WHERE order_id=$1 AND id=$2 ORDER BY revision DESC LIMIT 1;

-- name: AttachmentHistory :many
SELECT * FROM commerce.order_attachments WHERE order_id=$1 ORDER BY created_at DESC,revision DESC;

-- name: AttachmentRevision :one
SELECT * FROM commerce.order_attachments WHERE order_id=$1 AND id=$2 AND revision=$3;

-- name: SharedAttachments :many
SELECT * FROM commerce.shared_attachments WHERE order_id=$1 ORDER BY name,id;

-- name: SharedAttachment :one
SELECT * FROM commerce.shared_attachments WHERE order_id=$1 AND id=$2 AND revision=$3;

-- name: AppendAttachment :one
INSERT INTO commerce.order_attachments(id,order_id,line_id,line_title,revision,version,object_id,digest,bytes,filename,mime,name,visible,action,actor,request_id,fingerprint)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17) RETURNING *;
