package externalapps

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/modules/integrations"
	"tabcommerce.io/platform/externalapp"
)

// Negative cases added by the independent review of 2026-12-12 where a defense
// existed but no test reached it.

// failOn makes one statement of a transaction fail, as a crash there would.
func (f fixture) failOn(t *testing.T, event, table, when string) (clear func()) {
	t.Helper()
	f.exec(t, `CREATE OR REPLACE FUNCTION public.review_fail() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'injected'; END $$`)
	f.exec(t, fmt.Sprintf(`CREATE TRIGGER review_fail BEFORE %s ON %s FOR EACH ROW WHEN (%s) EXECUTE FUNCTION public.review_fail()`, event, table, when))
	return func() { f.exec(t, "DROP TRIGGER review_fail ON "+table) }
}

func TestReviewInterruptedUninstallChangesNothing(t *testing.T) {
	for _, step := range [][3]string{
		{"UPDATE", "external_apps", "NEW.state='uninstalled'"},
		{"UPDATE", "application_installations", "NEW.desired_state='removed'"},
		{"UPDATE", "app_event_deliveries", "NEW.state='cancelled'"},
		{"INSERT", "app_event_deliveries", "NEW.topic='app.uninstalled'"},
		{"INSERT", "audit_events", "NEW.action='external_app.uninstall'"},
	} {
		f := setup(t)
		p := f.issue(t, f.grant(t))
		f.grant(t)
		f.noticeHooks(t, "https://example.com/hook")
		clear := f.failOn(t, step[0], step[1], step[2])
		if _, err := f.Uninstall(t.Context(), f.owner, p.InstallationID, 1, "delete"); err == nil {
			t.Fatal("injected failure was ignored at", step)
		}
		clear()
		f.check(t, `SELECT state='installed' AND credential_state='active' AND purge_at IS NULL AND revision=1 FROM external_apps`)
		f.check(t, `SELECT count(*) FILTER(WHERE desired_state='active' AND config IS NOT NULL)=2 FROM application_installations`)
		f.check(t, `SELECT count(*)=3 AND bool_and(state='pending') FROM app_event_deliveries`)
		f.check(t, `SELECT count(*)=1 FROM external_app_codes WHERE redeemed_at IS NULL`)
		f.admit(t, p, nil)
		if a, err := f.Uninstall(t.Context(), f.owner, p.InstallationID, 1, "retain"); err != nil || a.State != "uninstalled" {
			t.Fatal("retry", err)
		}
		f.admit(t, p, integrations.ErrUnauthorized)
	}
}

func TestReviewInterruptedGrantCanBeRepeated(t *testing.T) {
	f := setup(t)
	r := f.grant(t)
	clear := f.failOn(t, "INSERT", "audit_events", "NEW.action='external_app.install'")
	if _, err := f.Token(t.Context(), r); err == nil || errors.Is(err, ErrInvalidGrant) {
		t.Fatal("exchange", err)
	}
	clear()
	f.check(t, `SELECT redeemed_at IS NULL AND NOT EXISTS(SELECT FROM external_apps) AND NOT EXISTS(SELECT FROM integration_tokens) FROM external_app_codes`)
	p := f.issue(t, r) // The failed attempt is not a replay.
	clear = f.failOn(t, "UPDATE", "external_apps", "NEW.rotated_at IS NOT NULL")
	if _, err := f.Token(t.Context(), refresh(p)); err == nil || errors.Is(err, ErrInvalidGrant) {
		t.Fatal("rotation", err)
	}
	clear()
	f.admit(t, p, nil)
	f.issue(t, refresh(p))
}

// second installs another app whose metadata differs only by its address.
func (f fixture) second(t *testing.T) (fixture, string) {
	t.Helper()
	const other = "https://example.com/second"
	doc, err := externalapp.ParseManifest(other, []byte(body(other)), integrations.OwnerScopes, false)
	if err != nil {
		t.Fatal(err)
	}
	f.fetch.cache[other] = &result{doc: doc, expires: time.Now().Add(time.Hour)}
	f.request.ClientID = other
	return f, other
}

// Both apps are installed and on the same host: every credential of one is useless
// under the name of the other, and the attempt costs its owner nothing.
func TestReviewCredentialsDoNotCrossInstalledApps(t *testing.T) {
	f := setup(t)
	first := f.issue(t, f.grant(t))
	g, other := f.second(t)
	r := g.grant(t)
	r.ClientID = other
	second := g.issue(t, r)
	if first.InstallationID == second.InstallationID {
		t.Fatal("shared installation")
	}
	// The codes: one of each app, offered by the other.
	mine, theirs := f.grant(t), g.grant(t)
	f.invalid(t, theirs) // grant() names the first app; the code belongs to the second.
	mine.ClientID = other
	f.invalid(t, mine)
	stolen := refresh(first)
	stolen.ClientID = other
	f.invalid(t, stolen)
	for _, token := range []string{first.AccessToken, first.RefreshToken} {
		if err := f.Revoke(t.Context(), other, token); err != nil {
			t.Fatal(err)
		}
	}
	f.check(t, `SELECT count(*)=2 AND bool_and(state='installed' AND credential_state='active') FROM external_apps`)
	f.check(t, `SELECT count(*)=2 FROM external_app_codes WHERE redeemed_at IS NULL`)
	// A reuse in one family leaves the other app alone.
	next := f.issue(t, refresh(first))
	f.admit(t, next, nil)
	f.invalid(t, refresh(first))
	f.revoked(t, next, "refresh_token_reuse")
	f.admit(t, second, nil)
}

// A superseded or revoked credential is no proof of ownership for revocation.
func TestReviewOldCredentialsCannotUninstall(t *testing.T) {
	f := setup(t)
	p := f.issue(t, f.grant(t))
	q := f.issue(t, refresh(p))
	for _, token := range []string{p.AccessToken, p.RefreshToken} {
		if err := f.Revoke(t.Context(), clientID, token); err != nil {
			t.Fatal(err)
		}
	}
	f.check(t, `SELECT state='installed' AND credential_state='active' FROM external_apps`)
	f.admit(t, q, nil)
	f.invalid(t, refresh(p))
	for _, token := range []string{q.AccessToken, q.RefreshToken} {
		if err := f.Revoke(t.Context(), clientID, token); err != nil {
			t.Fatal(err)
		}
	}
	f.check(t, `SELECT state='installed' AND credential_state='reauthorization_required' FROM external_apps`)
}

// A registered address may already carry the parameters of a response. The store's
// own values must be the only ones, or the app could accept another issuer's.
func TestReviewResponseParametersAreNotAmbiguous(t *testing.T) {
	f := setup(t)
	const hostile = "https://example.com/cb?iss=https://evil.test&%69ss=x&code=planted&state=planted&error=planted&keep=1;iss=y&iss=z"
	raw := strings.Replace(body(clientID), `"https://example.com/cb"`, `"`+hostile+`"`, 1)
	doc, err := externalapp.ParseManifest(clientID, []byte(raw), integrations.OwnerScopes, false)
	if err != nil {
		t.Fatal(err)
	}
	f.fetch.cache[clientID] = &result{doc: doc, expires: time.Now().Add(time.Hour)}
	f.request.RedirectURI = hostile
	approve := f.decision(t)
	deny := approve
	deny.Decision = "deny"
	bad := approve
	bad.Scope = "orders.write"
	for name, d := range map[string]AuthorizationDecision{"code": approve, "error": deny, "scope": bad} {
		r, err := f.Decide(t.Context(), f.owner, d)
		if err != nil {
			t.Fatal(name, err)
		}
		u, err := url.Parse(r.RedirectTo)
		if err != nil || u.Scheme != "https" || u.Host != "example.com" || u.Path != "/cb" {
			t.Fatal(name, r.RedirectTo)
		}
		got, err := url.ParseQuery(u.RawQuery)
		if err != nil || len(got["iss"]) != 1 || got.Get("iss") != issuer || len(got["state"]) != 1 || got.Get("state") != d.State {
			t.Errorf("%s: ambiguous identity in %s (%v)", name, u.RawQuery, err)
		}
		if len(got["code"])+len(got["error"]) != 1 || got.Get("code") == "planted" || got.Get("error") == "planted" || got.Has("code") != (name == "code") {
			t.Errorf("%s: ambiguous result in %s", name, u.RawQuery)
		}
	}
}

func TestReviewOnlyActiveOwnerCausesFetch(t *testing.T) {
	f := setup(t)
	f.fetch.cache = map[string]*result{}
	// memberships_role_check allows no role but owner, so the other identities that
	// can hold a session are a suspended owner and a user without a membership.
	suspended, outsider := uuid.New(), uuid.New()
	for _, id := range []uuid.UUID{suspended, outsider} {
		f.exec(t, `INSERT INTO users(id,email,name,password_hash) VALUES($1,$2,'member','hash')`, id, id.String()+"@example.org")
	}
	f.exec(t, `INSERT INTO memberships(user_id,role,suspended_at) VALUES($1,'owner',now())`, suspended)
	for _, user := range []uuid.UUID{uuid.Nil, uuid.New(), suspended, outsider} {
		_, lookup := f.Lookup(t.Context(), user, uuid.New(), clientID)
		_, preview := f.Preview(t.Context(), user, f.request)
		_, decide := f.Decide(t.Context(), user, AuthorizationDecision{"", f.request, "", "approve"})
		_, list := f.List(t.Context(), user, uuid.New())
		_, detail := f.Detail(t.Context(), user, uuid.New(), uuid.New())
		_, reduce := f.Reduce(t.Context(), user, uuid.New(), uuid.New(), 1, []string{"orders.read"})
		_, uninstall := f.Uninstall(t.Context(), user, uuid.New(), 1, "delete")
		for _, err := range []error{lookup, preview, decide, list, detail, reduce, uninstall} {
			if !errors.Is(err, ErrOwner) {
				t.Errorf("%s: %v", user, err)
			}
		}
	}
	if len(f.fetch.starts) != 0 || len(f.fetch.pending) != 0 {
		t.Fatal("metadata was fetched for a user who is not an active owner")
	}
}

// A code is worthless once the person who approved it is no longer the owner.
func TestReviewCodeDiesWithItsApprover(t *testing.T) {
	for _, change := range []string{"UPDATE memberships SET suspended_at=now()", "DELETE FROM memberships"} {
		f := setup(t)
		r := f.grant(t)
		f.exec(t, change)
		next := uuid.New()
		f.exec(t, `WITH u AS (INSERT INTO users(id,email,name,password_hash) VALUES($1,'next@example.org','next','hash') RETURNING id) INSERT INTO memberships(user_id,role) SELECT id,'owner' FROM u`, next)
		f.invalid(t, r)
		f.check(t, "SELECT NOT EXISTS(SELECT FROM external_apps)")
	}
}

// Outside development no loopback client ID is fetched, exchanged or revoked,
// whatever the casing or padding of APP_ENV.
func TestReviewLoopbackClientsNeedDevelopment(t *testing.T) {
	for _, env := range []string{"", "production", "test", "Development", "development ", "dev"} {
		t.Setenv("APP_ENV", env)
		s := New(nil, issuer, time.Now)
		for _, id := range []string{"http://localhost/app", "http://localhost:3000/app", "http://127.0.0.1:8080/app", "http://[::1]/app", "https://localhost/app", "https://127.0.0.1/app", "https://[::1]/app"} {
			if _, err := s.fetch.Fetch(t.Context(), id); !errors.Is(err, externalapp.ErrClientID) || len(s.fetch.starts) != 0 {
				t.Errorf("APP_ENV=%q fetched %s: %v", env, id, err)
			}
			if s.ValidTokenRequest(TokenRequest{GrantType: "refresh_token", ClientID: id, RefreshToken: "mq_rt_" + randomSecret(48)}) || s.ValidRevocation(id, "mq_at_"+randomSecret(32)) {
				t.Errorf("APP_ENV=%q accepted %s at the token endpoints", env, id)
			}
		}
	}
}

type statements struct {
	sync.Mutex
	strings.Builder
}

func (s *statements) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	s.Lock()
	defer s.Unlock()
	fmt.Fprintln(s, d.SQL)
	for _, a := range d.Args {
		if raw, ok := a.([]byte); ok {
			s.Write(raw)
		}
		fmt.Fprintf(s, "%v %s\n", a, a)
	}
	return ctx
}
func (s *statements) TraceQueryEnd(_ context.Context, _ *pgx.Conn, d pgx.TraceQueryEndData) {
	s.Lock()
	defer s.Unlock()
	fmt.Fprintln(s, d.Err)
}

// The router test covers exchange and rotation. Issuing the code and revoking by
// token are the other two places that hold a plaintext secret.
func TestReviewCodeIssueAndRevocationLeakNothing(t *testing.T) {
	f := setup(t)
	cfg := f.db.Config()
	var trace statements
	cfg.ConnConfig.Tracer = &trace
	db, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	f.db = db
	r := f.grant(t)
	p := f.issue(t, r)
	if err = f.Revoke(t.Context(), clientID, p.RefreshToken); err != nil {
		t.Fatal(err)
	}
	f.check(t, "SELECT state='uninstalled' FROM external_apps")
	var audit string
	if err = db.QueryRow(t.Context(), "SELECT json_agg(a)::text FROM audit_events a").Scan(&audit); err != nil || !strings.Contains(audit, "external_app.uninstall") {
		t.Fatal("audit", err)
	}
	if !strings.Contains(trace.String(), "INSERT INTO external_app_codes") {
		t.Fatal("no trace")
	}
	for _, secret := range []string{r.Code, r.CodeVerifier, p.AccessToken, p.RefreshToken} {
		if strings.Contains(trace.String()+audit, secret) {
			t.Fatal("a plaintext secret reached the database or the audit log")
		}
	}
}

// Two apps that declare the same handle are both approved before either holds it. The
// exchange decides again: the second gets nothing, also while the first is uninstalled
// with its data, and takes over nothing once the data is gone.
func TestReviewNamespaceIsDecidedAgainAtTheExchange(t *testing.T) {
	f := setup(t)
	offer := func(id string) TokenRequest {
		t.Helper()
		doc, err := externalapp.ParseManifest(id, []byte(strings.Replace(body(id), `"manifest_version":1`, `"manifest_version":1,"handle":"demo"`, 1)), integrations.OwnerScopes, false)
		if err != nil {
			t.Fatal(err)
		}
		f.fetch.cache[id] = &result{doc: doc, expires: time.Now().Add(time.Hour)}
		f.request.ClientID = id
		r := f.grant(t)
		r.ClientID = id
		return r
	}
	const other = "https://example.com/second"
	mine, theirs := offer(clientID), offer(other)
	late := offer(other)
	first := f.issue(t, mine)
	f.exec(t, `INSERT INTO commerce.native_field_definitions(owner_type,namespace,key,name,value_type,is_list,external_app_id) SELECT 'shop','app_demo','note','Note','single_line_text_field',false,id FROM external_apps`)
	f.exec(t, `INSERT INTO commerce.native_metafield_documents(source_id,owner_type,owner_id,values_json) SELECT store_id,'shop',0,'{"app_demo":{"note":"private"}}' FROM store_identity`)
	refused := func(r TokenRequest) {
		t.Helper()
		if _, err := f.Token(t.Context(), r); err == nil {
			t.Fatal("claimed the namespace of another app")
		}
		f.check(t, `SELECT count(*)=1 AND bool_and(client_id=$1 AND metafield_namespace='app_demo') FROM external_apps`, clientID)
	}
	refused(theirs)
	if _, err := f.Uninstall(t.Context(), f.owner, first.InstallationID, 1, "retain"); err != nil {
		t.Fatal(err)
	}
	refused(late)
	f.exec(t, `UPDATE external_apps SET purge_at=now()`)
	refused(late)
	f.PurgeDue(t.Context())
	f.issue(t, offer(other))
	f.check(t, `SELECT count(*)=1 AND bool_and(client_id=$1 AND metafield_namespace='app_demo') FROM external_apps`, other)
	f.check(t, `SELECT NOT EXISTS(SELECT FROM commerce.native_field_definitions) AND values_json='{}' FROM commerce.native_metafield_documents`)
}

// The app keeps its records by issuer and store, so every token answer names the store.
func TestReviewTokenAnswersNameTheStore(t *testing.T) {
	f := setup(t)
	first := f.issue(t, f.grant(t))
	for _, p := range []TokenResponse{first, f.issue(t, refresh(first))} {
		if raw, err := json.Marshal(p); err != nil || !strings.Contains(string(raw), `"store_id":"`+p.StoreID.String()+`"`) {
			t.Fatal("store_id is not part of the answer", err)
		}
		f.check(t, "SELECT store_id=$1 FROM store_identity", p.StoreID)
	}
}
