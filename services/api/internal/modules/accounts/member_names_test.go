package accounts

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"tabcommerce.io/platform/pgtest"
)

// Names of the store's owners and team members (suspended ones too) for screens that say who did something; a
// user of another store, or an unknown ID, has no name here.
func TestStoreMemberNames(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	pgtest.Store(t, db)
	ctx := context.Background()
	s := New(Deps{DB: db})
	store := pgtest.Store(t, db)
	user := func(name string) uuid.UUID {
		t.Helper()
		var id uuid.UUID
		if err := db.QueryRow(ctx, `INSERT INTO users(name,email,password_hash) VALUES($1,$2,'x') RETURNING id`, name, uuid.NewString()+"@example.test").Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	owner, staff, suspended, outsider := user("Mia Owner"), user("Sam Staff"), user("Lee Away"), user("Ola Elsewhere")
	if _, err := db.Exec(ctx, `INSERT INTO memberships(user_id,role) VALUES($1,'owner')`, owner); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO team_members(user_id,role) VALUES($1,'staff'), ($2,'staff')`, staff, suspended); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `UPDATE team_members SET suspended_at=now() WHERE user_id=$1`, suspended); err != nil {
		t.Fatal(err)
	}
	names, err := s.MemberNames(ctx, store, []uuid.UUID{owner, staff, suspended, outsider, uuid.New()})
	if err != nil || len(names) != 3 || names[owner] != "Mia Owner" || names[staff] != "Sam Staff" || names[suspended] != "Lee Away" {
		t.Fatalf("names: %v %v", names, err)
	}
	if names, err := s.MemberNames(ctx, store, nil); err != nil || len(names) != 0 {
		t.Fatalf("no IDs: %v %v", names, err)
	}
}
