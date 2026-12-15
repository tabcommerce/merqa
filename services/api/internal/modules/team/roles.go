package team

import (
	"context"
	"errors"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	eq "tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

// MaxCustomRoles bounds a store's custom roles.
// ponytail: the roles list is unpaginated in the API and the Team page; raise
// this together with pagination there.
const MaxCustomRoles = 20

var ErrRole = errors.New("a role needs a name of 1 to 60 characters that is not Owner or a built-in role, and a description of up to 200 characters")
var ErrRoleNameTaken = errors.New("another role already has this name")
var ErrRoleLimit = errors.New("a store can have up to 20 custom roles; delete one first")
var ErrRoleInUse = errors.New("this role is in use by members or pending invitations; reassign or remove them first")

// RoleInput is what an owner chooses for a custom role.
type RoleInput struct {
	Name        string
	Description string
	Permissions []string
}

// Role is a built-in or custom role in catalogue terms. Built-in roles have no
// ID or revision; Key is the built-in key, or "custom".
type Role struct {
	ID          uuid.UUID
	Key         string
	Name        string
	Description string
	Builtin     bool
	Permissions []string
	Revision    int64
	Members     int64
	Invitations int64
}

// RoleList is the selectable catalogue and every role of a store.
type RoleList struct {
	Permissions []SelectablePermission
	Roles       []Role
}

// roleSnapshot is what audit keeps of a role.
type roleSnapshot struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Permissions []string `json:"permissions"`
}

func snapshot(r eq.TeamRole) roleSnapshot {
	return roleSnapshot{Name: r.Name, Description: r.Description, Permissions: r.Permissions}
}

func singleLine(text string) bool { return strings.IndexFunc(text, unicode.IsControl) < 0 }

func reservedRoleName(name string) bool {
	lower := strings.ToLower(name)
	if lower == "owner" || lower == "custom" {
		return true
	}
	return slices.ContainsFunc(BuiltinRoles(), func(r BuiltinRole) bool { return strings.ToLower(r.Name) == lower || r.Key == lower })
}

func roleInput(in RoleInput) (RoleInput, error) {
	in.Name, in.Description = strings.TrimSpace(in.Name), strings.TrimSpace(in.Description)
	if n := utf8.RuneCountInString(in.Name); n < 1 || n > 60 || !singleLine(in.Name) || reservedRoleName(in.Name) {
		return in, ErrRole
	}
	if utf8.RuneCountInString(in.Description) > 200 || !singleLine(in.Description) {
		return in, ErrRole
	}
	selection, err := Selection(in.Permissions)
	if err != nil {
		return in, err
	}
	in.Permissions = selection
	return in, nil
}

func customRole(r eq.TeamRole) Role {
	return Role{ID: r.ID, Key: "custom", Name: r.Name, Description: r.Description, Permissions: discountSelection(r.Permissions), Revision: r.Revision}
}

// Roles lists the catalogue, the built-in roles and the store's custom roles
// (oldest first), each with how many members and pending invitations hold it.
func (s *Service) Roles(ctx context.Context, store, actor uuid.UUID) (RoleList, error) {
	out := RoleList{Permissions: Catalogue(), Roles: []Role{}}
	err := s.transaction(ctx, store, actor, true, func(_ pgx.Tx, q *eq.Queries) error {
		roles, err := q.ListTeamRoles(ctx)
		if err != nil {
			return err
		}
		usage, err := q.ListTeamRoleUsage(ctx, s.deps.Now())
		if err != nil {
			return err
		}
		for _, b := range BuiltinRoles() {
			out.Roles = append(out.Roles, Role{Key: b.Key, Name: b.Name, Builtin: true, Permissions: b.Permissions})
		}
		for _, r := range roles {
			out.Roles = append(out.Roles, customRole(r))
		}
		for i := range out.Roles {
			role := &out.Roles[i]
			for _, u := range usage {
				if (role.Builtin && !u.RoleID.Valid && u.Role == role.Key) || (!role.Builtin && u.RoleID.Valid && uuid.UUID(u.RoleID.Bytes) == role.ID) {
					role.Members, role.Invitations = u.Members, u.Invitations
				}
			}
		}
		return nil
	})
	return out, err
}

func nameTaken(ctx context.Context, q *eq.Queries, store uuid.UUID, name string, except pgtype.UUID) error {
	taken, err := q.TeamRoleNameTaken(ctx, eq.TeamRoleNameTakenParams{Name: name, ExceptID: except})
	if err != nil {
		return err
	}
	if taken {
		return ErrRoleNameTaken
	}
	return nil
}

// CreateRole adds a custom role. The store-row lock serializes the limit and
// name checks with every other role change.
func (s *Service) CreateRole(ctx context.Context, store, actor uuid.UUID, in RoleInput) (Role, error) {
	in, err := roleInput(in)
	if err != nil {
		return Role{}, err
	}
	var out Role
	err = s.transaction(ctx, store, actor, true, func(tx pgx.Tx, q *eq.Queries) error {
		count, err := q.CountTeamRoles(ctx)
		if err != nil {
			return err
		}
		if count >= MaxCustomRoles {
			return ErrRoleLimit
		}
		if err = nameTaken(ctx, q, store, in.Name, pgtype.UUID{}); err != nil {
			return err
		}
		row, err := q.InsertTeamRole(ctx, eq.InsertTeamRoleParams{Name: in.Name, Description: in.Description, Permissions: in.Permissions, CreatedAt: s.deps.Now()})
		if err != nil {
			return err
		}
		out = customRole(row)
		return record(ctx, tx, store, actor, "team.role_created", row.ID, snapshot(row))
	})
	if err != nil {
		return Role{}, err
	}
	return out, nil
}

// UpdateRole replaces a custom role's name, description and selection at the
// expected revision. Its members get the new selection on their next request.
func (s *Service) UpdateRole(ctx context.Context, store, actor, id uuid.UUID, in RoleInput, revision int64) (Role, error) {
	in, err := roleInput(in)
	if err != nil {
		return Role{}, err
	}
	var out Role
	err = s.transaction(ctx, store, actor, true, func(tx pgx.Tx, q *eq.Queries) error {
		before, err := q.GetTeamRole(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && before.Revision != revision) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		if err = nameTaken(ctx, q, store, in.Name, pgtype.UUID{Bytes: id, Valid: true}); err != nil {
			return err
		}
		row, err := q.UpdateTeamRole(ctx, eq.UpdateTeamRoleParams{ID: id, Name: in.Name, Description: in.Description, Permissions: in.Permissions, UpdatedAt: s.deps.Now(), Revision: revision})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		out = customRole(row)
		usage, err := q.TeamRoleUsage(ctx, eq.TeamRoleUsageParams{RoleID: id, Now: s.deps.Now()})
		if err != nil {
			return err
		}
		out.Members, out.Invitations = usage.Members, usage.Invitations
		return record(ctx, tx, store, actor, "team.role_updated", id, map[string]roleSnapshot{"before": snapshot(before), "after": snapshot(row)})
	})
	if err != nil {
		return Role{}, err
	}
	return out, nil
}

// DeleteRole removes a custom role nobody holds. Accepted, revoked and expired
// invitations release their reference; a member or a pending invitation refuses it.
func (s *Service) DeleteRole(ctx context.Context, store, actor, id uuid.UUID, revision int64) error {
	return s.transaction(ctx, store, actor, true, func(tx pgx.Tx, q *eq.Queries) error {
		before, err := q.GetTeamRole(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && before.Revision != revision) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		now := s.deps.Now()
		usage, err := q.TeamRoleUsage(ctx, eq.TeamRoleUsageParams{RoleID: id, Now: now})
		if err != nil {
			return err
		}
		if usage.Members > 0 || usage.Invitations > 0 {
			return ErrRoleInUse
		}
		if err = q.ReleaseDeadInvitationRole(ctx, eq.ReleaseDeadInvitationRoleParams{RoleID: id, Now: now}); err != nil {
			return err
		}
		n, err := q.DeleteTeamRole(ctx, eq.DeleteTeamRoleParams{ID: id, Revision: revision})
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrConflict
		}
		return record(ctx, tx, store, actor, "team.role_deleted", id, snapshot(before))
	})
}

// assignedRole checks, under the store lock, that a custom assignment names a
// role of this store. Another store's ID and a role deleted meanwhile look the
// same and both mean the caller's view is stale.
func assignedRole(ctx context.Context, q *eq.Queries, store uuid.UUID, a Assignment) error {
	if a.RoleID == nil {
		return nil
	}
	_, err := q.GetTeamRole(ctx, *a.RoleID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrConflict
	}
	return err
}

func roleRef(a Assignment) pgtype.UUID {
	if a.RoleID == nil {
		return pgtype.UUID{}
	}
	return pgtype.UUID{Bytes: *a.RoleID, Valid: true}
}

func roleID(id pgtype.UUID) *uuid.UUID {
	if !id.Valid {
		return nil
	}
	out := uuid.UUID(id.Bytes)
	return &out
}
