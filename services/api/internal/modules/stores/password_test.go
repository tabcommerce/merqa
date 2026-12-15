package stores

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"tabcommerce.io/api/internal/modules/audit"
)

// The storefront password (storefront-password.md): read and saved against the version the merchant
// saw; every change to the switch or the password replaces the access token (revoking admissions);
// turning it on purges the store's cached pages.
func createdStore(t *testing.T, f *fixture, name string) Store {
	t.Helper()
	store, err := f.svc.Create(t.Context(), f.user, name)
	if err != nil {
		t.Fatal(err)
	}
	return store
}

func TestStorefrontPasswordSettings(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	store := createdStore(t, f, "gate")
	actor := audit.Actor{StoreID: store.ID, UserID: f.user}
	token := func() string {
		t.Helper()
		var v string
		if err := f.pool.QueryRow(ctx, `SELECT encode(password_token,'hex') FROM stores WHERE singleton`).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	generation := func() int64 {
		t.Helper()
		var g int64
		if err := f.pool.QueryRow(ctx, `SELECT COALESCE((SELECT generation FROM edge_cache_state WHERE true),0)`).Scan(&g); err != nil {
			t.Fatal(err)
		}
		return g
	}

	first, err := f.svc.Password(ctx, store.ID)
	if err != nil || !first.Enabled || len(first.Password) != 10 || first.Version == "" {
		t.Fatalf("a new store starts protected with a generated password: %+v %v", first, err)
	}
	if _, err := f.svc.SavePassword(ctx, actor, PasswordInput{Enabled: false, Password: first.Password, Version: "stale"}); !errors.Is(err, ErrPasswordChanged) {
		t.Fatalf("stale version: %v", err)
	}
	for _, bad := range []PasswordInput{{Enabled: true, Password: "  "}, {Enabled: true, Password: strings.Repeat("x", 101)}, {Enabled: true, Password: "ok", Message: strings.Repeat("m", 501)}} {
		bad.Version = first.Version
		if _, err := f.svc.SavePassword(ctx, actor, bad); !errors.Is(err, ErrInvalidPassword) {
			t.Fatalf("invalid %+v: %v", bad, err)
		}
	}

	before, gen := token(), generation()
	open, err := f.svc.SavePassword(ctx, actor, PasswordInput{AcknowledgedOrderEmailReason: "no_provider", Enabled: false, Password: " open-sesame ", Message: "Back soon", Version: first.Version})
	if err != nil || open.Enabled || open.Password != "open-sesame" || open.Message != "Back soon" || open.Version == first.Version {
		t.Fatalf("turn off: %+v %v", open, err)
	}
	if token() == before || generation() != gen+1 {
		t.Fatal("opening must rotate the token and advance the cache generation")
	}

	before = token()
	same, err := f.svc.SavePassword(ctx, actor, PasswordInput{Enabled: false, Password: "open-sesame", Message: "Back on Monday", Version: open.Version})
	if err != nil || token() != before {
		t.Fatalf("a message change keeps admissions: %+v %v", same, err)
	}

	on, err := f.svc.SavePassword(ctx, actor, PasswordInput{Enabled: true, Password: "open-sesame", Message: "Back on Monday", Version: same.Version})
	if err != nil || !on.Enabled || token() == before || generation() != gen+2 {
		t.Fatalf("turning it on replaces the token and purges cached pages: %+v %v gen=%d", on, err, generation())
	}
	var audits int
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM audit_events WHERE action='store.password_updated'`).Scan(&audits); err != nil || audits != 3 {
		t.Fatalf("audits=%d %v", audits, err)
	}

	before, gen = token(), generation()
	_, err = f.svc.SavePassword(ctx, actor, PasswordInput{Enabled: true, Password: "replacement", Version: on.Version})
	if err != nil || token() == before || generation() != gen+1 {
		t.Fatalf("pilot password rotation must revoke admission and advance cache generation: %v", err)
	}
}

// There is no publish: a new store serves (behind its password), and a domain change never pauses
// it; only exit (and billing pause, a separate flag) does.
func TestStoresServeWithoutPublishing(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	store, err := f.svc.Create(ctx, f.user, "serves")
	if err != nil {
		t.Fatal(err)
	}
	paused := func() bool {
		t.Helper()
		var p bool
		if err := f.pool.QueryRow(ctx, `SELECT edge_paused FROM stores WHERE singleton`).Scan(&p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	if paused() {
		t.Fatal("a new store must not start paused")
	}
	if _, err := f.pool.Exec(ctx, `INSERT INTO domains(host,kind) VALUES($1,'custom')`, "shop-"+f.suffix); err != nil {
		t.Fatal(err)
	}
	if paused() {
		t.Fatal("a domain change paused the store")
	}
	if _, err := f.svc.RequestExit(ctx, audit.Actor{StoreID: store.ID, UserID: f.user}, true); err != nil {
		t.Fatal(err)
	}
	if !paused() {
		t.Fatal("exit must still pause the store")
	}
}

func TestPasswordOpeningRechecksBillingObservation(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	store := createdStore(t, f, "opening")
	first, err := f.svc.Password(ctx, store.ID)
	if err != nil {
		t.Fatal(err)
	}
	f.svc.deps.IncludeServicePauses = true
	actor := audit.Actor{StoreID: store.ID, UserID: f.user}
	input := PasswordInput{AcknowledgedOrderEmailReason: "no_provider", Enabled: false, Password: first.Password, Version: first.Version}
	f.svc.deps.PasswordSubscription = func(ctx context.Context, id uuid.UUID) (bool, error) {
		if id != store.ID {
			t.Fatal("subscription was checked for another tenant")
		}
		if _, err := f.pool.Exec(ctx, `SELECT singleton FROM stores WHERE singleton FOR UPDATE NOWAIT`); err != nil {
			t.Fatalf("provider check held the storefront write lock: %v", err)
		}
		_, err := f.pool.Exec(ctx, `INSERT INTO billing_lifecycle(checked_at) VALUES(now())`)
		return err == nil, err
	}
	if _, err := f.svc.SavePassword(ctx, actor, input); !errors.Is(err, ErrPasswordSubscription) {
		t.Fatalf("new billing observation should reject the stale opening: %v", err)
	}
	f.svc.deps.PasswordSubscription = func(context.Context, uuid.UUID) (bool, error) { return true, nil }
	after, err := f.svc.Password(ctx, store.ID)
	if err != nil || !after.Enabled || after.Version != first.Version {
		t.Fatalf("stale opening modified the store: enabled=%v, error=%v", after.Enabled, err)
	}
	got, err := f.svc.SavePassword(ctx, actor, input)
	if err != nil || got.Enabled || got.Version == first.Version {
		t.Fatalf("verified paid opening failed: enabled=%v, error=%v", got.Enabled, err)
	}
}

// The opening is decided again under the store's lock: a store paused for billing between the
// subscription check and the write stays closed, and so does one that asked to leave.
func TestPasswordCannotOpenAPausedStore(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	store := createdStore(t, f, "pilot")
	actor := audit.Actor{StoreID: store.ID, UserID: f.user}

	f.svc.deps.IncludeServicePauses = true
	f.svc.deps.PasswordSubscription = func(context.Context, uuid.UUID) (bool, error) { return true, nil }
	password, err := f.svc.Password(ctx, store.ID)
	if err != nil || !*password.CanDisable {
		t.Fatalf("a subscribed store with no site connection may open: %v", err)
	}
	opening := PasswordInput{Enabled: false, Password: password.Password, Version: password.Version, AcknowledgedOrderEmailReason: "no_provider"}
	f.svc.deps.PasswordSubscription = func(ctx context.Context, id uuid.UUID) (bool, error) {
		_, err := f.pool.Exec(ctx, `UPDATE stores SET billing_paused=true WHERE singleton`)
		return true, err
	}
	if _, err = f.svc.SavePassword(ctx, actor, opening); !errors.Is(err, ErrPasswordSubscription) {
		t.Fatalf("stale opening: %v", err)
	}
	f.svc.deps.PasswordSubscription = func(context.Context, uuid.UUID) (bool, error) { return true, nil }
	if after, err := f.svc.Password(ctx, store.ID); err != nil || !after.Enabled || *after.CanDisable {
		t.Fatalf("a paused store stays closed and says so: %+v %v", after, err)
	}
	if _, err = f.pool.Exec(ctx, `UPDATE stores SET billing_paused=false WHERE singleton`); err != nil {
		t.Fatal(err)
	}
	if _, err = f.svc.RequestExit(ctx, actor, true); err != nil {
		t.Fatal(err)
	}
	if after, err := f.svc.Password(ctx, store.ID); err != nil || *after.CanDisable {
		t.Fatalf("a store that asked to leave cannot open: %v", err)
	}
	if _, err = f.svc.SavePassword(ctx, actor, opening); !errors.Is(err, ErrPasswordSubscription) {
		t.Fatalf("opening during exit: %v", err)
	}
}

func TestOrderEmailLaunchChecks(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	store := createdStore(t, f, "Launch checks")
	if checks := f.svc.LaunchChecks(ctx, store.ID); len(checks) != 1 || checks[0] != store.OrderEmail {
		t.Fatalf("readiness and setup checks disagree: %+v", checks)
	}
	p, err := f.svc.Password(ctx, store.ID)
	if err != nil || p.OrderEmail == nil || p.OrderEmail.Reason != "no_provider" || store.OrderEmail != *p.OrderEmail {
		t.Fatalf("setup and password checks disagree: %+v %v", p.OrderEmail, err)
	}
	input := PasswordInput{Password: p.Password, Version: p.Version}
	actor := audit.Actor{StoreID: store.ID, UserID: f.user}
	for _, reason := range []string{"", "provider_unverified"} {
		input.AcknowledgedOrderEmailReason = reason
		if _, err = f.svc.SavePassword(ctx, actor, input); !errors.Is(err, ErrOrderEmailAcknowledgement) {
			t.Fatalf("stale acknowledgement %q: %v", reason, err)
		}
	}
	current, err := f.svc.Password(ctx, store.ID)
	if err != nil || current.Version != p.Version || !current.Enabled {
		t.Fatal("rejected opening modified access")
	}
	input.AcknowledgedOrderEmailReason = p.OrderEmail.Reason
	open, err := f.svc.SavePassword(ctx, actor, input)
	if err != nil || open.Enabled {
		t.Fatal("acknowledged opening", err)
	}
	locked, err := f.svc.SavePassword(ctx, actor, PasswordInput{Enabled: true, Password: open.Password, Version: open.Version})
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := f.admin.Public().Seal([]byte(`{"provider":"resend","from":"shop@example.test","api_key":"fixture"}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.pool.Exec(ctx, `INSERT INTO notification_settings(sealed_config,verified_revision) VALUES($1,1)`, sealed); err != nil {
		t.Fatal(err)
	}
	if open, err = f.svc.SavePassword(ctx, actor, PasswordInput{Password: locked.Password, Version: locked.Version}); err != nil || open.Enabled {
		t.Fatal("verified provider should need no acknowledgement", err)
	}
}
