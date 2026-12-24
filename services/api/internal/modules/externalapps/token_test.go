package externalapps

import (
	"encoding/base64"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"tabcommerce.io/api/internal/modules/integrations"
)

func (f fixture) grant(t *testing.T) TokenRequest {
	return TokenRequest{GrantType: "authorization_code", Code: f.code(t), ClientID: clientID, RedirectURI: f.request.RedirectURI, CodeVerifier: verifier}
}

func refresh(p TokenResponse) TokenRequest {
	return TokenRequest{GrantType: "refresh_token", ClientID: clientID, RefreshToken: p.RefreshToken}
}

func (f fixture) issue(t *testing.T, r TokenRequest) TokenResponse {
	t.Helper()
	p, e := f.Token(t.Context(), r)
	if e != nil || p.AccessToken == "" || p.RefreshToken == "" {
		t.Fatalf("expected pair: %v", e)
	}
	return p
}

func (f fixture) invalid(t *testing.T, r TokenRequest) {
	t.Helper()
	if p, e := f.Token(t.Context(), r); !errors.Is(e, ErrInvalidGrant) || p != (TokenResponse{}) {
		t.Fatalf("expected invalid grant: %v", e)
	}
}

func (f fixture) check(t *testing.T, sql string, args ...any) {
	t.Helper()
	var ok bool
	if err := f.db.QueryRow(t.Context(), sql, args...).Scan(&ok); err != nil || !ok {
		t.Fatalf("assertion failed: %s (%v)", sql, err)
	}
}

func (f fixture) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := f.db.Exec(t.Context(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

func (f fixture) admit(t *testing.T, p TokenResponse, want error) {
	t.Helper()
	s := integrations.New(integrations.Deps{DB: f.db})
	a, e := s.Begin(t.Context(), p.AccessToken, "", "integrationIdentity", uuid.New())
	if !errors.Is(e, want) {
		t.Fatalf("admission %v, want %v", e, want)
	}
	if e == nil {
		s.Finish(t.Context(), a, 200)
	}
}

func (f fixture) revoked(t *testing.T, p TokenResponse, reason string) {
	t.Helper()
	f.check(t, `SELECT a.state='installed' AND credential_state='reauthorization_required' AND family_hash IS NULL AND refresh_hash IS NULL AND previous_refresh_hash IS NULL AND revoked_at IS NOT NULL AND scopes_ok AND
 EXISTS(SELECT FROM audit_events WHERE action='external_app.credentials_revoked' AND resource_id=a.id::text AND changes->>'reason'=$2)
 FROM external_apps a JOIN (SELECT id,revoked_at,scopes=ARRAY['orders.read'] AS scopes_ok FROM integration_tokens) i ON i.id=a.token_id WHERE a.id=$1`, p.InstallationID, reason)
	f.admit(t, p, integrations.ErrUnauthorized)
	f.invalid(t, refresh(p))
}

func TestCodeExchangeRejectsMismatch(t *testing.T) {
	f := setup(t)
	r := f.grant(t)
	for _, mutate := range []func(*TokenRequest){
		func(r *TokenRequest) { r.ClientID += "/other" }, func(r *TokenRequest) { r.RedirectURI += "/" }, func(r *TokenRequest) { r.CodeVerifier += "x" }, func(r *TokenRequest) { r.Code = randomSecret(32) },
	} {
		bad := r
		mutate(&bad)
		f.invalid(t, bad)
	}
	f.check(t, `SELECT redeemed_at IS NULL AND NOT EXISTS(SELECT FROM external_apps) FROM external_app_codes`)
	f.exec(t, "UPDATE external_app_codes SET expires_at=now()")
	f.invalid(t, r)
	f.check(t, `SELECT redeemed_at IS NULL FROM external_app_codes`)
}

func TestCodeReplayRevokesIssuedCredentials(t *testing.T) {
	f := setup(t)
	r := f.grant(t)
	p := f.issue(t, r)
	bad := r
	bad.CodeVerifier += "z"
	f.invalid(t, bad)
	p = f.issue(t, refresh(p))
	f.invalid(t, r)
	f.revoked(t, p, "authorization_code_replay")
}

type resultPair struct {
	p   TokenResponse
	err error
}

func (f fixture) race(t *testing.T, r, s TokenRequest) (resultPair, resultPair) {
	t.Helper()
	start := make(chan struct{})
	launch := func(r TokenRequest) <-chan resultPair {
		ch := make(chan resultPair, 1)
		go func() { <-start; p, e := f.Token(t.Context(), r); ch <- resultPair{p, e} }()
		return ch
	}
	a, b := launch(r), launch(s)
	close(start)
	return <-a, <-b
}

func TestConcurrentCodeExchange(t *testing.T) {
	f := setup(t)
	r := f.grant(t)
	a, b := f.race(t, r, r)
	if a.err != nil {
		a, b = b, a
	}
	if a.err != nil || !errors.Is(b.err, ErrInvalidGrant) {
		t.Fatal(a.err, b.err)
	}
	f.revoked(t, a.p, "authorization_code_replay")
}

func TestTokensAreStoredHashedOnly(t *testing.T) {
	f := setup(t)
	r := f.grant(t)
	p := f.issue(t, r)
	raw, e := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(p.RefreshToken, "mq_rt_"))
	if e != nil || len(raw) != 48 || !strings.HasPrefix(p.AccessToken, "mq_at_") || len(p.AccessToken) != 49 {
		t.Fatal("token shape")
	}
	f.check(t, `SELECT family_hash=$1 AND refresh_hash=$2 AND token_hash=$3 AND c.code_hash=$4 AND c.redeemed_at IS NOT NULL AND expires_in_range
 FROM external_apps a JOIN (SELECT id,token_hash,expires_at-created_at=interval '1 hour' AS expires_in_range FROM integration_tokens) i ON i.id=a.token_id JOIN external_app_codes c ON c.installation_id=a.id`, digest(string(raw[:16])), digest(p.RefreshToken), digest(p.AccessToken), digest(r.Code))
}

func TestRefreshRotatesAndInvalidatesAccessToken(t *testing.T) {
	f := setup(t)
	p := f.issue(t, f.grant(t))
	bad := refresh(p)
	bad.ClientID += "/other"
	f.invalid(t, bad)
	bad = refresh(p)
	bad.RefreshToken = "mq_rt_" + randomSecret(48)
	f.invalid(t, bad)
	q := f.issue(t, refresh(p))
	f.admit(t, p, integrations.ErrUnauthorized)
	f.admit(t, q, nil)
	if q.InstallationID != p.InstallationID || q.RefreshToken == p.RefreshToken {
		t.Fatal("bad rotation")
	}
}

func TestRefreshReuseRevokesTokenFamilyKeepsInstall(t *testing.T) {
	f := setup(t)
	p := f.issue(t, f.grant(t))
	q := f.issue(t, refresh(p))
	f.admit(t, q, nil)
	f.invalid(t, refresh(p))
	f.revoked(t, q, "refresh_token_reuse")
}

func TestAnyRotatedOutFamilyTokenRevokesFamily(t *testing.T) {
	f := setup(t)
	p := f.issue(t, f.grant(t))
	q := f.issue(t, refresh(p))
	next := f.issue(t, refresh(q))
	a, b := f.race(t, refresh(p), refresh(next))
	if !errors.Is(a.err, ErrInvalidGrant) {
		t.Fatal(a.err)
	}
	if b.err == nil {
		f.admit(t, b.p, integrations.ErrUnauthorized)
	} else if !errors.Is(b.err, ErrInvalidGrant) {
		t.Fatal(b.err)
	}
	f.revoked(t, next, "refresh_token_reuse")
}

func TestLostResponseRetryWindow(t *testing.T) {
	for _, late := range []bool{false, true} {
		f := setup(t)
		p := f.issue(t, f.grant(t))
		q := f.issue(t, refresh(p))
		if late {
			f.exec(t, "UPDATE external_apps SET rotated_at=now()-interval '60 seconds'")
		} else {
			retry := f.issue(t, refresh(p))
			f.admit(t, q, integrations.ErrUnauthorized)
			f.check(t, "SELECT refresh_hash=$1 AND previous_refresh_hash IS NULL AND NOT confirmed FROM external_apps", digest(retry.RefreshToken))
			q = retry
		}
		f.invalid(t, refresh(p))
		f.revoked(t, q, "refresh_token_reuse")
	}
}

func TestConcurrentRefresh(t *testing.T) {
	f := setup(t)
	p := f.issue(t, f.grant(t))
	a, b := f.race(t, refresh(p), refresh(p))
	if a.err != nil || b.err != nil || a.p == b.p {
		t.Fatal(a.err, b.err)
	}
	f.check(t, `SELECT (token_hash=$1 AND refresh_hash=$2) OR (token_hash=$3 AND refresh_hash=$4) FROM external_apps JOIN integration_tokens ON token_id=integration_tokens.id`, digest(a.p.AccessToken), digest(a.p.RefreshToken), digest(b.p.AccessToken), digest(b.p.RefreshToken))
	f.invalid(t, refresh(p))
	f.revoked(t, b.p, "refresh_token_reuse")
}

func TestMCPResource(t *testing.T) {
	f := setup(t)
	f.request.Resource = issuer + "/mcp"
	in := f.grant(t)
	f.invalid(t, in)
	in.Resource = "https://other.example.org/mcp"
	f.invalid(t, in)
	in.Resource = f.request.Resource
	p := f.issue(t, in)
	if !strings.HasPrefix(p.AccessToken, "mq_mc_") {
		t.Fatal("unbound token")
	}
	f.admit(t, p, integrations.ErrUnauthorized)
	api := integrations.New(integrations.Deps{DB: f.db})
	admit := func(p TokenResponse, want error) {
		t.Helper()
		a, err := api.BeginMCP(t.Context(), p.AccessToken, "orders.read", "orders", uuid.New(), issuer)
		if !errors.Is(err, want) {
			t.Fatal(err, want)
		}
		if err == nil {
			api.Finish(t.Context(), a, 200)
		}
	}
	if _, err := api.BeginMCP(t.Context(), p.AccessToken, "orders.read", "orders", uuid.New(), "https://other.example.org"); !errors.Is(err, integrations.ErrUnauthorized) {
		t.Fatal("MCP access token from a different issuer", err)
	}
	admit(p, nil)
	r := refresh(p)
	r.Resource = "https://other.example.org/mcp"
	f.invalid(t, r)
	r.Resource = in.Resource
	next := f.issue(t, r)
	admit(p, integrations.ErrUnauthorized)
	admit(next, nil)
	if err := f.Revoke(t.Context(), clientID, next.AccessToken); err != nil {
		t.Fatal(err)
	}
	admit(next, integrations.ErrUnauthorized)
	f.request.Resource = ""
	normal := f.issue(t, f.grant(t))
	admit(normal, integrations.ErrUnauthorized)
}
