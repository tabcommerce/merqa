package externalapps

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"tabcommerce.io/api/internal/modules/integrations"
	"tabcommerce.io/platform/externalapp"
	appidentity "tabcommerce.io/platform/externalapp/identity"
	"tabcommerce.io/platform/sealedbox"
)

func launchFixture(t *testing.T) (fixture, TokenResponse, LaunchRequest) {
	t.Helper()
	f := setup(t)
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	f.WithSealing(key)
	raw := strings.Replace(body(clientID), `"manifest_version":1`, `"manifest_version":1,"embed":{"url":"https://example.com/admin","protocol":1}`, 1)
	doc, err := externalapp.ParseManifest(clientID, []byte(raw), []string{"orders.read"}, false)
	if err != nil {
		t.Fatal(err)
	}
	f.fetch.cache[clientID].doc = doc
	p := f.issue(t, f.grant(t))
	in := LaunchRequest{UserID: f.owner, StoreID: p.StoreID, InstallationID: p.InstallationID, Login: randomSecret(32), Nonce: randomSecret(32), ExpectedRevision: 1}
	f.exec(t, `INSERT INTO sessions(token_hash,user_id,expires_at) VALUES($1,$2,now()+interval '1 hour')`, digest(in.Login), f.owner)
	return f, p, in
}

func TestAppIDToken(t *testing.T) {
	f, p, in := launchFixture(t)
	ctx := t.Context()
	out, err := f.Launch(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	next, _ := sealedbox.GenerateKey()
	replica := New(f.db, issuer, nil).WithSealing(next.WithPrevious(f.sealing))
	set, err := replica.JWKS(ctx)
	if err != nil || len(set.Keys) != 2 {
		t.Fatalf("rotation %v", err)
	}
	now := time.Now()
	check := func(raw, aud, iss string, at time.Time, want bool) {
		t.Helper()
		c, e := appidentity.VerifyIDToken(set, raw, iss, aud, at)
		if (e == nil) != want || want && (c.Subject != f.owner.String() || c.InstallationID != p.InstallationID || c.Nonce != in.Nonce || c.StoreID != p.StoreID || c.ExpiresAt.Time.Sub(c.IssuedAt.Time) != time.Minute) {
			t.Fatalf("validation: %v, want %v", e, want)
		}
	}
	check(out.IDToken, clientID, issuer, now, true)
	check(out.IDToken+"a", clientID, issuer, now, false)
	check(out.IDToken, clientID+"/other", issuer, now, false)
	check(out.IDToken, clientID, issuer+"/other", now, false)
	check(out.IDToken, clientID, issuer, now.Add(time.Minute), false)
	check(out.IDToken, clientID, issuer, now.Add(-time.Minute), false)
	set.Keys = set.Keys[:1]
	check(out.IDToken, clientID, issuer, now, false)
}

func TestOnlineGrant(t *testing.T) {
	f, p, in := launchFixture(t)
	ctx := t.Context()
	out, err := f.Launch(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	replica := New(f.db, issuer, nil).WithSealing(f.sealing)
	x := OnlineRequest{ClientID: clientID, IDToken: out.IDToken, AccessToken: p.AccessToken}
	wrong := x
	wrong.AccessToken = "mq_at_" + randomSecret(32)
	if _, err := replica.ExchangeOnline(ctx, wrong); !errors.Is(err, ErrInvalidGrant) {
		t.Fatal(err)
	}
	g, err := replica.ExchangeOnline(ctx, x)
	if err != nil || g.UserID != f.owner || g.ExpiresIn > 3600 || g.Scope != "orders.read" {
		t.Fatalf("exchange %v", err)
	}
	var confirmed bool
	if err := f.db.QueryRow(ctx, "SELECT confirmed FROM external_apps WHERE id=$1", p.InstallationID).Scan(&confirmed); err != nil || !confirmed {
		t.Fatal("exchange must confirm the presented offline credential", err)
	}
	if _, err := replica.ExchangeOnline(ctx, x); !errors.Is(err, ErrInvalidGrant) {
		t.Fatal("replay", err)
	}
	api := integrations.New(integrations.Deps{DB: f.db})
	admit := func(raw, scope string, want error) {
		t.Helper()
		a, e := api.Begin(ctx, raw, scope, "integrationListOrders", uuid.New())
		if !errors.Is(e, want) {
			t.Fatalf("want %v got %v", want, e)
		}
		if e == nil {
			if !a.Online || a.UserID != f.owner || a.InstallationID == nil || *a.InstallationID != p.InstallationID {
				t.Fatal("lost attribution")
			}
			api.Finish(ctx, a, 200)
		}
	}
	admit(out.IDToken, "orders.read", integrations.ErrUnauthorized)
	admit(g.AccessToken, "orders.read", nil)
	admit(g.AccessToken, "orders.write", integrations.ErrScope)
	p = f.issue(t, refresh(p))
	admit(g.AccessToken, "orders.read", nil)
	f.exec(t, "DELETE FROM sessions")
	admit(g.AccessToken, "orders.read", integrations.ErrUnauthorized)
	f.admit(t, p, nil)
}

func TestAppIDTokenBinding(t *testing.T) {
	f, _, in := launchFixture(t)
	for _, change := range []func(*LaunchRequest){
		func(r *LaunchRequest) { r.Login = randomSecret(32) },
		func(r *LaunchRequest) { r.StoreID = uuid.New() },
		func(r *LaunchRequest) { r.UserID = uuid.New() },
		func(r *LaunchRequest) { r.InstallationID = uuid.New() },
		func(r *LaunchRequest) { r.ExpectedRevision++ },
		func(r *LaunchRequest) { r.Nonce = "" },
	} {
		bad := in
		change(&bad)
		if _, err := f.Launch(t.Context(), bad); err == nil {
			t.Fatal("invalid launch accepted")
		}
	}
	f.issuer = "https://EXAMPLE.com:443"
	if _, err := f.Launch(t.Context(), in); !errors.Is(err, ErrEmbed) {
		t.Fatal("same-origin embed", err)
	}
	f.issuer = issuer
	f.WithSealing(nil)
	if _, err := f.Launch(t.Context(), in); err == nil {
		t.Fatal("missing key accepted")
	}
}

func TestOnlineEmployee(t *testing.T) {
	f, p, in := launchFixture(t)
	ctx := t.Context()
	in.UserID = uuid.New()
	role := uuid.New()
	f.exec(t, "INSERT INTO users(id,email,name,password_hash) VALUES($1,'employee@example.com','employee','hash')", in.UserID)
	f.exec(t, "INSERT INTO team_roles(id,name,permissions) VALUES($1,'Support','{orders.read}')", role)
	f.exec(t, "INSERT INTO team_members(user_id,role,role_id) VALUES($1,'custom',$2)", in.UserID, role)
	f.exec(t, "UPDATE sessions SET user_id=$1,expires_at=now()+interval '3 days'", in.UserID)
	if _, err := f.Launch(ctx, in); err == nil {
		t.Fatal("no app permission")
	}
	f.exec(t, "UPDATE team_roles SET permissions='{external_apps.use}'")
	if _, err := f.Launch(ctx, in); err == nil {
		t.Fatal("no shared scope")
	}
	f.exec(t, "UPDATE team_roles SET permissions='{external_apps.use,orders.read}'")
	f.exec(t, "UPDATE integration_tokens SET scopes='{orders.read,orders.write}'")
	f.exec(t, "UPDATE external_apps SET scopes='{orders.read,orders.write}'")
	out, err := f.Launch(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	g, err := f.ExchangeOnline(ctx, OnlineRequest{ClientID: clientID, IDToken: out.IDToken, AccessToken: p.AccessToken})
	if err != nil || g.UserID != in.UserID || g.Scope != "orders.read" || g.ExpiresIn != 86400 {
		t.Fatal("wrong grant", err)
	}
	api := integrations.New(integrations.Deps{DB: f.db})
	a, err := api.Begin(ctx, g.AccessToken, "orders.read", "integrationListOrders", uuid.New())
	if err != nil || a.UserID != in.UserID || !a.Online {
		t.Fatal("member missing", err)
	}
	api.Finish(ctx, a, 200)
	if _, err = api.Begin(ctx, g.AccessToken, "orders.write", "integrationUpdateOrder", uuid.New()); !errors.Is(err, integrations.ErrScope) {
		t.Fatal("escalation", err)
	}
	pending, err := f.Launch(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	f.exec(t, "UPDATE team_roles SET revision=revision+1")
	if _, err := f.ExchangeOnline(ctx, OnlineRequest{ClientID: clientID, IDToken: pending.IDToken, AccessToken: p.AccessToken}); !errors.Is(err, ErrInvalidGrant) {
		t.Fatal("role changed before exchange", err)
	}
	if _, err = api.Begin(ctx, g.AccessToken, "orders.read", "integrationListOrders", uuid.New()); !errors.Is(err, integrations.ErrUnauthorized) {
		t.Fatal("stale role", err)
	}
	f.exec(t, "UPDATE team_members SET suspended_at=now()")
	if _, err = f.Launch(ctx, in); err == nil {
		t.Fatal("suspended employee")
	}
}

func TestOnlineGrantRevocation(t *testing.T) {
	f, p, in := launchFixture(t)
	ctx := t.Context()
	api := integrations.New(integrations.Deps{DB: f.db})
	for _, step := range []string{"revoke", "expire", "uninstall"} {
		out, err := f.Launch(ctx, in)
		if err != nil {
			t.Fatal(err)
		}
		x := OnlineRequest{ClientID: clientID, IDToken: out.IDToken, AccessToken: p.AccessToken}
		g, err := f.ExchangeOnline(ctx, x)
		if err != nil {
			t.Fatal(err)
		}
		switch step {
		case "revoke":
			if err := f.Revoke(ctx, clientID, g.AccessToken); err != nil {
				t.Fatal(err)
			}
			f.admit(t, p, nil)
		case "expire":
			f.exec(t, "UPDATE external_app_online_access SET expires_at=now()")
		case "uninstall":
			if _, err := f.Uninstall(ctx, f.owner, p.InstallationID, 1, "retain"); err != nil {
				t.Fatal(err)
			}
			if _, err = f.Launch(ctx, in); err == nil {
				t.Fatal("uninstalled app launched")
			}
		}
		if _, err := f.ExchangeOnline(ctx, x); !errors.Is(err, ErrInvalidGrant) {
			t.Fatal("replay after", step, err)
		}
		if _, err = api.Begin(ctx, g.AccessToken, "orders.read", "integrationListOrders", uuid.New()); !errors.Is(err, integrations.ErrUnauthorized) {
			t.Fatal(step, err)
		}
	}
}

func TestOnlineExchangeConcurrent(t *testing.T) {
	f, p, in := launchFixture(t)
	ctx := t.Context()
	out, err := f.Launch(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	x := OnlineRequest{ClientID: clientID, IDToken: out.IDToken, AccessToken: p.AccessToken}
	results := make(chan error, 2)
	for range 2 {
		go func() {
			_, err := New(f.db, issuer, nil).WithSealing(f.sealing).ExchangeOnline(ctx, x)
			results <- err
		}()
	}
	a, b := <-results, <-results
	if a != nil {
		a, b = b, a
	}
	if a != nil || !errors.Is(b, ErrInvalidGrant) {
		t.Fatal("expected one successful exchange", a, b)
	}
}
