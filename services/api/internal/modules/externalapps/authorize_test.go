package externalapps

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"tabcommerce.io/platform/externalapp"
	"tabcommerce.io/platform/pgtest"
)

const issuer = "https://admin.test:8443"
const verifier = "abcdef0123456789abcdef0123456789abcdef0123456789"

type fixture struct {
	*Service
	owner   uuid.UUID
	request AuthorizationRequest
}

func setup(t *testing.T) fixture {
	db := pgtest.IsolatedPool(t)
	pgtest.Store(t, db)
	user := uuid.New()
	if _, err := db.Exec(t.Context(), `WITH u AS (INSERT INTO users(id,email,name,password_hash) VALUES($1,'owner@example.org','owner','hash') RETURNING id) INSERT INTO memberships(user_id,role) SELECT id,'owner' FROM u`, user); err != nil {
		t.Fatal(err)
	}
	s := New(db, issuer, time.Now)
	doc, err := externalapp.ParseManifest(clientID, []byte(body(clientID)), []string{"orders.read"}, false)
	if err != nil {
		t.Fatal(err)
	}
	s.fetch.cache[clientID] = &result{doc: doc, expires: time.Now().Add(time.Hour)}
	hash := sha256.Sum256([]byte(verifier))
	return fixture{s, user, AuthorizationRequest{ResponseType: "code", ClientID: clientID, RedirectURI: "https://example.com/cb", Scope: "orders.read", State: "a b+&%#", CodeChallenge: base64.RawURLEncoding.EncodeToString(hash[:]), CodeChallengeMethod: "S256"}}
}
func (f fixture) decision(t *testing.T) AuthorizationDecision {
	p, err := f.Preview(t.Context(), f.owner, f.request)
	if err != nil || p.Consent == nil {
		t.Fatalf("preview: %+v %v", p, err)
	}
	return AuthorizationDecision{p.Consent.TrustDigest, f.request, p.Consent.ManifestDigest, "approve"}
}
func (f fixture) code(t *testing.T) string {
	t.Helper()
	r, err := f.Decide(t.Context(), f.owner, f.decision(t))
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(r.RedirectTo)
	if err != nil || u.Query().Get("iss") != issuer || u.Query().Get("state") != f.request.State || u.Query().Get("code") == "" {
		t.Fatal("invalid success response")
	}
	return u.Query().Get("code")
}
func TestAuthorizationRequestValidation(t *testing.T) {
	f := setup(t)
	for _, tc := range []struct {
		change func(*AuthorizationRequest)
		want   string
	}{
		{func(r *AuthorizationRequest) { r.ResponseType = "token" }, "unsupported_response_type"},
		{func(r *AuthorizationRequest) { r.State = "" }, "invalid_request"},
		{func(r *AuthorizationRequest) { r.State = "\r" }, "invalid_request"},
		{func(r *AuthorizationRequest) { r.State = strings.Repeat("x", 513) }, "invalid_request"},
		{func(r *AuthorizationRequest) { r.CodeChallengeMethod = "plain" }, "invalid_request"},
		{func(r *AuthorizationRequest) { r.CodeChallenge = "" }, "invalid_request"},
		{func(r *AuthorizationRequest) { r.Scope = "products.write" }, "invalid_scope"},
	} {
		r := f.request
		tc.change(&r)
		p, e := f.Preview(t.Context(), f.owner, r)
		if e != nil || p.Consent != nil || p.Rejection == nil || p.Rejection.Error != tc.want {
			t.Fatalf("%s: %+v %v", tc.want, p, e)
		}
	}
}
func TestRedirectURIMustMatchExactly(t *testing.T) {
	f := setup(t)
	for _, uri := range []string{"", "https://example.com/cb/", "https://example.com/CB", "https://evil.org/cb", "https://example.com/cb?x=1"} {
		r := f.request
		r.RedirectURI = uri
		if _, e := f.Preview(t.Context(), f.owner, r); !errors.Is(e, ErrRedirect) {
			t.Error(uri, e)
		}
	}
	f.code(t)
}
func TestConsentBindsManifestDigest(t *testing.T) {
	f := setup(t)
	d := f.decision(t)
	f.fetch.cache[clientID].doc.Digest[0] ^= 1
	if _, e := f.Decide(t.Context(), f.owner, d); !errors.Is(e, ErrChanged) {
		t.Fatal(e)
	}
	f.assertCodes(t, 0)
}
func (f fixture) assertCodes(t *testing.T, n int) {
	var count int
	if err := f.db.QueryRow(t.Context(), "SELECT count(*) FROM external_app_codes").Scan(&count); err != nil || count != n {
		t.Fatalf("%d: %v", count, err)
	}
}
func TestAuthorizationCodesAreBoundedAndHashed(t *testing.T) {
	f := setup(t)
	hash := sha256.Sum256([]byte(f.code(t)))
	var ok bool
	if err := f.db.QueryRow(t.Context(), `SELECT code_hash=$1 AND client_id=$2 AND code_challenge=$3 AND consented_by=$4 AND expires_at BETWEEN now()+interval '4 minutes' AND now()+interval '5 minutes' FROM external_app_codes`, hash[:], clientID, f.request.CodeChallenge, f.owner).Scan(&ok); err != nil || !ok {
		t.Fatal(err)
	}
	// One pending code per client. Race distinct clients for the store limit.
	var decisions []AuthorizationDecision
	for i := range 20 {
		other := f
		id := fmt.Sprintf("%s/%d", clientID, i)
		other.request.ClientID = id
		doc, err := externalapp.ParseManifest(id, []byte(body(id)), []string{"orders.read"}, false)
		if err != nil {
			t.Fatal(err)
		}
		f.fetch.cache[id] = &result{doc: doc, expires: time.Now().Add(time.Hour)}
		decisions = append(decisions, other.decision(t))
	}
	results := make(chan error, 20)
	for _, d := range decisions {
		go func(ctx context.Context) { _, err := f.Decide(ctx, f.owner, d); results <- err }(t.Context())
	}
	busy := 0
	for range 20 {
		if err := <-results; errors.Is(err, ErrBusy) {
			busy++
		} else if err != nil {
			t.Fatal(err)
		}
	}
	if busy != 1 {
		t.Fatalf("busy %d", busy)
	}
	f.assertCodes(t, 20)
	f.exec(t, "UPDATE external_app_codes SET expires_at=now()")
	f.code(t)
	f.assertCodes(t, 1)
}
func TestDenyWritesNothing(t *testing.T) {
	f := setup(t)
	d := f.decision(t)
	d.Decision = "deny"
	d.ManifestDigest = ""
	r, e := f.Decide(t.Context(), f.owner, d)
	u, err := url.Parse(r.RedirectTo)
	if e != nil || err != nil || u.Query().Get("error") != "access_denied" || u.Query().Has("code") || u.Query().Get("iss") != issuer || u.Query().Get("state") != d.State {
		t.Fatal("invalid denial")
	}
	f.assertCodes(t, 0)
}

func TestCIMDConsentDefaults(t *testing.T) {
	f := setup(t)
	d, err := externalapp.ParseClient(clientID, []byte(fmt.Sprintf(`{"client_id":%q,"client_name":"MCP Client","redirect_uris":["https://example.com/cb"]}`, clientID)), []string{"support.read", "support.reply"}, false)
	if err != nil {
		t.Fatal(err)
	}
	f.fetch.cache[clientID].doc = d
	f.request.Scope = ""
	p, err := f.Preview(t.Context(), f.owner, f.request)
	if err != nil || p.Consent == nil || len(p.Consent.Scopes) != 1 || p.Consent.Scopes[0] != "support.read" {
		t.Fatal("CIMD default scope", err)
	}
	in := f.grant(t)
	f.invalid(t, in)
	in.Resource = issuer + "/mcp"
	pair := f.issue(t, in)
	next := f.issue(t, refresh(pair))
	if next.Scope != "support.read" || !strings.HasPrefix(next.AccessToken, "mq_mc_") {
		t.Fatal("implicit refresh changed resource or scope")
	}
	f.issuer = "https://other.example.test"
	f.invalid(t, refresh(next))
	f.request.Resource = "https://other.example.org/mcp"
	p, err = f.Preview(t.Context(), f.owner, f.request)
	if err != nil || p.Rejection == nil || p.Rejection.Error != "invalid_request" {
		t.Fatal("foreign resource")
	}
}
