-- name: LockTeamStore :one
SELECT singleton FROM stores WHERE singleton FOR UPDATE;

-- name: IsTeamOwner :one
-- Only an active owner manages the team.
SELECT EXISTS(SELECT 1 FROM memberships WHERE user_id=$1 AND role='owner' AND suspended_at IS NULL)::boolean;

-- name: TeamEmailAlreadyMember :one
SELECT EXISTS(SELECT 1 FROM users u WHERE u.email=$1 AND
 (EXISTS(SELECT 1 FROM memberships m WHERE m.user_id=u.id)
 OR EXISTS(SELECT 1 FROM team_members m WHERE m.user_id=u.id)))::boolean;

-- name: RevokePreviousInvitations :exec
UPDATE team_invitations SET revoked_at=$2 WHERE email=$1 AND accepted_at IS NULL AND revoked_at IS NULL;

-- name: CreateTeamInvitation :one
INSERT INTO team_invitations(email,role,grants,token_hash,expires_at,created_by,role_id)
VALUES($1,$2,$3,$4,$5,$6,$7) RETURNING id;

-- name: GetTeamInvitationByToken :one
SELECT * FROM team_invitations WHERE token_hash=$1;

-- name: TeamUserEmail :one
SELECT email FROM users WHERE id=$1;

-- name: GetTeamMember :one
SELECT * FROM team_members WHERE user_id=$1;

-- name: GetTeamMemberAccess :one
-- One read per request: the member and, for a custom role, its current
-- selection, so a role edit applies on the member's next request.
SELECT m.role,m.grants,(m.suspended_at IS NOT NULL)::boolean AS suspended,
 COALESCE(r.name,'')::text AS role_name,COALESCE(r.permissions,'{}')::text[] AS role_permissions
FROM team_members m LEFT JOIN team_roles r ON r.id=m.role_id
WHERE m.user_id=$1;

-- name: InsertTeamMember :one
INSERT INTO team_members(user_id,role,grants,role_id) VALUES($1,$2,$3,$4) RETURNING *;

-- name: ConsumeTeamInvitation :exec
UPDATE team_invitations SET accepted_by=$2,accepted_at=$3 WHERE id=$1;

-- name: ListTeamMembers :many
SELECT u.id AS user_id,u.name,u.email,m.role,'{}'::text[] AS grants,m.revision,(m.suspended_at IS NOT NULL)::boolean AS suspended,m.created_at,
 NULL::uuid AS role_id,''::text AS role_name
FROM memberships m JOIN users u ON u.id=m.user_id
UNION ALL
SELECT u.id,u.name,u.email,m.role,m.grants,m.revision,(m.suspended_at IS NOT NULL)::boolean,m.created_at,
 m.role_id,COALESCE(r.name,'')::text
FROM team_members m JOIN users u ON u.id=m.user_id
LEFT JOIN team_roles r ON r.id=m.role_id
ORDER BY created_at,user_id;

-- name: ListTeamInvitations :many
SELECT i.id,i.email,i.role,i.grants,i.expires_at,i.role_id,COALESCE(r.name,'')::text AS role_name
FROM team_invitations i LEFT JOIN team_roles r ON r.id=i.role_id
WHERE i.accepted_at IS NULL AND i.revoked_at IS NULL AND i.expires_at>$1 ORDER BY i.created_at,i.id;

-- name: RevokeTeamInvitation :one
UPDATE team_invitations SET revoked_at=$2 WHERE id=$1 AND accepted_at IS NULL AND revoked_at IS NULL RETURNING id;

-- name: UpdateTeamMember :one
UPDATE team_members SET role=$2,grants=$3,role_id=$6,revision=nextval('team_member_revision'),updated_at=$4
WHERE user_id=$1 AND revision=$5 RETURNING *;

-- name: RemoveTeamMember :one
DELETE FROM team_members WHERE user_id=$1 AND revision=$2 RETURNING *;

-- name: ListEmployeeStores :many
SELECT (SELECT store_id FROM public.store_identity) AS id,s.name,m.role,s.created_at,
 EXISTS (SELECT FROM commerce.store_settings t WHERE t.checkout_settings #>> '{onboarding,completed_at}' IS NOT NULL) AS setup_completed,
 COALESCE((SELECT d.host FROM domains d WHERE d.is_primary), '')::text AS primary_host,
 COALESCE((SELECT d.kind = 'platform' FROM domains d WHERE d.is_primary), false)::boolean AS primary_platform
FROM stores s JOIN team_members m ON true WHERE m.user_id=$1 AND m.suspended_at IS NULL
AND NOT EXISTS(SELECT 1 FROM memberships o WHERE o.user_id=m.user_id)
ORDER BY s.created_at;

-- name: GetTeamTarget :one
-- The member a lifecycle change targets: an owner (core memberships) or an
-- employee. A user is never both in one store (TeamEmailAlreadyMember).
SELECT role,revision,(suspended_at IS NOT NULL)::boolean AS suspended FROM memberships WHERE memberships.user_id=$1
UNION ALL
SELECT role,revision,(suspended_at IS NOT NULL)::boolean FROM team_members WHERE team_members.user_id=$1
LIMIT 1;

-- name: OtherActiveOwners :one
SELECT count(*) FROM memberships WHERE user_id<>$1 AND suspended_at IS NULL;

-- name: SetOwnerSuspension :execrows
-- suspended_at NULL reactivates; the row must be in the opposite state.
UPDATE memberships SET suspended_at=sqlc.narg(suspended_at),revision=nextval('membership_revision')
WHERE user_id=sqlc.arg(user_id) AND revision=sqlc.arg(revision)
AND (suspended_at IS NULL)=(sqlc.narg(suspended_at)::timestamptz IS NOT NULL);

-- name: SetEmployeeSuspension :execrows
UPDATE team_members SET suspended_at=sqlc.narg(suspended_at),revision=nextval('team_member_revision'),updated_at=sqlc.arg(updated_at)
WHERE user_id=sqlc.arg(user_id) AND revision=sqlc.arg(revision)
AND (suspended_at IS NULL)=(sqlc.narg(suspended_at)::timestamptz IS NOT NULL);

-- name: RemoveOwner :execrows
DELETE FROM memberships WHERE user_id=$1 AND revision=$2;

-- name: TeamSeatsInUse :one
-- Staff accounts besides owners that count against the plan's seat limit
-- (billing.md "Plans"): active employees plus open invitations, except one
-- to the given email (re-inviting replaces it).
SELECT ((SELECT count(*) FROM team_members m WHERE m.suspended_at IS NULL)
 + (SELECT count(*) FROM team_invitations i WHERE i.accepted_at IS NULL AND i.revoked_at IS NULL
    AND i.expires_at > now() AND i.email <> sqlc.arg(email)))::bigint AS seats;

-- name: ListTeamRoles :many
SELECT * FROM team_roles  ORDER BY created_at,id;

-- name: GetTeamRole :one
SELECT * FROM team_roles WHERE id=$1;

-- name: CountTeamRoles :one
SELECT count(*) FROM team_roles;

-- name: TeamRoleNameTaken :one
-- Role names are unique per store ignoring case; except_id is the role being renamed.
SELECT EXISTS(SELECT 1 FROM team_roles WHERE lower(name)=lower(sqlc.arg(name)::text)
 AND id IS DISTINCT FROM sqlc.narg(except_id)::uuid)::boolean;

-- name: InsertTeamRole :one
INSERT INTO team_roles(name,description,permissions,created_at,updated_at) VALUES($1,$2,$3,$4,$4) RETURNING *;

-- name: UpdateTeamRole :one
UPDATE team_roles SET name=$2,description=$3,permissions=$4,revision=nextval('team_role_revision'),updated_at=$5
WHERE id=$1 AND revision=$6 RETURNING *;

-- name: DeleteTeamRole :execrows
DELETE FROM team_roles WHERE id=$1 AND revision=$2;

-- name: ListTeamRoleUsage :many
-- Who holds each role: members (suspended ones keep their role) and pending
-- invitations. Built-in roles have a NULL role_id.
SELECT u.role,u.role_id,sum(u.members)::bigint AS members,sum(u.invitations)::bigint AS invitations FROM (
 SELECT m.role,m.role_id,1 AS members,0 AS invitations FROM team_members m
 UNION ALL
 SELECT i.role,i.role_id,0,1 FROM team_invitations i
 WHERE i.accepted_at IS NULL AND i.revoked_at IS NULL AND i.expires_at>$1
) u GROUP BY u.role,u.role_id;

-- name: TeamRoleUsage :one
SELECT (SELECT count(*) FROM team_members m WHERE m.role_id=sqlc.arg(role_id)::uuid)::bigint AS members,
 (SELECT count(*) FROM team_invitations i WHERE i.role_id=sqlc.arg(role_id)::uuid
  AND i.accepted_at IS NULL AND i.revoked_at IS NULL AND i.expires_at>sqlc.arg(now))::bigint AS invitations;

-- name: ReleaseDeadInvitationRole :exec
-- Accepted, revoked and expired invitations must not keep a deleted role alive.
UPDATE team_invitations SET role_id=NULL WHERE role_id=sqlc.arg(role_id)::uuid
AND NOT (accepted_at IS NULL AND revoked_at IS NULL AND expires_at>sqlc.arg(now));
