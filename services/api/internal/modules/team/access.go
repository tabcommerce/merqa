package team

import (
	"context"
	"errors"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/api/internal/modules/accounts"
	"tabcommerce.io/api/internal/modules/stores"
	core "tabcommerce.io/api/internal/persistence/postgres/sqlc"
	eq "tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"time"
)

func (s *Service) Resolve(ctx context.Context, user, store uuid.UUID) (accounts.Access, error) {
	return s.ResolveOn(ctx, s.deps.DB, user, store)
}

// ResolveOn reuses the caller's transaction instead of acquiring a second connection.
func (s *Service) ResolveOn(ctx context.Context, db core.DBTX, user, store uuid.UUID) (accounts.Access, error) {
	access := accounts.Access{UserID: user}
	member, err := eq.New(db).GetTeamMemberAccess(ctx, user)
	if errors.Is(err, pgx.ErrNoRows) {
		return access, nil
	}
	if err != nil || member.Suspended {
		return access, err
	}
	var permissions []string
	if member.Role == "custom" {
		// The role's selection as it is now; a key outside the catalogue fails closed.
		permissions, err = CustomPermissions(member.RolePermissions)
	} else {
		permissions, err = Permissions(member.Role, member.Grants)
	}
	if err != nil {
		return access, err
	}
	access.StoreID = store
	access.Role = member.Role
	access.RoleName = member.RoleName
	access.Permissions = permissions
	return access, nil
}
func (s *Service) Stores(ctx context.Context, user uuid.UUID, origin stores.Origin) ([]stores.Summary, error) {
	rows, err := eq.New(s.deps.DB).ListEmployeeStores(ctx, user)
	if err != nil {
		return nil, err
	}
	out := make([]stores.Summary, 0, len(rows))
	for _, r := range rows {
		out = append(out, stores.Summary{SetupCompleted: r.SetupCompleted, ID: r.ID, Name: r.Name, Role: r.Role, CreatedAt: r.CreatedAt, StorefrontURL: origin.StorefrontURL(r.PrimaryHost, r.PrimaryPlatform)})
	}
	return out, nil
}

// Member is one owner or employee. RoleID and RoleName are set for a custom role.
type Member struct {
	UserID   uuid.UUID
	Name     string
	Email    string
	Role     string
	RoleID   *uuid.UUID
	RoleName string
	Grants   []string
	Revision int64
	Status   string
}
type PendingInvitation struct {
	ID    uuid.UUID
	Email string
	Assignment
	RoleName  string
	ExpiresAt time.Time
}
type Roster struct {
	Members     []Member
	Invitations []PendingInvitation
}

func (s *Service) List(ctx context.Context, store, actor uuid.UUID) (Roster, error) {
	out := Roster{Members: []Member{}, Invitations: []PendingInvitation{}}
	err := s.transaction(ctx, store, actor, true, func(_ pgx.Tx, q *eq.Queries) error {
		members, err := q.ListTeamMembers(ctx)
		if err != nil {
			return err
		}
		invitations, err := q.ListTeamInvitations(ctx, s.deps.Now())
		if err != nil {
			return err
		}
		for _, m := range members {
			status := "active"
			if m.Suspended {
				status = "suspended"
			}
			out.Members = append(out.Members, Member{UserID: m.UserID, Name: m.Name, Email: m.Email, Role: m.Role, RoleID: roleID(m.RoleID), RoleName: m.RoleName, Grants: m.Grants, Revision: m.Revision, Status: status})
		}
		for _, i := range invitations {
			out.Invitations = append(out.Invitations, PendingInvitation{ID: i.ID, Email: i.Email, Assignment: Assignment{Role: i.Role, RoleID: roleID(i.RoleID), Grants: i.Grants}, RoleName: i.RoleName, ExpiresAt: i.ExpiresAt})
		}
		return nil
	})
	return out, err
}
