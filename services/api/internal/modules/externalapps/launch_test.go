package externalapps

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"tabcommerce.io/platform/externalapp"
)

func launchFixture(t *testing.T) (fixture, TokenResponse, LaunchRequest) {
	t.Helper()
	f := setup(t)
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

func TestAppLogin(t *testing.T) {
	f, p, in := launchFixture(t)
	ctx := t.Context()
	for _, change := range []func(*LaunchRequest){
		func(r *LaunchRequest) { r.UserID = uuid.New() },
		func(r *LaunchRequest) { r.StoreID = uuid.New() },
		func(r *LaunchRequest) { r.InstallationID = uuid.New() },
		func(r *LaunchRequest) { r.Login = randomSecret(32) },
		func(r *LaunchRequest) { r.ExpectedRevision++ },
		func(r *LaunchRequest) { r.Nonce = "" },
	} {
		bad := in
		change(&bad)
		if _, err := f.Launch(ctx, bad); err == nil {
			t.Fatal("invalid launch accepted")
		}
	}
	f.issuer = "https://EXAMPLE.com:443"
	if _, err := f.Launch(ctx, in); err == nil {
		t.Fatal("same-origin embed allowed")
	}
	f.issuer = issuer
	out, err := f.Launch(ctx, in)
	if err != nil || out.URL != "https://example.com/admin" || out.Protocol != 1 || out.Nonce != in.Nonce || out.Issuer != issuer {
		t.Fatal("launch", err)
	}
	ex := AppSessionRequest{Action: "exchange", AccessToken: p.AccessToken, ClientID: clientID, Credential: out.Ticket, Nonce: in.Nonce}
	for _, change := range []func(*AppSessionRequest){
		func(r *AppSessionRequest) { r.ClientID += "/other" },
		func(r *AppSessionRequest) { r.Nonce = randomSecret(32) },
		func(r *AppSessionRequest) { r.AccessToken = "mq_at_" + randomSecret(32) },
		func(r *AppSessionRequest) { r.Action = "introspect" },
	} {
		bad := ex
		change(&bad)
		if _, err := f.AppSession(ctx, bad); !errors.Is(err, ErrInvalidGrant) {
			t.Fatal("invalid exchange", err)
		}
	}
	type result struct {
		response AppSessionResponse
		err      error
	}
	ch := make(chan result, 2)
	for range 2 {
		go func() {
			reply, err := f.AppSession(ctx, ex)
			ch <- result{reply, err}
		}()
	}
	a, b := <-ch, <-ch
	if a.err != nil {
		a, b = b, a
	}
	got := a.response
	if a.err != nil || !errors.Is(b.err, ErrInvalidGrant) || got.SessionToken == "" ||
		got.UserID != f.owner || got.Role != "owner" || got.StoreID != p.StoreID || got.InstallationID != p.InstallationID ||
		got.Nonce != in.Nonce || got.ClientID != clientID || got.Issuer != issuer {
		t.Fatalf("exchange %v, %v", a.err, b.err)
	}
	check := ex
	check.Action, check.Credential = "introspect", got.SessionToken
	if _, err := New(f.db, issuer, time.Now).AppSession(ctx, check); !errors.Is(err, ErrInvalidGrant) {
		t.Fatal("survived restart", err)
	}
	next := f.issue(t, refresh(p))
	if _, err := f.AppSession(ctx, check); !errors.Is(err, ErrInvalidGrant) {
		t.Fatal("old access token", err)
	}
	check.AccessToken = next.AccessToken
	status, err := f.AppSession(ctx, check)
	if err != nil || status.SessionToken != "" || status.UserID != f.owner || !got.ExpiresAt.Equal(status.ExpiresAt) {
		t.Fatal("introspect", err)
	}
	f.exec(t, `DELETE FROM sessions WHERE user_id=$1`, f.owner)
	if _, err := f.AppSession(ctx, check); !errors.Is(err, ErrInvalidGrant) {
		t.Fatal("survived logout", err)
	}
}

func TestAppSessionInvalidation(t *testing.T) {
	for name, query := range map[string]string{
		"login expiry":   `UPDATE sessions SET expires_at=now()`,
		"membership":     `UPDATE memberships SET revision=revision+1`,
		"suspension":     `UPDATE memberships SET suspended_at=now()`,
		"installation":   `UPDATE external_apps SET revision=revision+1`,
		"token family":   `UPDATE external_apps SET family_hash=sha256('other')`,
		"access expired": `UPDATE integration_tokens SET expires_at=now()`,
	} {
		t.Run(name, func(t *testing.T) {
			f, p, in := launchFixture(t)
			out, err := f.Launch(t.Context(), in)
			if err != nil {
				t.Fatal(err)
			}
			ex := AppSessionRequest{Action: "exchange", AccessToken: p.AccessToken, ClientID: clientID, Nonce: in.Nonce, Credential: out.Ticket}
			f.exec(t, query)
			if _, err := f.AppSession(t.Context(), ex); !errors.Is(err, ErrInvalidGrant) {
				t.Fatal(err)
			}
		})
	}
}

func TestAppSessionLifetime(t *testing.T) {
	f, p, in := launchFixture(t)
	now := time.Now()
	f.now = func() time.Time { return now }
	check := func(action, credential string) AppSessionRequest {
		return AppSessionRequest{Action: action, AccessToken: p.AccessToken, ClientID: clientID, Nonce: in.Nonce, Credential: credential}
	}
	ticket, err := f.Launch(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	if _, err := f.AppSession(t.Context(), check("exchange", ticket.Ticket)); !errors.Is(err, ErrInvalidGrant) {
		t.Fatal(err)
	}
	in.Nonce = randomSecret(32)
	ticket, err = f.Launch(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	session, err := f.AppSession(t.Context(), check("exchange", ticket.Ticket))
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(5 * time.Minute)
	if _, err := f.AppSession(t.Context(), check("introspect", session.SessionToken)); !errors.Is(err, ErrInvalidGrant) {
		t.Fatal(err)
	}
}

func TestAppSessionUninstall(t *testing.T) {
	f, p, in := launchFixture(t)
	ctx := t.Context()
	out, err := f.Launch(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	req := AppSessionRequest{Action: "exchange", AccessToken: p.AccessToken, ClientID: clientID, Nonce: in.Nonce, Credential: out.Ticket}
	session, err := f.AppSession(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	req.Action, req.Credential = "introspect", session.SessionToken
	if _, err := f.Uninstall(ctx, f.owner, p.InstallationID, 1, "retain"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.AppSession(ctx, req); !errors.Is(err, ErrInvalidGrant) {
		t.Fatal("login survived uninstall", err)
	}
	if _, err := f.Launch(ctx, in); err == nil {
		t.Fatal("uninstalled app opened")
	}
}

func TestAppSessionCacheBound(t *testing.T) {
	now := time.Now()
	var c launchCache
	r := launchRecord{identity: AppSessionResponse{ExpiresAt: now.Add(time.Minute)}}
	for range maxLaunches {
		if _, err := c.issue(now, r); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.issue(now, r); !errors.Is(err, ErrLaunchBusy) {
		t.Fatal("over capacity", err)
	}
	later := now.Add(time.Minute)
	r.identity.ExpiresAt = later.Add(time.Minute)
	if _, err := c.issue(later, r); err != nil || len(c.records) != 1 {
		t.Fatal("expired entries not reclaimed", err)
	}
}
