package externalapps

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"tabcommerce.io/api/internal/modules/integrations"
	"tabcommerce.io/platform/externalapp"
	"tabcommerce.io/platform/sealedbox"
)

func TestReauthorizeReplacesScopesAndRestoresCredentials(t *testing.T) {
	f := setup(t)
	r := f.grant(t)
	p := f.issue(t, r)
	f.invalid(t, r)
	f.request.Scope = "products.read"
	doc, e := externalapp.ParseManifest(clientID, []byte(strings.ReplaceAll(body(clientID), "orders.read", "products.read")), integrations.OwnerScopes, false)
	if e != nil {
		t.Fatal(e)
	}
	f.fetch.cache[clientID] = &result{doc: doc, expires: time.Now().Add(time.Hour)}
	q := f.issue(t, f.grant(t))
	f.check(t, `SELECT EXISTS(SELECT FROM audit_events WHERE action='external_app.reauthorize' AND changes->>'client_id'=$1 AND changes->'scopes_before'='["orders.read"]'::jsonb AND changes->'scopes_after'='["products.read"]'::jsonb)`, clientID)
	if p.InstallationID != q.InstallationID || q.Scope != "products.read" {
		t.Fatal("grant did not replace scopes")
	}
	f.invalid(t, r)
	f.invalid(t, refresh(p))
	f.admit(t, p, integrations.ErrUnauthorized)
	f.admit(t, q, nil)
	f.check(t, `SELECT a.scopes=i.scopes AND a.scopes=ARRAY['products.read'] AND a.metadata=$1 AND EXISTS(SELECT FROM audit_events WHERE action='external_app.reauthorize') FROM external_apps a JOIN integration_tokens i ON a.token_id=i.id`, doc.Snapshot)
}

func TestRefreshDuringReauthorization(t *testing.T) {
	f := setup(t)
	r := f.grant(t)
	p := f.issue(t, r)
	a, b := f.race(t, refresh(p), f.grant(t))
	if b.err != nil {
		t.Fatal(b.err)
	}
	if a.err == nil {
		f.invalid(t, refresh(a.p))
		f.admit(t, a.p, integrations.ErrUnauthorized)
	} else if !errors.Is(a.err, ErrInvalidGrant) {
		t.Fatal(a.err)
	}
	f.invalid(t, r)
	f.invalid(t, refresh(p))
	f.admit(t, b.p, nil)
	f.issue(t, refresh(b.p))
}

func TestReinstallCreatesNewInstallation(t *testing.T) {
	f := setup(t)
	p := f.issue(t, f.grant(t))
	f.exec(t, `WITH apps AS (UPDATE external_apps SET state='uninstalled',family_hash=NULL,refresh_hash=NULL,uninstalled_at=now(),purge_at=now()+interval '1 day' RETURNING token_id) UPDATE integration_tokens SET revoked_at=now() WHERE id IN (SELECT token_id FROM apps)`)
	f.admit(t, p, integrations.ErrUnauthorized)
	q := f.issue(t, f.grant(t))
	if p.InstallationID == q.InstallationID {
		t.Fatal("reused installation")
	}
	f.invalid(t, refresh(p))
	f.admit(t, q, nil)
}

func TestExchangeRechecksStoreCapacity(t *testing.T) {
	f := setup(t)
	r := f.grant(t)
	f.exec(t, `WITH tokens AS (
 INSERT INTO integration_tokens(kind,id,name,token_hash,scopes,created_at,expires_at,quota_window)
 SELECT 'app',gen_random_uuid(),'demo',sha256(i::text::bytea),'{products.read}',now(),now()+interval '1 hour',now()
 FROM generate_series(1,25) i RETURNING id)
 INSERT INTO external_apps(client_id,name,metadata,manifest_digest,scopes,token_id,family_hash,refresh_hash)
 SELECT 'https://example.org/'||id,'demo','{}',sha256('{}'),'{products.read}',id,sha256(id::text::bytea),sha256('refresh') FROM tokens`)
	f.invalid(t, r)
	f.check(t, "SELECT redeemed_at IS NULL AND (SELECT count(*) FROM external_apps)=25 FROM external_app_codes")
}

func TestReauthorizationTrimsSubscriptions(t *testing.T) {
	f := setup(t)
	key, _ := sealedbox.GenerateKey()
	f.WithSealing(key)
	doc, e := externalapp.ParseManifest(clientID, []byte(strings.Replace(body(clientID), `"manifest_version":1`, `"manifest_version":1,"webhook_hosts":["example.com"]`, 1)), integrations.OwnerScopes, false)
	if e != nil {
		t.Fatal(e)
	}
	f.fetch.cache[clientID] = &result{doc: doc, expires: time.Now().Add(time.Hour)}
	pair := f.issue(t, f.grant(t))
	s := integrations.New(integrations.Deps{DB: f.db, Sealing: key})
	a, e := s.Begin(t.Context(), pair.AccessToken, "", "webhooks", uuid.New())
	if e != nil {
		t.Fatal(e)
	}
	_, e = s.AppCommandWebhook(t.Context(), a, uuid.New(), integrations.WebhookCommand{Name: "demo", State: "active", Topics: []string{"order.paid"}, CallbackURL: "https://example.com/cb", SigningSecret: strings.Repeat("x", 32)})
	if e != nil {
		t.Fatal(e)
	}
	f.issue(t, f.grant(t))
	f.check(t, "SELECT desired_state='active' AND config IS NOT NULL FROM application_installations")
	doc, e = externalapp.ParseManifest(clientID, []byte(body(clientID)), integrations.OwnerScopes, false)
	if e != nil {
		t.Fatal(e)
	}
	f.fetch.cache[clientID] = &result{doc: doc, expires: time.Now().Add(time.Hour)}
	f.issue(t, f.grant(t))
	f.check(t, "SELECT desired_state='removed' AND config IS NULL FROM application_installations")
}
