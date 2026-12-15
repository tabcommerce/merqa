package team

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/platform/pgtest"
)

// ownedStore is a store with one active owner.
func ownedStore(t *testing.T, db *pgxpool.Pool) (store, owner uuid.UUID) {
	t.Helper()
	owner = teamUser(t, db)
	store = pgtest.Store(t, db)
	if _, err := db.Exec(context.Background(), `INSERT INTO memberships(user_id,role) VALUES($1,'owner')`, owner); err != nil {
		t.Fatal(err)
	}
	return store, owner
}

func roleAudit(t *testing.T, db *pgxpool.Pool, store uuid.UUID, action string, role uuid.UUID) string {
	t.Helper()
	var changes string
	if err := db.QueryRow(context.Background(), `SELECT coalesce(string_agg(changes::text,'|'),'') FROM audit_events WHERE action=$1 AND resource_type='team' AND resource_id=$2`, action, role.String()).Scan(&changes); err != nil {
		t.Fatal(err)
	}
	return changes
}

func custom(role uuid.UUID) Assignment { return Assignment{Role: "custom", RoleID: &role} }

// joined invites and accepts a new user with the assignment.
func joined(t *testing.T, db *pgxpool.Pool, s *Service, store, owner uuid.UUID, a Assignment) uuid.UUID {
	t.Helper()
	user := teamUser(t, db)
	invite, err := s.Invite(context.Background(), store, owner, user.String()+"@example.test", a)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Accept(context.Background(), user, invite.Token); err != nil {
		t.Fatal(err)
	}
	return user
}

func TestCustomRoleLifecycle(t *testing.T) {
	ctx := context.Background()
	db := pgtest.Pool(t)
	store, owner := ownedStore(t, db)
	peerDB := pgtest.IsolatedPool(t)
	peer := New(Deps{DB: peerDB, Now: time.Now})
	otherStore, otherOwner := ownedStore(t, peerDB)
	s := New(Deps{DB: db, Now: time.Now})

	initial, err := s.Roles(ctx, store, owner)
	if err != nil {
		t.Fatal(err)
	}
	if len(initial.Roles) != 4 || !initial.Roles[0].Builtin || initial.Roles[0].Key != "staff" || initial.Roles[0].ID != uuid.Nil || len(initial.Permissions) != len(Catalogue()) {
		t.Fatalf("a store starts with the four built-in roles and the catalogue: %+v", initial)
	}

	created, err := s.CreateRole(ctx, store, owner, RoleInput{Name: "  Fulfilment  ", Description: " Packs orders ", Permissions: []string{"orders.write", "orders.read", "orders.read"}})
	if err != nil {
		t.Fatal(err)
	}
	if created.ID == uuid.Nil || created.Key != "custom" || created.Builtin || created.Name != "Fulfilment" || created.Description != "Packs orders" ||
		!slices.Equal(created.Permissions, []string{"orders.read", "orders.write"}) || created.Revision < 1 {
		t.Fatalf("created role: %+v", created)
	}
	if audit := roleAudit(t, db, store, "team.role_created", created.ID); !strings.Contains(audit, "Fulfilment") || !strings.Contains(audit, "orders.write") {
		t.Fatalf("create audit: %s", audit)
	}
	listed, err := s.Roles(ctx, store, owner)
	if err != nil || len(listed.Roles) != 5 || listed.Roles[4].ID != created.ID || listed.Roles[4].Members != 0 || listed.Roles[4].Invitations != 0 {
		t.Fatalf("custom roles follow the built-in ones: %+v %v", listed.Roles, err)
	}
	if other, err := peer.Roles(ctx, otherStore, otherOwner); err != nil || len(other.Roles) != 4 {
		t.Fatalf("another store sees this store's role: %+v %v", other.Roles, err)
	}

	updated, err := s.UpdateRole(ctx, store, owner, created.ID, RoleInput{Name: "Fulfilment lead", Permissions: []string{"orders.read", "orders.write", "orders.refund"}}, created.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Name != "Fulfilment lead" || updated.Description != "" || !slices.Contains(updated.Permissions, "orders.refund") || updated.Revision <= created.Revision {
		t.Fatalf("updated role: %+v", updated)
	}
	if audit := roleAudit(t, db, store, "team.role_updated", created.ID); !strings.Contains(audit, `"before"`) || !strings.Contains(audit, "Fulfilment lead") || !strings.Contains(audit, "orders.refund") {
		t.Fatalf("update audit: %s", audit)
	}
	if _, err = s.UpdateRole(ctx, store, owner, created.ID, RoleInput{Name: "Stale", Permissions: []string{}}, created.Revision); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale update: %v", err)
	}
	if err = s.DeleteRole(ctx, store, owner, created.ID, created.Revision); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale delete: %v", err)
	}
	if _, err = s.UpdateRole(ctx, store, owner, created.ID, RoleInput{Name: "Fulfilment lead", Permissions: []string{"orders.write"}}, updated.Revision); !errors.Is(err, ErrInvalidPermissions) {
		t.Fatalf("selection without its requirement: %v", err)
	}
	if _, err = s.CreateRole(ctx, store, owner, RoleInput{Name: "Admin", Permissions: []string{"settings.manage"}}); !errors.Is(err, ErrInvalidPermissions) {
		t.Fatalf("owner-only permission: %v", err)
	}

	// Only this store's active owner manages its roles.
	employee := joined(t, db, s, store, owner, Assignment{Role: "staff"})
	if _, err = s.Roles(ctx, store, employee); !errors.Is(err, ErrForbidden) {
		t.Fatalf("employee listed roles: %v", err)
	}
	if _, err = s.CreateRole(ctx, store, employee, RoleInput{Name: "Mine", Permissions: []string{}}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("employee created a role: %v", err)
	}
	if _, err = s.UpdateRole(ctx, store, otherOwner, created.ID, RoleInput{Name: "Taken over", Permissions: []string{}}, updated.Revision); !errors.Is(err, ErrForbidden) {
		t.Fatalf("another store's owner updated the role: %v", err)
	}
	if _, err = peer.UpdateRole(ctx, otherStore, otherOwner, created.ID, RoleInput{Name: "Taken over", Permissions: []string{}}, updated.Revision); !errors.Is(err, ErrConflict) {
		t.Fatalf("role updated through another store: %v", err)
	}
	if err = peer.DeleteRole(ctx, otherStore, otherOwner, created.ID, updated.Revision); !errors.Is(err, ErrConflict) {
		t.Fatalf("role deleted through another store: %v", err)
	}

	if err = s.DeleteRole(ctx, store, owner, created.ID, updated.Revision); err != nil {
		t.Fatal(err)
	}
	if audit := roleAudit(t, db, store, "team.role_deleted", created.ID); !strings.Contains(audit, "Fulfilment lead") {
		t.Fatalf("delete audit: %s", audit)
	}
	if err = s.DeleteRole(ctx, store, owner, created.ID, updated.Revision); !errors.Is(err, ErrConflict) {
		t.Fatalf("deleting a deleted role: %v", err)
	}
	again, err := s.CreateRole(ctx, store, owner, RoleInput{Name: "Fulfilment lead", Permissions: []string{}})
	if err != nil || again.Revision <= updated.Revision {
		t.Fatalf("revisions are never reused: %+v %v", again, err)
	}
}

func TestCustomRoleNames(t *testing.T) {
	ctx := context.Background()
	db := pgtest.Pool(t)
	store, owner := ownedStore(t, db)
	peerDB := pgtest.IsolatedPool(t)
	peer := New(Deps{DB: peerDB, Now: time.Now})
	otherStore, otherOwner := ownedStore(t, peerDB)
	s := New(Deps{DB: db, Now: time.Now})

	for _, name := range []string{"", "   ", strings.Repeat("n", 61), "Owner", "owner", " STAFF ", "Marketer", "designer", "Developer", "Custom", "line\nbreak"} {
		if _, err := s.CreateRole(ctx, store, owner, RoleInput{Name: name, Permissions: []string{}}); !errors.Is(err, ErrRole) {
			t.Errorf("name %q: %v, want ErrRole", name, err)
		}
	}
	if _, err := s.CreateRole(ctx, store, owner, RoleInput{Name: "Long text", Description: strings.Repeat("d", 201), Permissions: []string{}}); !errors.Is(err, ErrRole) {
		t.Fatalf("overlong description: %v", err)
	}
	support, err := s.CreateRole(ctx, store, owner, RoleInput{Name: strings.Repeat("é", 60), Permissions: []string{}})
	if err != nil {
		t.Fatalf("60 characters, not bytes: %v", err)
	}
	if _, err = s.UpdateRole(ctx, store, owner, support.ID, RoleInput{Name: "Support", Permissions: []string{}}, support.Revision); err != nil {
		t.Fatal(err)
	}
	if _, err = s.CreateRole(ctx, store, owner, RoleInput{Name: "support", Permissions: []string{}}); !errors.Is(err, ErrRoleNameTaken) {
		t.Fatalf("case-insensitive duplicate: %v", err)
	}
	if _, err = peer.CreateRole(ctx, otherStore, otherOwner, RoleInput{Name: "Support", Permissions: []string{}}); err != nil {
		t.Fatalf("another store reuses the name: %v", err)
	}
	second, err := s.CreateRole(ctx, store, owner, RoleInput{Name: "Returns", Permissions: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.UpdateRole(ctx, store, owner, second.ID, RoleInput{Name: "SUPPORT", Permissions: []string{}}, second.Revision); !errors.Is(err, ErrRoleNameTaken) {
		t.Fatalf("rename onto another role: %v", err)
	}
	current, err := s.Roles(ctx, store, owner)
	if err != nil {
		t.Fatal(err)
	}
	var supportNow Role
	for _, r := range current.Roles {
		if r.ID == support.ID {
			supportNow = r
		}
	}
	if _, err = s.UpdateRole(ctx, store, owner, support.ID, RoleInput{Name: "SUPPORT", Permissions: []string{}}, supportNow.Revision); err != nil {
		t.Fatalf("changing the case of a role's own name: %v", err)
	}

	for i := 3; i <= MaxCustomRoles; i++ {
		if _, err = s.CreateRole(ctx, store, owner, RoleInput{Name: fmt.Sprintf("Role %d", i), Permissions: []string{}}); err != nil {
			t.Fatalf("role %d of %d: %v", i, MaxCustomRoles, err)
		}
	}
	if _, err = s.CreateRole(ctx, store, owner, RoleInput{Name: "One too many", Permissions: []string{}}); !errors.Is(err, ErrRoleLimit) {
		t.Fatalf("role beyond the limit: %v", err)
	}
	if _, err = peer.CreateRole(ctx, otherStore, otherOwner, RoleInput{Name: "Unaffected", Permissions: []string{}}); err != nil {
		t.Fatalf("the limit is per store: %v", err)
	}
}

func TestCustomRoleInUse(t *testing.T) {
	ctx := context.Background()
	db := pgtest.Pool(t)
	store, owner := ownedStore(t, db)
	now := time.Now().UTC()
	s := New(Deps{DB: db, Now: func() time.Time { return now }})
	role, err := s.CreateRole(ctx, store, owner, RoleInput{Name: "Support", Permissions: []string{"orders.read"}})
	if err != nil {
		t.Fatal(err)
	}
	usage := func() (members, invitations int64) {
		t.Helper()
		list, err := s.Roles(ctx, store, owner)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range list.Roles {
			if r.ID == role.ID {
				return r.Members, r.Invitations
			}
		}
		t.Fatal("role missing from the list")
		return 0, 0
	}

	// A pending invitation holds the role.
	pendingUser := teamUser(t, db)
	pending, err := s.Invite(ctx, store, owner, pendingUser.String()+"@example.test", custom(role.ID))
	if err != nil {
		t.Fatal(err)
	}
	if m, i := usage(); m != 0 || i != 1 {
		t.Fatalf("usage with a pending invitation: %d members, %d invitations", m, i)
	}
	if err = s.DeleteRole(ctx, store, owner, role.ID, role.Revision); !errors.Is(err, ErrRoleInUse) {
		t.Fatalf("deleted a role a pending invitation carries: %v", err)
	}
	if err = s.Revoke(ctx, store, owner, pending.ID); err != nil {
		t.Fatal(err)
	}

	// A member holds it, suspended or not.
	member := joined(t, db, s, store, owner, custom(role.ID))
	if m, i := usage(); m != 1 || i != 0 {
		t.Fatalf("usage with a member: %d members, %d invitations", m, i)
	}
	if err = s.DeleteRole(ctx, store, owner, role.ID, role.Revision); !errors.Is(err, ErrRoleInUse) {
		t.Fatalf("deleted a role a member holds: %v", err)
	}
	if err = s.Suspend(ctx, store, owner, member, memberRevision(t, db, "team_members", store, member)); err != nil {
		t.Fatal(err)
	}
	if err = s.DeleteRole(ctx, store, owner, role.ID, role.Revision); !errors.Is(err, ErrRoleInUse) {
		t.Fatalf("deleted a role a suspended member holds: %v", err)
	}
	if err = s.Remove(ctx, store, owner, member, memberRevision(t, db, "team_members", store, member)); err != nil {
		t.Fatal(err)
	}

	// An invitation that expires without being used stops holding it.
	expiringUser := teamUser(t, db)
	if _, err = s.Invite(ctx, store, owner, expiringUser.String()+"@example.test", custom(role.ID)); err != nil {
		t.Fatal(err)
	}
	if err = s.DeleteRole(ctx, store, owner, role.ID, role.Revision); !errors.Is(err, ErrRoleInUse) {
		t.Fatalf("deleted a role an unexpired invitation carries: %v", err)
	}
	now = now.Add(7*24*time.Hour + time.Second)
	if m, i := usage(); m != 0 || i != 0 {
		t.Fatalf("usage after removal, revocation and expiry: %d members, %d invitations", m, i)
	}

	// Revoked, accepted-then-removed and expired invitations are all dead: none blocks deletion.
	if err = s.DeleteRole(ctx, store, owner, role.ID, role.Revision); err != nil {
		t.Fatalf("dead invitations blocked deletion: %v", err)
	}
	var dangling, released int
	if err = db.QueryRow(ctx, `SELECT count(*) FILTER (WHERE role_id IS NOT NULL), count(*) FILTER (WHERE role='custom' AND role_id IS NULL) FROM team_invitations WHERE true`).Scan(&dangling, &released); err != nil {
		t.Fatal(err)
	}
	if dangling != 0 || released != 3 {
		t.Fatalf("dead invitations after deletion: %d still reference a role, %d released (want 0 and 3)", dangling, released)
	}
}

func TestCustomRoleAssignment(t *testing.T) {
	ctx := context.Background()
	db := pgtest.Pool(t)
	store, owner := ownedStore(t, db)
	peerDB := pgtest.IsolatedPool(t)
	peer := New(Deps{DB: peerDB, Now: time.Now})
	otherStore, otherOwner := ownedStore(t, peerDB)
	s := New(Deps{DB: db, Now: time.Now})
	role, err := s.CreateRole(ctx, store, owner, RoleInput{Name: "Support", Permissions: []string{"orders.read", "discounts.write"}})
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := peer.CreateRole(ctx, otherStore, otherOwner, RoleInput{Name: "Elsewhere", Permissions: []string{"orders.read"}})
	if err != nil {
		t.Fatal(err)
	}
	email := func() string { return teamUser(t, db).String() + "@example.test" }

	// Refused assignments write nothing.
	refund := []string{"orders.refund"}
	for name, tc := range map[string]struct {
		a    Assignment
		want error
	}{
		"custom without a role":      {Assignment{Role: "custom"}, ErrInvalidPermissions},
		"custom with grants":         {Assignment{Role: "custom", RoleID: &role.ID, Grants: refund}, ErrInvalidPermissions},
		"built-in with a role":       {Assignment{Role: "staff", RoleID: &role.ID}, ErrInvalidPermissions},
		"another store's role":       {custom(foreign.ID), ErrConflict},
		"a role that does not exist": {custom(uuid.New()), ErrConflict},
	} {
		if _, err := s.Invite(ctx, store, owner, email(), tc.a); !errors.Is(err, tc.want) {
			t.Errorf("invite, %s: %v, want %v", name, err, tc.want)
		}
	}
	var invitations int
	if err = db.QueryRow(ctx, `SELECT count(*) FROM team_invitations WHERE true`).Scan(&invitations); err != nil || invitations != 0 {
		t.Fatalf("refused assignments left %d invitations (%v)", invitations, err)
	}

	member := joined(t, db, s, store, owner, custom(role.ID))
	access, err := s.Resolve(ctx, member, store)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := CustomPermissions([]string{"orders.read", "discounts.write"})
	if access.StoreID != store || access.Role != "custom" || access.RoleName != "Support" || !slices.Equal(access.Permissions, want) {
		t.Fatalf("custom member access: %+v", access)
	}
	for _, denied := range []string{"orders.write", "customers.read", "settings.manage", "team.manage"} {
		if slices.Contains(access.Permissions, denied) {
			t.Errorf("custom member holds %s", denied)
		}
	}
	listed := rosterMember(t, s, store, owner, member)
	if listed.Role != "custom" || listed.RoleID == nil || *listed.RoleID != role.ID || listed.RoleName != "Support" || len(listed.Grants) != 0 {
		t.Fatalf("roster member: %+v", listed)
	}

	// Editing the role changes what its member may do the next time access is resolved.
	edited, err := s.UpdateRole(ctx, store, owner, role.ID, RoleInput{Name: "Support desk", Permissions: []string{"customers.read"}}, role.Revision)
	if err != nil {
		t.Fatal(err)
	}
	access, err = s.Resolve(ctx, member, store)
	if err != nil || access.RoleName != "Support desk" || !slices.Contains(access.Permissions, "customers.read") || slices.Contains(access.Permissions, "orders.read") || slices.Contains(access.Permissions, "discounts.write") {
		t.Fatalf("access after the role edit: %+v %v", access, err)
	}

	// A member moves between custom and built-in roles at the expected revision.
	revision := func() int64 { return memberRevision(t, db, "team_members", store, member) }
	before := revision()
	if err = s.Update(ctx, store, owner, member, Assignment{Role: "staff", Grants: refund}, before); err != nil {
		t.Fatal(err)
	}
	if m := rosterMember(t, s, store, owner, member); m.Role != "staff" || m.RoleID != nil || m.RoleName != "" || !slices.Equal(m.Grants, refund) {
		t.Fatalf("member moved to a built-in role: %+v", m)
	}
	if err = s.Update(ctx, store, owner, member, custom(role.ID), before); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale move to a custom role: %v", err)
	}
	if err = s.Update(ctx, store, owner, member, custom(foreign.ID), revision()); !errors.Is(err, ErrConflict) {
		t.Fatalf("member given another store's role: %v", err)
	}
	if err = s.Update(ctx, store, owner, member, Assignment{Role: "custom", RoleID: &role.ID, Grants: refund}, revision()); !errors.Is(err, ErrInvalidPermissions) {
		t.Fatalf("custom role with grants: %v", err)
	}
	if err = s.Update(ctx, store, owner, member, custom(role.ID), revision()); err != nil {
		t.Fatal(err)
	}
	if m := rosterMember(t, s, store, owner, member); m.Role != "custom" || m.RoleID == nil || *m.RoleID != role.ID || len(m.Grants) != 0 {
		t.Fatalf("member moved back to the custom role: %+v", m)
	}
	var audit string
	if err = db.QueryRow(ctx, `SELECT coalesce(string_agg(changes::text,'|'),'') FROM audit_events WHERE action='team.updated' AND resource_id=$1`, member.String()).Scan(&audit); err != nil || !strings.Contains(audit, role.ID.String()) {
		t.Fatalf("member update audit names the role: %s %v", audit, err)
	}

	// A pending invitation lists its role, and accepting it after an edit gives the edited role.
	invitee := teamUser(t, db)
	invite, err := s.Invite(ctx, store, owner, invitee.String()+"@example.test", custom(role.ID))
	if err != nil {
		t.Fatal(err)
	}
	roster, err := s.List(ctx, store, owner)
	if err != nil || len(roster.Invitations) != 1 || roster.Invitations[0].RoleID == nil || *roster.Invitations[0].RoleID != role.ID || roster.Invitations[0].RoleName != "Support desk" {
		t.Fatalf("pending invitation: %+v %v", roster.Invitations, err)
	}
	if _, err = s.UpdateRole(ctx, store, owner, role.ID, RoleInput{Name: "Support desk", Permissions: []string{"analytics.read"}}, edited.Revision); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Accept(ctx, invitee, invite.Token); err != nil {
		t.Fatal(err)
	}
	if access, err = s.Resolve(ctx, invitee, store); err != nil || !slices.Contains(access.Permissions, "analytics.read") || slices.Contains(access.Permissions, "customers.read") {
		t.Fatalf("invitee access follows the role as it is now: %+v %v", access, err)
	}
	// The same user in the other store is nobody.
	if access, err = peer.Resolve(ctx, invitee, otherStore); err != nil || access.StoreID != uuid.Nil || len(access.Permissions) != 0 {
		t.Fatalf("custom member resolved in another store: %+v %v", access, err)
	}

	// A stored permission that is not in the catalogue fails closed for every member of the role.
	if _, err = db.Exec(ctx, `UPDATE team_roles SET permissions=array_append(permissions,'settings.manage') WHERE id=$1`, role.ID); err != nil {
		t.Fatal(err)
	}
	if access, err = s.Resolve(ctx, member, store); err == nil || access.StoreID != uuid.Nil || len(access.Permissions) != 0 {
		t.Fatalf("uncatalogued stored permission resolved: %+v %v", access, err)
	}
}
