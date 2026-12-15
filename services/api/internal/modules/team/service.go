package team

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"net/mail"
	"strings"
	"tabcommerce.io/api/internal/modules/accounts"
	core "tabcommerce.io/api/internal/persistence/postgres/sqlc"
	eq "tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"time"
)

var ErrForbidden = errors.New("team action is not permitted")
var ErrInvitation = errors.New("invitation is invalid or no longer available")
var ErrConflict = errors.New("team changed; reload before trying again")
var ErrSelf = errors.New("you can't suspend or remove yourself")
var ErrLastOwner = errors.New("a store needs at least one active owner")
var ErrSeatLimit = errors.New("your plan's staff limit is reached; upgrade in Billing or remove a staff account first")

// seats reads the plan's limit outside any transaction; check enforces it inside one.
func (s *Service) seats(ctx context.Context, store uuid.UUID) (func(context.Context, *eq.Queries, string) error, error) {
	if s.deps.SeatLimit == nil {
		return func(context.Context, *eq.Queries, string) error { return nil }, nil
	}
	limit, limited, err := s.deps.SeatLimit(ctx, store)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, q *eq.Queries, email string) error {
		if !limited {
			return nil
		}
		used, err := q.TeamSeatsInUse(ctx, email)
		if err != nil {
			return err
		}
		if used >= limit {
			return ErrSeatLimit
		}
		return nil
	}, nil
}

type Deps struct {
	DB  *pgxpool.Pool
	Now func() time.Time
	// SeatLimit is the store's plan seat limit (billing.md "Plans"); limited false is
	// unlimited. Nil (no billing) is unlimited. It may call the billing provider, so it
	// runs before the transaction.
	SeatLimit func(context.Context, uuid.UUID) (limit int64, limited bool, err error)
}
type Service struct{ deps Deps }

func New(d Deps) *Service { return &Service{deps: d} }

// Assignment is what a member or invitation is given: a built-in role with its
// optional grants, or role "custom" with the ID of one of the store's roles.
type Assignment struct {
	Role   string     `json:"role"`
	RoleID *uuid.UUID `json:"role_id,omitempty"`
	Grants []string   `json:"grants"`
}
type Invitation struct {
	ID        uuid.UUID `json:"id"`
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
}

// assignment validates the shape; that a custom role exists in the store is
// checked under the store lock (assignedRole).
func assignment(a Assignment) (Assignment, error) {
	if a.Role == "custom" {
		// A custom role's refund and delete permissions are part of its selection.
		if a.RoleID == nil || len(a.Grants) > 0 {
			return a, ErrInvalidPermissions
		}
	} else {
		if a.RoleID != nil || !EmployeeRole(a.Role) {
			return a, ErrInvalidPermissions
		}
		if _, err := Permissions(a.Role, a.Grants); err != nil {
			return a, err
		}
	}
	if a.Grants == nil {
		a.Grants = []string{}
	}
	return a, nil
}
func tokenHash(token string) []byte { sum := sha256.Sum256([]byte(token)); return sum[:] }
func (s *Service) transaction(ctx context.Context, store, actor uuid.UUID, owner bool, fn func(pgx.Tx, *eq.Queries) error) error {
	tx, err := s.deps.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	q := eq.New(tx)
	if _, err = q.LockTeamStore(ctx); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrForbidden
		}
		return err
	}
	if owner {
		ok, err := q.IsTeamOwner(ctx, actor)
		if err != nil {
			return err
		}
		if !ok {
			return ErrForbidden
		}
	}
	if err = fn(tx, q); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
func record(ctx context.Context, tx pgx.Tx, store, actor uuid.UUID, action string, id uuid.UUID, changes any) error {
	data, err := json.Marshal(changes)
	if err != nil {
		return err
	}
	return core.New(tx).InsertAuditEvent(ctx, core.InsertAuditEventParams{UserID: pgtype.UUID{Bytes: actor, Valid: true}, Action: action, ResourceType: "team", ResourceID: id.String(), Changes: data, Outcome: "succeeded"})
}
func (s *Service) Invite(ctx context.Context, store, actor uuid.UUID, email string, a Assignment) (Invitation, error) {
	a, err := assignment(a)
	if err != nil {
		return Invitation{}, err
	}
	email = accounts.NormalizeEmail(email)
	parsed, err := mail.ParseAddress(email)
	if err != nil || parsed.Address != email || len(email) > 254 || strings.ContainsAny(email, "\r\n") {
		return Invitation{}, ErrInvitation
	}
	raw := make([]byte, 32)
	if _, err = rand.Read(raw); err != nil {
		return Invitation{}, err
	}
	out := Invitation{Token: base64.RawURLEncoding.EncodeToString(raw), ExpiresAt: s.deps.Now().Add(7 * 24 * time.Hour)}
	check, err := s.seats(ctx, store)
	if err != nil {
		return Invitation{}, err
	}
	err = s.transaction(ctx, store, actor, true, func(tx pgx.Tx, q *eq.Queries) error {
		exists, err := q.TeamEmailAlreadyMember(ctx, email)
		if err != nil {
			return err
		}
		if exists {
			return ErrConflict
		}
		if err := check(ctx, q, email); err != nil {
			return err
		}
		if err := assignedRole(ctx, q, store, a); err != nil {
			return err
		}
		if err = q.RevokePreviousInvitations(ctx, eq.RevokePreviousInvitationsParams{Email: email, RevokedAt: pgtype.Timestamptz{Time: s.deps.Now(), Valid: true}}); err != nil {
			return err
		}
		out.ID, err = q.CreateTeamInvitation(ctx, eq.CreateTeamInvitationParams{Email: email, Role: a.Role, Grants: a.Grants, TokenHash: tokenHash(out.Token), ExpiresAt: out.ExpiresAt, CreatedBy: actor, RoleID: roleRef(a)})
		if err != nil {
			return err
		}
		return record(ctx, tx, store, actor, "team.invited", out.ID, a)
	})
	if err != nil {
		return Invitation{}, err
	}
	return out, nil
}

// Invited reports whether token is a pending invitation sent to email.
func (s *Service) Invited(ctx context.Context, email, token string) (bool, error) {
	if len(token) != 43 {
		return false, nil
	}
	invite, err := eq.New(s.deps.DB).GetTeamInvitationByToken(ctx, tokenHash(token))
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return invite.Email == email && !invite.RevokedAt.Valid && !invite.AcceptedBy.Valid && invite.ExpiresAt.After(s.deps.Now()), nil
}

func (s *Service) Accept(ctx context.Context, user uuid.UUID, token string) (uuid.UUID, error) {
	if len(token) != 43 {
		return uuid.Nil, ErrInvitation
	}
	q := eq.New(s.deps.DB)
	store, err := q.InstanceID(ctx)
	if err != nil {
		return uuid.Nil, err
	}
	_, err = q.GetTeamInvitationByToken(ctx, tokenHash(token))
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, ErrInvitation
	}
	if err != nil {
		return uuid.Nil, err
	}
	err = s.transaction(ctx, store, user, false, func(tx pgx.Tx, q *eq.Queries) error {
		current, err := q.GetTeamInvitationByToken(ctx, tokenHash(token))
		if err != nil {
			return err
		}
		email, err := q.TeamUserEmail(ctx, user)
		if err != nil {
			return err
		}
		if email != current.Email || current.RevokedAt.Valid {
			return ErrInvitation
		}
		if current.AcceptedBy.Valid {
			if uuid.UUID(current.AcceptedBy.Bytes) != user {
				return ErrInvitation
			}
			_, err = q.GetTeamMember(ctx, user)
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrInvitation
			}
			return err
		}
		if !current.ExpiresAt.After(s.deps.Now()) {
			return ErrInvitation
		}
		exists, err := q.TeamEmailAlreadyMember(ctx, email)
		if err != nil {
			return err
		}
		if exists {
			return ErrConflict
		}
		granted := Assignment{Role: current.Role, RoleID: roleID(current.RoleID), Grants: current.Grants}
		// The invitation's role is read again under the lock: a custom role must still exist.
		if _, err = assignment(granted); err != nil {
			return ErrInvitation
		}
		if err = assignedRole(ctx, q, store, granted); err != nil {
			if errors.Is(err, ErrConflict) {
				return ErrInvitation
			}
			return err
		}
		if _, err = q.InsertTeamMember(ctx, eq.InsertTeamMemberParams{UserID: user, Role: current.Role, Grants: current.Grants, RoleID: current.RoleID}); err != nil {
			return err
		}
		if err = q.ConsumeTeamInvitation(ctx, eq.ConsumeTeamInvitationParams{ID: current.ID, AcceptedBy: pgtype.UUID{Bytes: user, Valid: true}, AcceptedAt: pgtype.Timestamptz{Time: s.deps.Now(), Valid: true}}); err != nil {
			return err
		}
		return record(ctx, tx, store, user, "team.accepted", current.ID, granted)
	})
	if err != nil {
		return uuid.Nil, err
	}
	return store, nil
}

func (s *Service) Update(ctx context.Context, store, actor, user uuid.UUID, a Assignment, revision int64) error {
	a, err := assignment(a)
	if err != nil {
		return err
	}
	return s.transaction(ctx, store, actor, true, func(tx pgx.Tx, q *eq.Queries) error {
		before, err := q.GetTeamMember(ctx, user)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		if err = assignedRole(ctx, q, store, a); err != nil {
			return err
		}
		_, err = q.UpdateTeamMember(ctx, eq.UpdateTeamMemberParams{UserID: user, Role: a.Role, Grants: a.Grants, UpdatedAt: s.deps.Now(), Revision: revision, RoleID: roleRef(a)})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		return record(ctx, tx, store, actor, "team.updated", user, map[string]any{"before": Assignment{Role: before.Role, RoleID: roleID(before.RoleID), Grants: before.Grants}, "after": a})
	})
}

// target loads the member a lifecycle change acts on and applies the guards
// in contract order (packages/contracts/team.md "Suspension"); the revision is
// checked by the conditional write that follows.
func target(ctx context.Context, q *eq.Queries, store, actor, user uuid.UUID, deactivates bool) (eq.GetTeamTargetRow, error) {
	t, err := q.GetTeamTarget(ctx, user)
	if errors.Is(err, pgx.ErrNoRows) {
		return t, ErrConflict
	}
	if err != nil {
		return t, err
	}
	if deactivates && t.Role == "owner" && !t.Suspended {
		others, err := q.OtherActiveOwners(ctx, user)
		if err != nil {
			return t, err
		}
		if others == 0 {
			return t, ErrLastOwner
		}
	}
	if user == actor {
		return t, ErrSelf
	}
	return t, nil
}

// Remove deletes an owner or employee at the expected revision.
func (s *Service) Remove(ctx context.Context, store, actor, user uuid.UUID, revision int64) error {
	return s.transaction(ctx, store, actor, true, func(tx pgx.Tx, q *eq.Queries) error {
		t, err := target(ctx, q, store, actor, user, true)
		if err != nil {
			return err
		}
		removed := Assignment{Role: t.Role, Grants: []string{}}
		if t.Role == "owner" {
			n, err := q.RemoveOwner(ctx, eq.RemoveOwnerParams{UserID: user, Revision: revision})
			if err != nil {
				return err
			}
			if n == 0 {
				return ErrConflict
			}
		} else {
			before, err := q.RemoveTeamMember(ctx, eq.RemoveTeamMemberParams{UserID: user, Revision: revision})
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrConflict
			}
			if err != nil {
				return err
			}
			removed.Grants, removed.RoleID = before.Grants, roleID(before.RoleID)
		}
		return record(ctx, tx, store, actor, "team.removed", user, removed)
	})
}

// Suspend keeps the member's role and grants but refuses them store access
// from their next request.
func (s *Service) Suspend(ctx context.Context, store, actor, user uuid.UUID, revision int64) error {
	return s.setSuspended(ctx, store, actor, user, revision, true)
}

// Reactivate restores a suspended member's access with the same role and grants.
func (s *Service) Reactivate(ctx context.Context, store, actor, user uuid.UUID, revision int64) error {
	return s.setSuspended(ctx, store, actor, user, revision, false)
}

func (s *Service) setSuspended(ctx context.Context, store, actor, user uuid.UUID, revision int64, suspend bool) error {
	check := func(context.Context, *eq.Queries, string) error { return nil }
	if !suspend {
		var err error
		if check, err = s.seats(ctx, store); err != nil {
			return err
		}
	}
	return s.transaction(ctx, store, actor, true, func(tx pgx.Tx, q *eq.Queries) error {
		t, err := target(ctx, q, store, actor, user, suspend)
		if err != nil {
			return err
		}
		if !suspend && t.Role != "owner" {
			if err := check(ctx, q, ""); err != nil {
				return err
			}
		}
		now := s.deps.Now()
		at := pgtype.Timestamptz{Time: now, Valid: suspend}
		var n int64
		if t.Role == "owner" {
			n, err = q.SetOwnerSuspension(ctx, eq.SetOwnerSuspensionParams{SuspendedAt: at, UserID: user, Revision: revision})
		} else {
			n, err = q.SetEmployeeSuspension(ctx, eq.SetEmployeeSuspensionParams{SuspendedAt: at, UpdatedAt: now, UserID: user, Revision: revision})
		}
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrConflict
		}
		action := "team.reactivated"
		if suspend {
			action = "team.suspended"
		}
		return record(ctx, tx, store, actor, action, user, map[string]string{"role": t.Role})
	})
}
func (s *Service) Revoke(ctx context.Context, store, actor, id uuid.UUID) error {
	return s.transaction(ctx, store, actor, true, func(tx pgx.Tx, q *eq.Queries) error {
		_, err := q.RevokeTeamInvitation(ctx, eq.RevokeTeamInvitationParams{ID: id, RevokedAt: pgtype.Timestamptz{Time: s.deps.Now(), Valid: true}})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		return record(ctx, tx, store, actor, "team.revoked", id, struct{}{})
	})
}
