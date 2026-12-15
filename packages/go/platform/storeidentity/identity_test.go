package storeidentity

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"tabcommerce.io/platform/pgtest"
)

func TestLoadExpectedIdentity(t *testing.T) {
	db := pgtest.Pool(t)
	if _, err := Load(t.Context(), db, ""); !errors.Is(err, ErrIdentity) {
		t.Fatalf("uninitialized database: %v", err)
	}
	id := uuid.New()
	if _, err := db.Exec(t.Context(), "INSERT INTO public.store_identity(store_id) VALUES ($1)", id); err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"", id.String()} {
		got, err := Load(t.Context(), db, expected)
		if err != nil || got != id {
			t.Fatalf("identity = %s, %v", got, err)
		}
	}
	if _, err := Load(t.Context(), db, uuid.NewString()); !errors.Is(err, ErrIdentity) {
		t.Fatalf("wrong database: %v", err)
	}
	if _, err := Load(t.Context(), db, "invalid"); !errors.Is(err, ErrArgument) {
		t.Fatalf("invalid expected UUID: %v", err)
	}
}

func TestInitCommitsIdentityAndSettingsTogether(t *testing.T) {
	db := pgtest.Pool(t)
	id := uuid.New()
	if err := Init(t.Context(), db, id, strings.Repeat("x", 101)); err == nil {
		t.Fatal("accepted invalid store settings")
	}
	if _, err := Load(t.Context(), db, ""); !errors.Is(err, ErrIdentity) {
		t.Fatalf("identity after failed init: %v", err)
	}
	if err := Init(t.Context(), db, id, "Example"); err != nil {
		t.Fatal(err)
	}
	if err := Init(t.Context(), db, uuid.New(), "Replacement"); err == nil {
		t.Fatal("initialized occupied store")
	}
	got, err := Load(t.Context(), db, id.String())
	if err != nil || got != id {
		t.Fatalf("identity after second init: %s %v", got, err)
	}
	var name string
	if err := db.QueryRow(t.Context(), "SELECT name FROM public.stores").Scan(&name); err != nil || name != "Example" {
		t.Fatalf("settings: %q, %v", name, err)
	}
}
