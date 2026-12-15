package integrations

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"io"
	"log/slog"
	"slices"
	"strings"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
	"testing"
	"time"
)

func fixture(t *testing.T) (*Service, *pgxpool.Pool, uuid.UUID, uuid.UUID, *time.Time) {
	t.Helper()
	db := pgtest.IsolatedPool(t)
	store := pgtest.Store(t, db)
	user := uuid.New()
	ctx := context.Background()
	if _, e := db.Exec(ctx, `INSERT INTO users(id,email,name,password_hash) VALUES($1,$2,'Integration owner','test')`, user, user.String()+"@example.test"); e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { db.Exec(ctx, `DELETE FROM users WHERE id=$1`, user) })
	if _, e := db.Exec(ctx, `INSERT INTO memberships(user_id,role) VALUES($1,'owner')`, user); e != nil {
		t.Fatal(e)
	}
	now := time.Now().UTC()
	key, _ := sealedbox.GenerateKey()
	return New(Deps{DB: db, Sealing: key, Now: func() time.Time { return now }, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}), db, user, store, &now
}
func TestIntegrationCredentialLifecycle(t *testing.T) {
	s, db, user, store, now := fixture(t)
	ctx := context.Background()
	id := uuid.New()
	made, e := s.Create(ctx, user, store, CreateRequest{ID: id, Name: "ERP", Scopes: []string{"products.read"}, ExpiresAt: now.Add(24 * time.Hour)})
	if e != nil || made.Token == "" || made.Credential.ID != id {
		t.Fatalf("create %+v %v", made, e)
	}
	var stored []byte
	if e = db.QueryRow(ctx, `SELECT token_hash FROM integration_tokens WHERE id=$1`, id).Scan(&stored); e != nil {
		t.Fatal(e)
	}
	hash := sha256.Sum256([]byte(made.Token))
	if string(stored) != string(hash[:]) {
		t.Fatal("credential not stored as a one-way hash")
	}
	if _, e = s.Create(ctx, user, store, CreateRequest{ID: id, Name: "ERP", Scopes: []string{"products.read"}, ExpiresAt: now.Add(24 * time.Hour)}); !errors.Is(e, ErrExists) {
		t.Fatalf("lost response must not reissue secret: %v", e)
	}
	if _, e = s.Get(ctx, uuid.New(), store, id); !errors.Is(e, ErrForbidden) {
		t.Fatalf("foreign management %v", e)
	}
	a, e := s.Begin(ctx, made.Token, "products.read", "listProducts", uuid.New())
	if e != nil || a.StoreID != store {
		t.Fatalf("admission %+v %v", a, e)
	}
	s.Finish(ctx, a, 200)
	if _, e = s.Begin(ctx, made.Token, "products.write", "updateProduct", uuid.New()); !errors.Is(e, ErrScope) {
		t.Fatalf("scope %v", e)
	}
	if e = s.Revoke(ctx, user, store, id); e != nil {
		t.Fatal(e)
	}
	if e = s.Revoke(ctx, user, store, id); e != nil {
		t.Fatal("revoke retry", e)
	}
	if _, e = s.Begin(ctx, made.Token, "products.read", "listProducts", uuid.New()); !errors.Is(e, ErrUnauthorized) {
		t.Fatalf("revoked %v", e)
	}
	fresh, e := s.Create(ctx, user, store, CreateRequest{ID: uuid.New(), Name: "Next", Scopes: []string{"products.read"}, ExpiresAt: now.Add(24 * time.Hour)})
	if e != nil {
		t.Fatal(e)
	}
	*now = now.Add(25 * time.Hour)
	if _, e = s.Begin(ctx, fresh.Token, "products.read", "listProducts", uuid.New()); !errors.Is(e, ErrUnauthorized) {
		t.Fatalf("expired %v", e)
	}
	for _, scopes := range [][]string{{"payments.write"}, {"products.read", "products.read"}, {}} {
		if _, e = s.Create(ctx, user, store, CreateRequest{ID: uuid.New(), Name: "Invalid", Scopes: scopes, ExpiresAt: now.Add(24 * time.Hour)}); !errors.Is(e, ErrInvalid) {
			t.Fatalf("invalid scopes %v: %v", scopes, e)
		}
	}
	issuer, e := s.Create(ctx, user, store, CreateRequest{ID: uuid.New(), Name: "Issuer loss", Scopes: []string{"products.read"}, ExpiresAt: now.Add(24 * time.Hour)})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = db.Exec(ctx, `DELETE FROM memberships WHERE user_id=$1`, user); e != nil {
		t.Fatal(e)
	}
	if _, e = s.Begin(ctx, issuer.Token, "products.read", "listProducts", uuid.New()); !errors.Is(e, ErrUnauthorized) {
		t.Fatalf("former owner credential admitted: %v", e)
	}
}

func TestIntegrationAdmissionRecovery(t *testing.T) {
	s, db, user, store, now := fixture(t)
	ctx := context.Background()
	made, e := s.Create(ctx, user, store, CreateRequest{ID: uuid.New(), Name: "Concurrent ERP", Scopes: []string{"inventory.write"}, ExpiresAt: now.Add(48 * time.Hour)})
	if e != nil {
		t.Fatal(e)
	}
	start := make(chan struct{})
	results := make(chan error, 8)
	for range 8 {
		go func() {
			<-start
			_, e := s.Begin(ctx, made.Token, "inventory.write", "setInventory", uuid.New())
			results <- e
		}()
	}
	close(start)
	accepted := 0
	for range 8 {
		e := <-results
		if e == nil {
			accepted++
		} else if !errors.Is(e, ErrRate) {
			t.Fatal(e)
		}
	}
	if accepted != 2 {
		t.Fatalf("concurrent token budget admitted %d, want 2", accepted)
	}
	*now = now.Add(LeaseDuration + time.Second)
	resumed, e := s.Begin(ctx, made.Token, "inventory.write", "setInventory", uuid.New())
	if e != nil {
		t.Fatal("crash lease did not recover", e)
	}
	s.Finish(ctx, resumed, 409)
	receipts, e := s.Requests(ctx, user, store)
	if e != nil {
		t.Fatal(e)
	}
	unknown := 0
	finished := 0
	for _, r := range receipts {
		if r.State == "unknown" && r.Status == 0 {
			unknown++
		}
		if r.State == "finished" && r.Status == 409 {
			finished++
		}
	}
	if unknown != 2 || finished != 1 {
		t.Fatalf("ambiguous writes replayed or mislabeled: %+v", receipts)
	}
	if _, e = db.Exec(ctx, `UPDATE integration_tokens SET quota_window=$2,quota_used=119 WHERE id=$1`, made.Credential.ID, now.Truncate(time.Minute)); e != nil {
		t.Fatal(e)
	}
	last, e := s.Begin(ctx, made.Token, "inventory.write", "setInventory", uuid.New())
	if e != nil {
		t.Fatal(e)
	}
	s.Finish(ctx, last, 200)
	if _, e = s.Begin(ctx, made.Token, "inventory.write", "setInventory", uuid.New()); !errors.Is(e, ErrRate) {
		t.Fatalf("token quota %v", e)
	}
	*now = now.Add(time.Minute)
	if _, e = db.Exec(ctx, `UPDATE integration_limits SET quota_window=$1,quota_used=300 WHERE true`, now.Truncate(time.Minute)); e != nil {
		t.Fatal(e)
	}
	if _, e = s.Begin(ctx, made.Token, "inventory.write", "setInventory", uuid.New()); !errors.Is(e, ErrRate) {
		t.Fatalf("store quota %v", e)
	}
	*now = now.Add(time.Minute)
	var other []Created
	for range 2 {
		c, err := s.Create(ctx, user, store, CreateRequest{ID: uuid.New(), Name: "Store concurrency", Scopes: []string{"products.read"}, ExpiresAt: now.Add(24 * time.Hour)})
		if err != nil {
			t.Fatal(err)
		}
		other = append(other, c)
	}
	for _, raw := range []string{made.Token, made.Token, other[0].Token, other[0].Token} {
		if _, e = s.Begin(ctx, raw, "", "identity", uuid.New()); e != nil {
			t.Fatal(e)
		}
	}
	if _, e = s.Begin(ctx, other[1].Token, "", "identity", uuid.New()); !errors.Is(e, ErrRate) {
		t.Fatalf("store concurrency escaped: %v", e)
	}
	*now = now.Add(LeaseDuration + time.Second)
	if _, e = db.Exec(ctx, `INSERT INTO integration_requests(id,token_id,operation,started_at,lease_until,finished_at,status)
 SELECT gen_random_uuid(),$1,'old',$2::timestamptz-interval '1 day',$2::timestamptz-interval '1 day',$2::timestamptz-interval '1 day',200 FROM generate_series(1,1005)`, made.Credential.ID, *now); e != nil {
		t.Fatal(e)
	}
	trim, e := s.Begin(ctx, other[1].Token, "", "identity", uuid.New())
	if e != nil {
		t.Fatal(e)
	}
	s.Finish(ctx, trim, 200)
	var count int
	if e = db.QueryRow(ctx, `SELECT count(*) FROM integration_requests WHERE true`).Scan(&count); e != nil || count != 1000 {
		t.Fatalf("unbounded receipts: %d %v", count, e)
	}
	if _, e = db.Exec(ctx, `INSERT INTO store_exit(singleton) VALUES (true)`); e != nil {
		t.Fatal(e)
	}
	if _, e = s.Begin(ctx, made.Token, "inventory.write", "setInventory", uuid.New()); !errors.Is(e, ErrUnauthorized) {
		t.Fatalf("exiting store %v", e)
	}
	if e = s.Revoke(ctx, user, store, made.Credential.ID); e != nil {
		t.Fatal("owner cannot revoke during exit", e)
	}
}

func TestIntegrationCredentialListingKeepsActiveVisible(t *testing.T) {
	s, db, user, store, now := fixture(t)
	ctx := context.Background()
	active, e := s.Create(ctx, user, store, CreateRequest{ID: uuid.New(), Name: "Long-lived ERP", Scopes: []string{"products.read"}, ExpiresAt: now.Add(48 * time.Hour)})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = db.Exec(ctx, `INSERT INTO integration_tokens(id,user_id,name,scopes,token_hash,created_at,expires_at,revoked_at,quota_window)
 SELECT gen_random_uuid(),$1,'Retired',ARRAY['products.read'],uuid_send(gen_random_uuid())||uuid_send(gen_random_uuid()),$2::timestamptz+interval '1 second', $2::timestamptz+interval '1 day',$2::timestamptz,$2::timestamptz FROM generate_series(1,110)`, user, *now); e != nil {
		t.Fatal(e)
	}
	rows, e := s.List(ctx, user, store)
	if e != nil {
		t.Fatal(e)
	}
	if len(rows) != 100 || rows[0].ID != active.Credential.ID {
		t.Fatal("revoked history hid an active credential from owner revocation")
	}
}

func TestIntegrationCredentialDelete(t *testing.T) {
	s, db, user, store, now := fixture(t)
	ctx := context.Background()
	made, e := s.Create(ctx, user, store, CreateRequest{ID: uuid.New(), Name: "Retired ERP", Scopes: []string{"products.read"}, ExpiresAt: now.Add(48 * time.Hour)})
	if e != nil {
		t.Fatal(e)
	}
	id := made.Credential.ID
	if e = s.Delete(ctx, user, store, id); !errors.Is(e, ErrActive) {
		t.Fatalf("an active credential was deletable: %v", e)
	}
	if e = s.Delete(ctx, user, store, uuid.New()); !errors.Is(e, ErrNotFound) {
		t.Fatalf("unknown credential %v", e)
	}
	a, e := s.Begin(ctx, made.Token, "products.read", "listProducts", uuid.New())
	if e != nil {
		t.Fatal(e)
	}
	s.Finish(ctx, a, 200)
	if e = s.Revoke(ctx, user, store, id); e != nil {
		t.Fatal(e)
	}
	if e = s.Delete(ctx, uuid.New(), store, id); !errors.Is(e, ErrForbidden) {
		t.Fatalf("foreign store delete %v", e)
	}
	if e = s.Delete(ctx, user, store, id); e != nil {
		t.Fatal("revoked credential not deletable", e)
	}
	rows, e := s.List(ctx, user, store)
	if e != nil || len(rows) != 0 {
		t.Fatalf("deleted credential still listed %+v %v", rows, e)
	}
	if _, e = s.Get(ctx, user, store, id); !errors.Is(e, ErrNotFound) {
		t.Fatalf("deleted credential readable %v", e)
	}
	if e = s.Delete(ctx, user, store, id); !errors.Is(e, ErrNotFound) {
		t.Fatalf("second delete %v", e)
	}
	if _, e = s.Create(ctx, user, store, CreateRequest{ID: id, Name: "Reuse", Scopes: []string{"products.read"}, ExpiresAt: now.Add(48 * time.Hour)}); !errors.Is(e, ErrExists) {
		t.Fatalf("a deleted credential's ID was reissued: %v", e)
	}
	receipts, e := s.Requests(ctx, user, store)
	if e != nil || len(receipts) != 1 || receipts[0].TokenID != id || receipts[0].CredentialName != "Retired ERP" {
		t.Fatalf("request history lost the deleted credential: %+v %v", receipts, e)
	}

	expiring, e := s.Create(ctx, user, store, CreateRequest{ID: uuid.New(), Name: "Expiring", Scopes: []string{"products.read"}, ExpiresAt: now.Add(24 * time.Hour)})
	if e != nil {
		t.Fatal(e)
	}
	*now = now.Add(25 * time.Hour)
	if e = s.Delete(ctx, user, store, expiring.Credential.ID); e != nil {
		t.Fatal("expired credential not deletable", e)
	}

	// An expired integration that still has a webhook is not deletable until the webhook is removed.
	linked, e := s.Create(ctx, user, store, CreateRequest{ID: uuid.New(), Name: "Warehouse", Scopes: []string{"products.read"}, ExpiresAt: now.Add(24 * time.Hour)})
	if e != nil {
		t.Fatal(e)
	}
	hook, e := s.CommandWebhook(ctx, user, store, linked.Credential.ID, uuid.New(), WebhookCommand{Name: "Warehouse sync", State: "paused", Topics: []string{"product.changed"}})
	if e != nil {
		t.Fatal(e)
	}
	*now = now.Add(25 * time.Hour)
	if e = s.Delete(ctx, user, store, linked.Credential.ID); !errors.Is(e, ErrInUse) {
		t.Fatalf("an integration that still has a webhook was deletable: %v", e)
	}
	if _, e = s.SetWebhookState(ctx, user, store, linked.Credential.ID, hook.ID, hook.Revision, "removed"); e != nil {
		t.Fatal(e)
	}
	if e = s.Delete(ctx, user, store, linked.Credential.ID); e != nil {
		t.Fatal("an expired integration without webhooks not deletable", e)
	}
	if _, e = db.Exec(ctx, `DELETE FROM memberships WHERE user_id=$1`, user); e != nil {
		t.Fatal(e)
	}
	if e = s.Delete(ctx, user, store, expiring.Credential.ID); !errors.Is(e, ErrForbidden) {
		t.Fatalf("former owner delete %v", e)
	}
}

// Scopes are issued only when asked for: a credential that existed before the discount scopes gains
// nothing, and the database refuses a scope outside the published ones.
func TestDiscountScopesAreExplicit(t *testing.T) {
	s, db, user, store, now := fixture(t)
	ctx := context.Background()
	old, e := s.Create(ctx, user, store, CreateRequest{ID: uuid.New(), Name: "Catalog sync", Scopes: []string{"products.read", "products.write", "inventory.read", "inventory.write", "collections.read", "collections.write"}, ExpiresAt: now.Add(24 * time.Hour)})
	if e != nil {
		t.Fatalf("existing six-scope credential: %v", e)
	}
	for _, scope := range []string{"discounts.read", "discounts.write"} {
		if _, e = s.Begin(ctx, old.Token, scope, "integrationListDiscounts", uuid.New()); !errors.Is(e, ErrScope) {
			t.Errorf("a credential issued without %s must not reach discount operations: %v", scope, e)
		}
	}
	reader, e := s.Create(ctx, user, store, CreateRequest{ID: uuid.New(), Name: "Promo reader", Scopes: []string{"discounts.read"}, ExpiresAt: now.Add(24 * time.Hour)})
	if e != nil {
		t.Fatalf("discounts.read must be issuable: %v", e)
	}
	a, e := s.Begin(ctx, reader.Token, "discounts.read", "integrationListDiscounts", uuid.New())
	if e != nil {
		t.Fatalf("discounts.read admission: %v", e)
	}
	s.Finish(ctx, a, 200)
	// Reading does not imply writing, and discount scopes open nothing else.
	for _, scope := range []string{"discounts.write", "products.read"} {
		if _, e = s.Begin(ctx, reader.Token, scope, "integrationCreateDiscount", uuid.New()); !errors.Is(e, ErrScope) {
			t.Errorf("discounts.read must not grant %s: %v", scope, e)
		}
	}
	all, e := s.Create(ctx, user, store, CreateRequest{ID: uuid.New(), Name: "Catalog", Scopes: append([]string{}, Scopes...), ExpiresAt: now.Add(24 * time.Hour)})
	if e != nil || len(all.Credential.Scopes) != 8 {
		t.Fatalf("the eight catalog scopes must be issuable together: %+v %v", all.Credential.Scopes, e)
	}
	if _, e = s.Create(ctx, user, store, CreateRequest{ID: uuid.New(), Name: "Invented", Scopes: []string{"discounts.manage"}, ExpiresAt: now.Add(24 * time.Hour)}); e == nil {
		t.Error("an unknown scope was issued")
	}
	// The constraint itself, past the service: published scopes, at least one.
	insert := func(scopes []string) error {
		_, e := db.Exec(ctx, `INSERT INTO integration_tokens(id,user_id,name,scopes,token_hash,created_at,expires_at,quota_window) SELECT gen_random_uuid(),user_id,'constraint probe',$2,sha256(gen_random_uuid()::text::bytea),created_at,expires_at,quota_window FROM integration_tokens WHERE id=$1`, old.Credential.ID, scopes)
		return e
	}
	if e = insert(Scopes); e != nil {
		t.Errorf("the constraint must accept the catalog scopes: %v", e)
	}
	if e = insert([]string{"discounts.read", "payments.write"}); e == nil {
		t.Error("the constraint accepted an unknown scope")
	}
	if e = insert([]string{}); e == nil {
		t.Error("the constraint accepted a credential without scopes")
	}
}

// published topic. A scope that is not published, or is the app platform's own, is refused by the
// service and by the database.
func TestOwnerCredentialMayHoldEveryPublishedScope(t *testing.T) {
	s, db, user, store, now := fixture(t)
	ctx := context.Background()
	made, e := s.Create(ctx, user, store, CreateRequest{ID: uuid.New(), Name: "Everything", Scopes: slices.Clone(OwnerScopes), ExpiresAt: now.Add(48 * time.Hour)})
	if e != nil || len(made.Credential.Scopes) != len(OwnerScopes) {
		t.Fatalf("every published scope together: %+v %v", made.Credential.Scopes, e)
	}
	for _, scope := range OwnerScopes {
		a, e := s.Begin(ctx, made.Token, scope, "probe", uuid.New())
		if e != nil {
			t.Fatalf("admission with %s: %v", scope, e)
		}
		s.Finish(ctx, a, 200)
		*now = now.Add(time.Second)
	}
	topics := make([]string, 0, len(Topics))
	for _, topic := range Topics {
		if !slices.Contains(OwnerScopes, topic.Scope) {
			t.Errorf("%s needs %s, which no integration can hold", topic.Topic, topic.Scope)
		}
		topics = append(topics, topic.Topic)
	}
	hook, e := s.CommandWebhook(ctx, user, store, made.Credential.ID, uuid.New(), WebhookCommand{Name: "Everything", State: "active", Topics: topics, CallbackURL: "https://erp.example/hooks", SigningSecret: hookSecret})
	if e != nil || len(hook.Topics) != len(Topics) {
		t.Fatalf("every published topic together: %+v %v", hook, e)
	}
	catalog := PublishedCatalog()
	if !slices.Equal(catalog.Scopes, OwnerScopes) || len(catalog.Topics) != len(Topics) {
		t.Errorf("the published catalog is not what the service accepts: %+v", catalog)
	}

	for _, scope := range []string{"orders.read", "shipments.write", "customers.read", "markets.read", "recoveries.read", "recoveries.write", "subscriptions.read", "reviews.read", "reviews.write", "reviews.settings"} {
		if !slices.Contains(catalog.Scopes, scope) {
			t.Errorf("published scope %q missing from owner catalog", scope)
		}
	}
	for _, scope := range []string{"payments.write", "products.manage", "imports.read", "pickup_points.write", ""} {
		if _, e := s.Create(ctx, user, store, CreateRequest{ID: uuid.New(), Name: "Reach", Scopes: []string{scope}, ExpiresAt: now.Add(48 * time.Hour)}); !errors.Is(e, ErrInvalid) {
			t.Errorf("issued unknown scope %q: %v", scope, e)
		}
		if _, e := db.Exec(ctx, `UPDATE integration_tokens SET scopes=ARRAY[$2::text] WHERE id=$1`, made.Credential.ID, scope); e == nil {
			t.Errorf("database admitted unknown scope %q", scope)
		}
	}
	// A scope that was not selected is not granted.
	narrow, e := s.Create(ctx, user, store, CreateRequest{ID: uuid.New(), Name: "Plain", Scopes: []string{"products.read"}, ExpiresAt: now.Add(48 * time.Hour)})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.Begin(ctx, narrow.Token, "orders.read", "integrationListOrders", uuid.New()); !errors.Is(e, ErrScope) {
		t.Errorf("an integration reached an operation outside its scopes: %v", e)
	}
}

// The key is plaintext in two answers only, create and rotate. The database holds its digest, every other
// answer holds nothing of it, and a webhook's signing secret is stored sealed.
func TestCredentialSecretIsShownOnceAndStoredHashed(t *testing.T) {
	s, db, user, store, now := fixture(t)
	ctx := context.Background()
	id := uuid.New()
	made, e := s.Create(ctx, user, store, CreateRequest{ID: id, Name: "ERP", Scopes: []string{"products.read"}, ExpiresAt: now.Add(48 * time.Hour)})
	if e != nil || !strings.HasPrefix(made.Token, "mq_api_") || len(made.Token) != 50 {
		t.Fatalf("create: %q %v", made.Token, e)
	}
	stored := func() (hash []byte, row string) {
		t.Helper()
		if e := db.QueryRow(ctx, `SELECT token_hash,to_jsonb(t)::text FROM integration_tokens t WHERE id=$1`, id).Scan(&hash, &row); e != nil {
			t.Fatal(e)
		}
		return
	}
	digestOf := func(raw string) []byte { sum := sha256.Sum256([]byte(raw)); return sum[:] }
	hash, row := stored()
	if !bytes.Equal(hash, digestOf(made.Token)) || strings.Contains(row, made.Token) || strings.Contains(row, strings.TrimPrefix(made.Token, "mq_api_")) {
		t.Fatal("the key is not stored only as its SHA-256 digest")
	}
	// Nothing but create and rotate answers with it; a repeated create does not issue another.
	if _, e = s.Create(ctx, user, store, CreateRequest{ID: id, Name: "ERP", Scopes: []string{"products.read"}, ExpiresAt: now.Add(48 * time.Hour)}); !errors.Is(e, ErrExists) {
		t.Fatalf("a repeated create: %v", e)
	}
	got, e := s.Integration(ctx, user, store, id)
	if e != nil {
		t.Fatal(e)
	}
	list, e := s.Integrations(ctx, user, store)
	if e != nil {
		t.Fatal(e)
	}
	updated, e := s.Update(ctx, user, store, id, UpdateRequest{ExpectedRevision: 1, Name: "ERP 2", Scopes: []string{"products.read"}})
	if e != nil {
		t.Fatal(e)
	}
	requests, e := s.Requests(ctx, user, store)
	if e != nil {
		t.Fatal(e)
	}
	for name, answer := range map[string]any{"read": got, "list": list, "update": updated, "requests": requests} {
		raw, _ := json.Marshal(answer)
		if strings.Contains(string(raw), "mq_api_") || strings.Contains(string(raw), strings.TrimPrefix(made.Token, "mq_api_")) || strings.Contains(strings.ToLower(string(raw)), "hash") {
			t.Errorf("%s answers with key material: %s", name, raw)
		}
	}

	rotated, e := s.Rotate(ctx, user, store, id, RotateRequest{ExpectedRevision: 2, ExpiresAt: now.Add(72 * time.Hour)})
	if e != nil || rotated.Token == made.Token || !strings.HasPrefix(rotated.Token, "mq_api_") || rotated.Credential.ID != id || rotated.Credential.Revision != 3 {
		t.Fatalf("rotate: %+v %v", rotated.Credential, e)
	}
	if hash, row = stored(); !bytes.Equal(hash, digestOf(rotated.Token)) || strings.Contains(row, rotated.Token) {
		t.Fatal("the rotated key is not stored only as its digest")
	}
	if _, e = s.Begin(ctx, made.Token, "products.read", "listProducts", uuid.New()); !errors.Is(e, ErrUnauthorized) {
		t.Fatalf("the earlier key after rotation: %v", e)
	}
	a, e := s.Begin(ctx, rotated.Token, "products.read", "listProducts", uuid.New())
	if e != nil {
		t.Fatalf("the rotated key: %v", e)
	}
	s.Finish(ctx, a, 200)

	// The signing secret and callback URL of a webhook are sealed at rest and never returned.
	hook := uuid.New()
	answer, e := s.CommandWebhook(ctx, user, store, id, hook, WebhookCommand{Name: "ERP", State: "active", Topics: []string{"product.changed"}, CallbackURL: "https://erp.example/hooks?k=capability", SigningSecret: hookSecret})
	if e != nil {
		t.Fatal(e)
	}
	var sealed []byte
	if e = db.QueryRow(ctx, `SELECT config FROM application_installations WHERE id=$1`, hook).Scan(&sealed); e != nil {
		t.Fatal(e)
	}
	if len(sealed) == 0 || bytes.Contains(sealed, []byte("capability")) || bytes.Contains(sealed, []byte(hookSecret)) {
		t.Fatal("the destination is not sealed at rest")
	}
	if d := opened(t, s, sealed); d.Webhook != hook || d.URL != "https://erp.example/hooks?k=capability" || d.Secret != hookSecret {
		t.Fatalf("the sealed destination: %+v", d)
	}
	raw, _ := json.Marshal(answer)
	if strings.Contains(string(raw), "capability") || strings.Contains(string(raw), hookSecret) {
		t.Fatalf("the webhook answers with its destination: %s", raw)
	}
}

// Rotation and update are writes at an expected revision of a live integration.
func TestIntegrationUpdateAndRotationNeedTheCurrentRevision(t *testing.T) {
	s, db, user, store, now := fixture(t)
	ctx := context.Background()
	id := uuid.New()
	made, e := s.Create(ctx, user, store, CreateRequest{ID: id, Name: "ERP", Scopes: []string{"products.read", "inventory.read"}, ExpiresAt: now.Add(24 * time.Hour)})
	if e != nil || made.Credential.Revision != 1 || made.Credential.Status != "active" {
		t.Fatalf("create %+v %v", made.Credential, e)
	}
	hook, e := s.CommandWebhook(ctx, user, store, id, uuid.New(), WebhookCommand{Name: "Stock", State: "paused", Topics: []string{"inventory.changed"}})
	if e != nil {
		t.Fatal(e)
	}
	for name, c := range map[string]struct {
		user, store, id uuid.UUID
		in              UpdateRequest
		want            error
	}{
		"stale revision":      {user, store, id, UpdateRequest{ExpectedRevision: 2, Name: "ERP", Scopes: []string{"products.read", "inventory.read"}}, ErrConflict},
		"no name":             {user, store, id, UpdateRequest{ExpectedRevision: 1, Name: " ", Scopes: []string{"products.read", "inventory.read"}}, ErrInvalid},
		"no scopes":           {user, store, id, UpdateRequest{ExpectedRevision: 1, Name: "ERP"}, ErrInvalid},
		"a webhook's scope":   {user, store, id, UpdateRequest{ExpectedRevision: 1, Name: "ERP", Scopes: []string{"products.read"}}, ErrScope},
		"non-owner":           {uuid.New(), store, id, UpdateRequest{ExpectedRevision: 1, Name: "ERP", Scopes: []string{"products.read", "inventory.read"}}, ErrForbidden},
		"unknown integration": {user, store, uuid.New(), UpdateRequest{ExpectedRevision: 1, Name: "ERP", Scopes: []string{"products.read", "inventory.read"}}, ErrNotFound},
	} {
		if _, e := s.Update(ctx, c.user, c.store, c.id, c.in); !errors.Is(e, c.want) {
			t.Errorf("update, %s: %v, want %v", name, e, c.want)
		}
	}
	// Once the webhook is removed, the scope it needed can go; the key and its expiry are untouched.
	if _, e = s.SetWebhookState(ctx, user, store, id, hook.ID, hook.Revision, "removed"); e != nil {
		t.Fatal(e)
	}
	updated, e := s.Update(ctx, user, store, id, UpdateRequest{ExpectedRevision: 1, Name: " Warehouse ", Scopes: []string{"orders.read", "products.read"}})
	if e != nil || updated.Name != "Warehouse" || !slices.Equal(updated.Scopes, []string{"orders.read", "products.read"}) || updated.Revision != 2 || !updated.ExpiresAt.Equal(made.Credential.ExpiresAt.Truncate(time.Microsecond)) {
		t.Fatalf("update %+v %v", updated, e)
	}
	if _, e = s.Begin(ctx, made.Token, "inventory.read", "integrationListInventory", uuid.New()); !errors.Is(e, ErrScope) {
		t.Errorf("a scope taken away still admits: %v", e)
	}
	a, e := s.Begin(ctx, made.Token, "orders.read", "integrationListOrders", uuid.New())
	if e != nil {
		t.Fatalf("a scope just added: %v", e)
	}
	s.Finish(ctx, a, 200)

	for name, c := range map[string]struct {
		in   RotateRequest
		want error
	}{
		"stale revision":  {RotateRequest{ExpectedRevision: 1, ExpiresAt: now.Add(48 * time.Hour)}, ErrConflict},
		"expiry too soon": {RotateRequest{ExpectedRevision: 2, ExpiresAt: now.Add(time.Hour)}, ErrInvalid},
		"expiry too far":  {RotateRequest{ExpectedRevision: 2, ExpiresAt: now.Add((MaxLifetimeDays + 1) * 24 * time.Hour)}, ErrInvalid},
	} {
		if _, e := s.Rotate(ctx, user, store, id, c.in); !errors.Is(e, c.want) {
			t.Errorf("rotate, %s: %v, want %v", name, e, c.want)
		}
	}
	if _, e = s.Rotate(ctx, uuid.New(), store, id, RotateRequest{ExpectedRevision: 2, ExpiresAt: now.Add(48 * time.Hour)}); !errors.Is(e, ErrForbidden) {
		t.Errorf("rotate by a non-owner: %v", e)
	}
	// An expired integration is renewed by rotation, up to the longest lifetime.
	*now = now.Add(25 * time.Hour)
	if got, e := s.Get(ctx, user, store, id); e != nil || got.Status != "expired" {
		t.Fatalf("after its expiry: %+v %v", got, e)
	}
	renewed, e := s.Rotate(ctx, user, store, id, RotateRequest{ExpectedRevision: 2, ExpiresAt: now.Add(MaxLifetimeDays * 24 * time.Hour)})
	if e != nil || renewed.Credential.Status != "active" || renewed.Credential.Revision != 3 || renewed.Credential.Name != "Warehouse" {
		t.Fatalf("renewal %+v %v", renewed.Credential, e)
	}
	if a, e = s.Begin(ctx, renewed.Token, "orders.read", "integrationListOrders", uuid.New()); e != nil {
		t.Fatalf("the renewed key: %v", e)
	}
	s.Finish(ctx, a, 200)
	if _, e = s.Begin(ctx, made.Token, "orders.read", "integrationListOrders", uuid.New()); !errors.Is(e, ErrUnauthorized) {
		t.Errorf("the expired key after renewal: %v", e)
	}
	// Revocation is final: nothing is updated or rotated afterwards, and the revision records it once.
	if e = s.Revoke(ctx, user, store, id); e != nil {
		t.Fatal(e)
	}
	if e = s.Revoke(ctx, user, store, id); e != nil {
		t.Fatal(e)
	}
	got, e := s.Get(ctx, user, store, id)
	if e != nil || got.Status != "revoked" || got.Revision != 4 {
		t.Fatalf("after revocation: %+v %v", got, e)
	}
	if _, e = s.Rotate(ctx, user, store, id, RotateRequest{ExpectedRevision: 4, ExpiresAt: now.Add(48 * time.Hour)}); !errors.Is(e, ErrConflict) {
		t.Errorf("rotating a revoked integration: %v", e)
	}
	if _, e = s.Update(ctx, user, store, id, UpdateRequest{ExpectedRevision: 4, Name: "Back", Scopes: []string{"products.read"}}); !errors.Is(e, ErrConflict) {
		t.Errorf("updating a revoked integration: %v", e)
	}
	if _, e = s.Begin(ctx, renewed.Token, "orders.read", "integrationListOrders", uuid.New()); !errors.Is(e, ErrUnauthorized) {
		t.Errorf("a revoked integration's key: %v", e)
	}
	var revoked int
	if e = db.QueryRow(ctx, `SELECT count(*) FROM integration_tokens WHERE id=$1 AND revoked_at IS NOT NULL`, id).Scan(&revoked); e != nil || revoked != 1 {
		t.Fatalf("revocation not recorded: %d %v", revoked, e)
	}
}

// K-08: refusals do not queue on the store row; only a request that may be admitted takes it.
func TestRejectedAdmissionDoesNotWaitForStoreLock(t *testing.T) {
	s, db, user, store, now := fixture(t)
	ctx := context.Background()
	newToken := func(name string) Created {
		t.Helper()
		c, err := s.Create(ctx, user, store, CreateRequest{ID: uuid.New(), Name: name, Scopes: []string{"products.read"}, ExpiresAt: now.Add(24 * time.Hour)})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	revoked, spent, valid := newToken("Revoked"), newToken("Spent"), newToken("Valid")
	if err := s.Revoke(ctx, user, store, revoked.Credential.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `UPDATE integration_tokens SET quota_window=$2, quota_used=120 WHERE id=$1`, spent.Credential.ID, now.Truncate(time.Minute)); err != nil {
		t.Fatal(err)
	}
	held, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Rollback(ctx)
	if _, err := held.Exec(ctx, `SELECT singleton FROM stores WHERE singleton FOR NO KEY UPDATE`); err != nil {
		t.Fatal(err)
	}
	quick, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if _, err := s.Begin(quick, revoked.Token, "products.read", "listProducts", uuid.New()); !errors.Is(err, ErrUnauthorized) {
		t.Errorf("revoked token while the store row is held: %v", err)
	}
	if _, err := s.Begin(quick, spent.Token, "products.read", "listProducts", uuid.New()); !errors.Is(err, ErrRate) {
		t.Errorf("over-quota token while the store row is held: %v", err)
	}
	if err := held.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	a, err := s.Begin(ctx, valid.Token, "products.read", "listProducts", uuid.New())
	if err != nil || a.StoreID != store {
		t.Fatalf("valid token after the lock: %+v %v", a, err)
	}
	s.Finish(ctx, a, 200)
}
