package team

import (
	"context"
	"errors"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"slices"
	"strings"
	"tabcommerce.io/platform/pgtest"
	"testing"
	"time"
)

func teamUser(t *testing.T, db *pgxpool.Pool) uuid.UUID {
	t.Helper()
	id := uuid.New()
	_, err := db.Exec(context.Background(), `INSERT INTO users(id,email,name,password_hash) VALUES($1,$2,'Team test','fixture')`, id, id.String()+"@example.test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Exec(context.Background(), `DELETE FROM users WHERE id=$1`, id) })
	return id
}
func TestInvitationLifecycle(t *testing.T) {
	ctx := context.Background()
	db := pgtest.Pool(t)
	owner := teamUser(t, db)
	employee := teamUser(t, db)
	wrong := teamUser(t, db)
	store := pgtest.Store(t, db)
	if _, err := db.Exec(ctx, `INSERT INTO memberships(user_id,role) VALUES($1,'owner')`, owner); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	s := New(Deps{DB: db, Now: func() time.Time { return now }})
	invite, err := s.Invite(ctx, store, owner, "  "+strings.ToUpper(employee.String()+"@example.test")+"  ", Assignment{Role: "staff"})
	if err != nil || len(invite.Token) != 43 || invite.ID == uuid.Nil {
		t.Fatalf("one-time invite: %+v %v", invite, err)
	}
	if _, err = s.Accept(ctx, wrong, invite.Token); !errors.Is(err, ErrInvitation) {
		t.Fatalf("wrong email consumed invitation: %v", err)
	}
	accepted, err := s.Accept(ctx, employee, invite.Token)
	if err != nil || accepted != store {
		t.Fatalf("accept: %s %v", accepted, err)
	}
	if again, err := s.Accept(ctx, employee, invite.Token); err != nil || again != store {
		t.Fatalf("idempotent accept: %s %v", again, err)
	}
	var count int
	if err = db.QueryRow(ctx, `SELECT count(*) FROM team_members WHERE user_id=$1`, employee).Scan(&count); err != nil || count != 1 {
		t.Fatalf("membership: %d %v", count, err)
	}
	var audit string
	if err = db.QueryRow(ctx, `SELECT coalesce(string_agg(changes::text,''),'') FROM audit_events WHERE true`).Scan(&audit); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(audit, invite.Token) {
		t.Fatal("audit leaked invitation token")
	}

	revision := func() int64 {
		t.Helper()
		var v int64
		if err := db.QueryRow(ctx, `SELECT revision FROM team_members WHERE user_id=$1`, employee).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	originalRevision := revision()
	if err = s.Update(ctx, store, owner, employee, Assignment{Role: "staff", Grants: []string{"orders.refund"}}, originalRevision); err != nil {
		t.Fatal(err)
	}
	if err = s.Update(ctx, store, owner, employee, Assignment{Role: "designer"}, originalRevision); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale update was accepted: %v", err)
	}
	if err = s.Remove(ctx, store, owner, employee, originalRevision); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale removal was accepted: %v", err)
	}
	if err = s.Update(ctx, store, employee, employee, Assignment{Role: "staff"}, revision()); !errors.Is(err, ErrForbidden) {
		t.Fatalf("employee changed own permissions: %v", err)
	}
	if err = s.Update(ctx, store, owner, owner, Assignment{Role: "staff"}, 1); !errors.Is(err, ErrConflict) {
		t.Fatalf("owner demoted: %v", err)
	}
	if err = s.Remove(ctx, store, owner, owner, 1); !errors.Is(err, ErrLastOwner) {
		t.Fatalf("sole owner removed: %v", err)
	}
	if err = s.Remove(ctx, store, uuid.New(), employee, revision()); !errors.Is(err, ErrForbidden) {
		t.Fatalf("cross-store removal: %v", err)
	}
	if err = s.Remove(ctx, store, owner, employee, revision()); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Accept(ctx, employee, invite.Token); !errors.Is(err, ErrInvitation) {
		t.Fatalf("replay restored deleted member: %v", err)
	}
	invite, err = s.Invite(ctx, store, owner, employee.String()+"@example.test", Assignment{Role: "designer"})
	if err != nil {
		t.Fatal(err)
	}
	replacement, err := s.Invite(ctx, store, owner, employee.String()+"@example.test", Assignment{Role: "developer"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Accept(ctx, employee, invite.Token); !errors.Is(err, ErrInvitation) {
		t.Fatalf("reissued token remained valid: %v", err)
	}
	if err = s.Revoke(ctx, store, owner, replacement.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Accept(ctx, employee, replacement.Token); !errors.Is(err, ErrInvitation) {
		t.Fatalf("revoked token accepted: %v", err)
	}
	invite, err = s.Invite(ctx, store, owner, employee.String()+"@example.test", Assignment{Role: "staff"})
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(7 * 24 * time.Hour)
	if _, err = s.Accept(ctx, employee, invite.Token); !errors.Is(err, ErrInvitation) {
		t.Fatalf("expired token accepted: %v", err)
	}
	invite, err = s.Invite(ctx, store, owner, employee.String()+"@example.test", Assignment{Role: "staff"})
	if err != nil {
		t.Fatal(err)
	}
	results := make(chan error, 2)
	for range 2 {
		go func() {
			id, err := s.Accept(ctx, employee, invite.Token)
			if err == nil && id != store {
				err = errors.New("wrong store")
			}
			results <- err
		}()
	}
	for range 2 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	if err = db.QueryRow(ctx, `SELECT count(*) FROM audit_events WHERE action='team.accepted' AND resource_id=$1`, invite.ID.String()).Scan(&count); err != nil || count != 1 {
		t.Fatalf("accept audit count %d %v", count, err)
	}
	if err = s.Update(ctx, store, owner, employee, Assignment{Role: "designer"}, originalRevision); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale form changed re-invited member: %v", err)
	}
}

func memberRevision(t *testing.T, db *pgxpool.Pool, table string, store, user uuid.UUID) int64 {
	t.Helper()
	var v int64
	query := `SELECT revision FROM team_members WHERE user_id=$1`
	if table == "memberships" {
		query = `SELECT revision FROM memberships WHERE user_id=$1`
	}
	if err := db.QueryRow(context.Background(), query, user).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func auditCount(t *testing.T, db *pgxpool.Pool, store uuid.UUID, action string, user uuid.UUID) int {
	t.Helper()
	var n int
	if err := db.QueryRow(context.Background(), `SELECT count(*) FROM audit_events WHERE action=$1 AND resource_id=$2`, action, user.String()).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func rosterMember(t *testing.T, s *Service, store, actor, user uuid.UUID) Member {
	t.Helper()
	roster, err := s.List(context.Background(), store, actor)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range roster.Members {
		if m.UserID == user {
			return m
		}
	}
	t.Fatalf("member %s missing from roster", user)
	return Member{}
}

func TestSuspendAndReactivate(t *testing.T) {
	ctx := context.Background()
	db := pgtest.Pool(t)
	owner, employee := teamUser(t, db), teamUser(t, db)
	store := pgtest.Store(t, db)
	if _, err := db.Exec(ctx, `INSERT INTO memberships(user_id,role) VALUES($1,'owner')`, owner); err != nil {
		t.Fatal(err)
	}
	s := New(Deps{DB: db, Now: time.Now})
	invite, err := s.Invite(ctx, store, owner, employee.String()+"@example.test", Assignment{Role: "staff", Grants: []string{"orders.refund"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Accept(ctx, employee, invite.Token); err != nil {
		t.Fatal(err)
	}
	if m := rosterMember(t, s, store, owner, employee); m.Status != "active" {
		t.Fatalf("new member status %q", m.Status)
	}
	before := memberRevision(t, db, "team_members", store, employee)
	if err = s.Suspend(ctx, store, owner, employee, before); err != nil {
		t.Fatal(err)
	}
	if access, err := s.Resolve(ctx, employee, store); err != nil || access.StoreID != uuid.Nil {
		t.Fatalf("suspended member resolved store access: %+v %v", access, err)
	}
	suspended := rosterMember(t, s, store, owner, employee)
	if suspended.Status != "suspended" || suspended.Role != "staff" || len(suspended.Grants) != 1 || suspended.Revision == before {
		t.Fatalf("suspension must keep role/grants and bump revision: %+v", suspended)
	}
	if err = s.Suspend(ctx, store, owner, employee, before); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale suspend: %v", err)
	}
	if err = s.Suspend(ctx, store, owner, employee, suspended.Revision); !errors.Is(err, ErrConflict) {
		t.Fatalf("repeated suspend: %v", err)
	}
	// A permission edit keeps the suspension.
	if err = s.Update(ctx, store, owner, employee, Assignment{Role: "staff", Grants: []string{"orders.refund", "products.delete"}}, suspended.Revision); err != nil {
		t.Fatal(err)
	}
	if access, _ := s.Resolve(ctx, employee, store); access.StoreID != uuid.Nil {
		t.Fatal("permission edit lifted the suspension")
	}
	current := memberRevision(t, db, "team_members", store, employee)
	if err = s.Reactivate(ctx, store, owner, employee, suspended.Revision); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale reactivate: %v", err)
	}
	if err = s.Reactivate(ctx, store, owner, employee, current); err != nil {
		t.Fatal(err)
	}
	access, err := s.Resolve(ctx, employee, store)
	if err != nil || access.StoreID != store || access.Role != "staff" || !slices.Contains(access.Permissions, "products.delete") {
		t.Fatalf("reactivation must restore the same access: %+v %v", access, err)
	}
	if err = s.Reactivate(ctx, store, owner, employee, memberRevision(t, db, "team_members", store, employee)); !errors.Is(err, ErrConflict) {
		t.Fatalf("reactivating an active member: %v", err)
	}
	if n := auditCount(t, db, store, "team.suspended", employee); n != 1 {
		t.Fatalf("suspend audit rows: %d", n)
	}
	if n := auditCount(t, db, store, "team.reactivated", employee); n != 1 {
		t.Fatalf("reactivate audit rows: %d", n)
	}
}

func TestOwnerLifecycleGuards(t *testing.T) {
	ctx := context.Background()
	db := pgtest.Pool(t)
	a, b := teamUser(t, db), teamUser(t, db)
	store := pgtest.Store(t, db)
	for _, owner := range []uuid.UUID{a, b} {
		if _, err := db.Exec(ctx, `INSERT INTO memberships(user_id,role) VALUES($1,'owner')`, owner); err != nil {
			t.Fatal(err)
		}
	}
	s := New(Deps{DB: db, Now: time.Now})
	rev := func(user uuid.UUID) int64 { return memberRevision(t, db, "memberships", store, user) }
	if m := rosterMember(t, s, store, a, b); m.Revision < 1 || m.Status != "active" {
		t.Fatalf("owner rows need a revision and status: %+v", m)
	}
	if err := s.Suspend(ctx, store, a, a, rev(a)); !errors.Is(err, ErrSelf) {
		t.Fatalf("self suspend: %v", err)
	}
	if err := s.Remove(ctx, store, a, a, rev(a)); !errors.Is(err, ErrSelf) {
		t.Fatalf("self remove: %v", err)
	}
	firstB := rev(b)
	if err := s.Suspend(ctx, store, a, b, firstB); err != nil {
		t.Fatalf("owner suspends another owner: %v", err)
	}
	if err := s.Suspend(ctx, store, b, a, rev(a)); !errors.Is(err, ErrForbidden) {
		t.Fatalf("suspended owner managed the team: %v", err)
	}
	if _, err := s.List(ctx, store, b); !errors.Is(err, ErrForbidden) {
		t.Fatalf("suspended owner listed the team: %v", err)
	}
	// a is now the only active owner.
	if err := s.Suspend(ctx, store, a, a, rev(a)); !errors.Is(err, ErrLastOwner) {
		t.Fatalf("last active owner suspended: %v", err)
	}
	if err := s.Remove(ctx, store, a, a, rev(a)); !errors.Is(err, ErrLastOwner) {
		t.Fatalf("last active owner removed: %v", err)
	}
	if err := s.Reactivate(ctx, store, a, b, firstB); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale reactivate: %v", err)
	}
	if err := s.Reactivate(ctx, store, a, b, rev(b)); err != nil {
		t.Fatal(err)
	}
	if err := s.Suspend(ctx, store, a, b, rev(b)); err != nil {
		t.Fatal(err)
	}
	removed := rev(b)
	if err := s.Remove(ctx, store, a, b, firstB); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale owner removal: %v", err)
	}
	if err := s.Remove(ctx, store, a, b, removed); err != nil {
		t.Fatalf("remove suspended owner: %v", err)
	}
	var n int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM memberships WHERE user_id=$1`, b).Scan(&n); err != nil || n != 0 {
		t.Fatalf("owner row left: %d %v", n, err)
	}
	if auditCount(t, db, store, "team.removed", b) != 1 || auditCount(t, db, store, "team.suspended", b) != 2 || auditCount(t, db, store, "team.reactivated", b) != 1 {
		t.Fatal("owner lifecycle audit rows")
	}
	if _, err := db.Exec(ctx, `INSERT INTO memberships(user_id,role) VALUES($1,'owner')`, b); err != nil {
		t.Fatal(err)
	}
	if again := rev(b); again <= removed {
		t.Fatalf("owner revision reused after removal: %d <= %d", again, removed)
	}
}

// The plan's seat limit (billing.md "Plans") counts active employees and open
// invitations; re-inviting the same email does not take another seat.
func TestSeatLimit(t *testing.T) {
	ctx := context.Background()
	db := pgtest.Pool(t)
	owner := teamUser(t, db)
	employee := teamUser(t, db)
	store := pgtest.Store(t, db)
	if _, err := db.Exec(ctx, `INSERT INTO memberships(user_id,role) VALUES($1,'owner')`, owner); err != nil {
		t.Fatal(err)
	}
	limit := int64(1)
	s := New(Deps{DB: db, Now: time.Now, SeatLimit: func(context.Context, uuid.UUID) (int64, bool, error) { return limit, true, nil }})
	email := employee.String() + "@example.test"
	invite, err := s.Invite(ctx, store, owner, email, Assignment{Role: "staff"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Invite(ctx, store, owner, email, Assignment{Role: "marketer"}); err != nil {
		t.Fatalf("re-inviting the same email took another seat: %v", err)
	}
	if _, err := s.Invite(ctx, store, owner, "second-"+email, Assignment{Role: "staff"}); !errors.Is(err, ErrSeatLimit) {
		t.Fatalf("second seat: %v", err)
	}
	_ = invite
	limit = 0
	if _, err := s.Invite(ctx, store, owner, "third-"+email, Assignment{Role: "staff"}); !errors.Is(err, ErrSeatLimit) {
		t.Fatalf("zero seats: %v", err)
	}
	unlimited := New(Deps{DB: db, Now: time.Now, SeatLimit: func(context.Context, uuid.UUID) (int64, bool, error) { return 0, false, nil }})
	if _, err := unlimited.Invite(ctx, store, owner, "fourth-"+email, Assignment{Role: "staff"}); err != nil {
		t.Fatalf("unlimited plan refused: %v", err)
	}
	failing := New(Deps{DB: db, Now: time.Now, SeatLimit: func(context.Context, uuid.UUID) (int64, bool, error) { return 0, false, errors.New("provider down") }})
	if _, err := failing.Invite(ctx, store, owner, "fifth-"+email, Assignment{Role: "staff"}); err == nil {
		t.Fatal("an unreadable plan admitted a seat")
	}
}
