-- The instance operator (whoever holds OPERATOR_TOKEN) acts on the app, theme and font catalogs.
-- Deployment devices and audit rows reference it, so it has one ops_staff row; its password hash
-- matches nothing and no session is ever created for it.

-- name: EnsureInstanceOperator :one
INSERT INTO ops_staff(id,email,name,password_hash,role)
VALUES(gen_random_uuid(),'operator@instance.invalid','Instance operator','!','operator')
ON CONFLICT(email) DO UPDATE SET name=ops_staff.name
RETURNING id,email,role;

-- name: InsertOpsAudit :exec
INSERT INTO ops_audit_events(scope,staff_id,staff_email,action,target_type,target_id,reason,changes,outcome,error)
VALUES(@scope,$1,$2,$3,$4,$5,$6,$7,$8,$9);
