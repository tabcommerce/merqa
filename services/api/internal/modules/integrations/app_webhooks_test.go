package integrations

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

func appHookFixture(t *testing.T) (*Service, Admission, uuid.UUID) {
	s, db, user, _, _ := fixture(t)
	raw, id := seedApp(t, s, user)
	if _, err := db.Exec(t.Context(), `UPDATE external_apps SET metadata='{"merqa":{"webhook_hosts":["erp.example"]}}' WHERE token_id=$1`, id); err != nil {
		t.Fatal(err)
	}
	a, e := s.Begin(t.Context(), raw, "", "webhooks", uuid.New())
	if e != nil {
		t.Fatal(e)
	}
	return s, a, user
}
func TestAppSeesOnlyItsOwnWebhooks(t *testing.T) {
	s, a, user := appHookFixture(t)
	ctx := t.Context()
	owner := integrationWith(t, s, user, a.StoreID, time.Now(), "products.read")
	ownerID := owner.Credential.ID
	in := activeHook("product.changed")
	other, e := s.CommandWebhook(ctx, user, a.StoreID, ownerID, uuid.New(), in)
	if e != nil {
		t.Fatal(e)
	}
	own, e := s.AppCommandWebhook(ctx, a, uuid.New(), in)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.Webhook(ctx, user, a.StoreID, a.ID, own.ID); !errors.Is(e, ErrWebhookNotFound) {
		t.Fatal(e)
	}
	if _, e = s.WebhookDeliveries(ctx, user, a.StoreID, a.ID, own.ID, ""); !errors.Is(e, ErrWebhookNotFound) {
		t.Fatal(e)
	}
	if _, e = s.AppWebhook(ctx, a, other.ID); !errors.Is(e, ErrWebhookNotFound) {
		t.Fatal(e)
	}
	if _, e = s.AppCommandWebhook(ctx, a, other.ID, in); !errors.Is(e, ErrWebhookNotFound) {
		t.Fatal(e)
	}
	if _, e = s.AppRetryDelivery(ctx, a, other.ID, uuid.New()); !errors.Is(e, ErrWebhookNotFound) {
		t.Fatal(e)
	}
	if hooks, e := s.AppWebhooks(ctx, a); e != nil || len(hooks) != 1 || hooks[0].ID != own.ID {
		t.Fatal(e)
	}
	if _, err := s.deps.DB.Exec(ctx, `WITH parent AS (INSERT INTO integration_tokens(kind,id,name,token_hash,scopes,created_at,expires_at,quota_window)
 VALUES('app',gen_random_uuid(),'second',sha256('second'),'{products.read}',now(),now()+interval '1 hour',now()) RETURNING id)
 INSERT INTO external_apps(client_id,name,metadata,manifest_digest,scopes,token_id,family_hash,refresh_hash)
 SELECT 'https://other.example/app','second','{}',sha256('{}'),'{products.read}',id,sha256('second'),sha256('refresh') FROM parent`); err != nil {
		t.Fatal(err)
	}
	var second Admission
	if err := s.deps.DB.QueryRow(ctx, `SELECT token_id,id,client_id FROM external_apps WHERE name='second'`).Scan(&second.ID, &second.InstallationID, &second.ClientID); err != nil {
		t.Fatal(err)
	}
	second.StoreID = a.StoreID
	if _, e = s.AppWebhook(ctx, second, own.ID); !errors.Is(e, ErrWebhookNotFound) {
		t.Fatal(e)
	}
	if _, e = s.AppSetWebhookState(ctx, second, own.ID, 1, "removed"); !errors.Is(e, ErrWebhookNotFound) {
		t.Fatal(e)
	}
}
func TestAppWebhookCallbackHostMustBeRegistered(t *testing.T) {
	s, a, _ := appHookFixture(t)
	for _, raw := range []string{"https://foo.erp.example", "https://erp.example.evil", "https://other.example", "https://erp.example:443", "https://erp.example@other.example", "https://127.0.0.1", "http://erp.example", ""} {
		in := activeHook("product.changed")
		in.CallbackURL = raw
		if raw == "" {
			in.SigningSecret = ""
			in.State = "paused"
		}
		if _, e := s.AppCommandWebhook(t.Context(), a, uuid.New(), in); !errors.Is(e, ErrInvalid) {
			t.Fatalf("%s: %v", raw, e)
		}
	}
}
func TestAppWebhookTopicsNeedGrantedScopes(t *testing.T) {
	s, a, _ := appHookFixture(t)
	a.Scopes = []string{"orders.read"}
	if _, e := s.AppCommandWebhook(t.Context(), a, uuid.New(), activeHook("order.paid")); !errors.Is(e, ErrScope) {
		t.Fatal(e)
	}
	if _, e := s.AppCommandWebhook(t.Context(), a, uuid.New(), activeHook("app.uninstalled")); !errors.Is(e, ErrInvalid) {
		t.Fatal(e)
	}
}
func TestReducingScopesTrimsAppWebhooks(t *testing.T) {
	s, a, _ := appHookFixture(t)
	ctx := t.Context()
	if _, e := s.deps.DB.Exec(ctx, `UPDATE external_apps SET scopes='{products.read,orders.read}'`); e != nil {
		t.Fatal(e)
	}
	first, e := s.AppCommandWebhook(ctx, a, uuid.New(), activeHook("product.changed", "order.paid"))
	if e != nil {
		t.Fatal(e)
	}
	last, e := s.AppCommandWebhook(ctx, a, uuid.New(), activeHook("order.paid"))
	if e != nil {
		t.Fatal(e)
	}
	delivery := queue(t, s, a.StoreID, first.ID, 1, "pending", time.Now())
	if e = TrimAppWebhooks(ctx, sqlc.New(s.deps.DB), a.ID, []string{"products.read"}, nil, nil, time.Now()); e != nil {
		t.Fatal(e)
	}
	if r, e := s.AppWebhook(ctx, a, first.ID); e != nil || !slices.Equal(r.Topics, []string{"product.changed"}) || r.Revision != 2 {
		t.Fatal(r, e)
	}
	if r, e := s.AppWebhook(ctx, a, last.ID); e != nil || r.Status != "removed" {
		t.Fatal(r, e)
	}
	if state, _ := queuedState(t, s, delivery); state != "cancelled" {
		t.Fatal(state)
	}
}
func TestAppWebhookLimitsAndRedaction(t *testing.T) {
	s, a, _ := appHookFixture(t)
	ctx := t.Context()
	in := activeHook("product.changed")
	for range 5 {
		if _, e := s.AppCommandWebhook(ctx, a, uuid.New(), in); e != nil {
			t.Fatal(e)
		}
	}
	if _, e := s.AppCommandWebhook(ctx, a, uuid.New(), in); !errors.Is(e, ErrInvalid) {
		t.Fatal(e)
	}
	hooks, e := s.AppWebhooks(ctx, a)
	data, _ := json.Marshal(hooks)
	if e != nil || len(hooks) != 5 || strings.Contains(string(data), in.SigningSecret) || strings.Contains(string(data), in.CallbackURL) {
		t.Fatal("unsafe or incomplete listing", e)
	}
}

func TestAppWebhookDevelopmentRequiresLocalClientAndRegisteredPort(t *testing.T) {
	s, a, user := appHookFixture(t)
	owner := integrationWith(t, s, user, a.StoreID, time.Now(), "products.read")
	const local = "http://localhost:3000/client"
	ctx := t.Context()
	register := func(client string) {
		*a.ClientID = client
		snapshot := []byte(`{"client_id":"` + client + `","merqa":{"webhook_hosts":["127.0.0.1:1234","localhost","erp.example"]}}`)
		if _, err := s.deps.DB.Exec(ctx, `UPDATE external_apps SET client_id=$1,metadata=$2 WHERE token_id=$3`, client, snapshot, a.ID); err != nil {
			t.Fatal(err)
		}
	}
	in := activeHook("product.changed")
	in.CallbackURL = "http://127.0.0.1:1234/hooks?a=b"
	t.Setenv("APP_ENV", "development")
	register("https://erp.example/client")
	if _, err := s.AppCommandWebhook(ctx, a, uuid.New(), in); !errors.Is(err, ErrInvalid) {
		t.Fatal("public client", err)
	}
	register(local)
	if _, err := s.CommandWebhook(ctx, user, a.StoreID, owner.Credential.ID, uuid.New(), in); !errors.Is(err, ErrInvalid) {
		t.Fatal("owner webhook", err)
	}
	for _, env := range []string{"", "production", "test", "development ", "Development"} {
		t.Setenv("APP_ENV", env)
		if _, err := s.AppCommandWebhook(ctx, a, uuid.New(), in); !errors.Is(err, ErrInvalid) {
			t.Fatal(env, err)
		}
	}
	t.Setenv("APP_ENV", "development")
	for _, bad := range []string{"http://127.0.0.1:1235/hooks", "http://127.0.0.1", "http://localhost:1234", "http://localhost:80", "http://user@localhost", "http://localhost/#secret", "http://localhost:", "http://[localhost]", "http://erp.example", "http://localhost.evil", "http://127.0.0.2:1234", "http://10.0.0.1", "https://localhost", "http://localhost/has space"} {
		in.CallbackURL = bad
		if _, err := s.AppCommandWebhook(ctx, a, uuid.New(), in); !errors.Is(err, ErrInvalid) {
			t.Fatal(bad, err)
		}
	}
	for _, good := range []string{"http://127.0.0.1:1234/hooks?a=b", "http://localhost/notify", "https://erp.example/hook"} {
		in.CallbackURL = good
		if _, err := s.AppCommandWebhook(ctx, a, uuid.New(), in); err != nil {
			t.Fatal(good, err)
		}
	}
}
