package reviews

import (
	"context"
	"errors"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
	"testing"
	"time"
)

func TestReviewSettingsIsolationAndConflicts(t *testing.T) {
	ctx := context.Background()
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	peerDB := pgtest.IsolatedPool(t)
	other := pgtest.Store(t, peerDB)
	key, _ := sealedbox.GenerateKey()
	front, _ := sealedbox.GenerateKey()
	svc := New(Deps{DB: db, Key: key, StorefrontKey: front.Public(), Now: time.Now})
	a, err := svc.Settings(ctx, store)
	if err != nil || a.Enabled || a.DelayDays != 7 {
		t.Fatalf("default: %+v %v", a, err)
	}
	row, err := sqlc.New(db).GetReviewSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	adminRaw, _ := key.Open(row.AdminKey)
	frontRaw, _ := front.Open(row.StorefrontKey)
	if len(adminRaw) != 32 || string(adminRaw) != string(frontRaw) {
		t.Fatal("keys not sealed to both readers")
	}
	a.Enabled = true
	a.ReminderDays = 13
	a, err = svc.SaveSettings(ctx, store, a)
	if err != nil || !a.Enabled {
		t.Fatalf("enable: %+v %v", a, err)
	}
	if _, err = svc.SaveSettings(ctx, store, Settings{Version: 1, DelayDays: 7}); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale write: %v", err)
	}
	peerDeps := svc.deps
	peerDeps.DB = peerDB
	peer := New(peerDeps)
	b, err := peer.Settings(ctx, other)
	if err != nil || b.Enabled {
		t.Fatalf("tenant leak: %+v %v", b, err)
	}
	persisted, _ := sqlc.New(db).GetReviewSettings(ctx)
	if !persisted.Enabled || persisted.ReminderDays != 13 || persisted.Version != a.Version {
		t.Fatalf("persisted policy: %+v", persisted)
	}
	reread, err := svc.Settings(ctx, store)
	if err != nil || reread != a {
		t.Fatalf("reread policy: %+v %v", reread, err)
	}
	rowB, _ := sqlc.New(peerDB).GetReviewSettings(ctx)
	otherRaw, _ := key.Open(rowB.AdminKey)
	if string(adminRaw) == string(otherRaw) {
		t.Fatal("shared tenant key")
	}
}
