package accounts

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/platform/pgtest"
)

const hostOrigin = "https://admin.shop.test"

// hostFixture is a store Merqa Host provisioned: its key, the merchant's account and a clock.
type hostFixture struct {
	t     *testing.T
	s     *Service
	db    *pgxpool.Pool
	key   ed25519.PrivateKey
	store uuid.UUID
	email string
	now   time.Time
}

func newHostFixture(t *testing.T) *hostFixture {
	t.Helper()
	db := pgtest.IsolatedPool(t)
	f := &hostFixture{t: t, db: db, store: pgtest.Store(t, db), email: "merchant@example.test", now: time.Now().UTC().Truncate(time.Second)}
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	f.key = private
	encoded := base64.StdEncoding.EncodeToString(public)
	if changed, _, err := ProvisionHost(t.Context(), db, HostProvision{OwnerEmail: &f.email, PublicKey: &encoded}); err != nil || len(changed) != 2 {
		t.Fatal(changed, err)
	}
	f.s = New(Deps{DB: db, AdminOrigin: hostOrigin + "/", Now: func() time.Time { return f.now }})
	return f
}

// claims is a ticket the control plane would sign now for the fixture's merchant.
func (f *hostFixture) claims() map[string]any {
	id := make([]byte, 16)
	_, _ = rand.Read(id)
	return map[string]any{"v": 1, "iss": "merqa-host", "aud": hostOrigin, "sub": f.email, "store_id": f.store.String(),
		"iat": f.now.Unix(), "exp": f.now.Unix() + 60, "jti": base64.RawURLEncoding.EncodeToString(id)}
}

func signHostTicket(t *testing.T, key ed25519.PrivateKey, claims map[string]any) string {
	t.Helper()
	raw, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	payload := base64.RawURLEncoding.EncodeToString(raw)
	return payload + "." + base64.RawURLEncoding.EncodeToString(ed25519.Sign(key, []byte(payload)))
}

func (f *hostFixture) ticket(change func(map[string]any)) string {
	claims := f.claims()
	if change != nil {
		change(claims)
	}
	return signHostTicket(f.t, f.key, claims)
}

func (f *hostFixture) count(query string, args ...any) int {
	f.t.Helper()
	var n int
	if err := f.db.QueryRow(f.t.Context(), query, args...).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

func (f *hostFixture) userID() uuid.UUID {
	f.t.Helper()
	var id uuid.UUID
	if err := f.db.QueryRow(f.t.Context(), `SELECT id FROM users WHERE email=$1`, f.email).Scan(&id); err != nil {
		f.t.Fatal(err)
	}
	return id
}

func (f *hostFixture) own(id uuid.UUID) {
	f.t.Helper()
	if _, err := f.db.Exec(f.t.Context(), `INSERT INTO memberships(user_id,role) VALUES($1,'owner')`, id); err != nil {
		f.t.Fatal(err)
	}
}

func TestHostTicketStartsAnOrdinarySession(t *testing.T) {
	f := newHostFixture(t)
	ctx := t.Context()
	user := f.userID()
	f.own(user)

	session, err := f.s.EnterFromHost(ctx, f.ticket(nil))
	if err != nil {
		t.Fatal(err)
	}
	if session.Token == "" || !session.ExpiresAt.Equal(f.now.Add(SessionTTL)) {
		t.Fatalf("session = %+v", session)
	}
	// The session resolves like a password sign-in's: the user, the store and the owner role.
	access, err := f.s.Resolve(ctx, session.Token, uuid.Nil)
	if err != nil || access.UserID != user || access.StoreID != f.store || access.Role != "owner" {
		t.Fatalf("access = %+v, %v", access, err)
	}
	if n := f.count(`SELECT count(*) FROM sessions WHERE user_id=$1 AND token_hash=$2`, user, tokenHash(session.Token)); n != 1 {
		t.Fatalf("stored sessions = %d", n)
	}
	if n := f.count(`SELECT count(*) FROM audit_events WHERE action='account.host_sign_in' AND outcome='succeeded' AND user_id=$1 AND resource_type='host_ticket'`, user); n != 1 {
		t.Fatalf("audit rows = %d", n)
	}
	// It ends like one too.
	if err := f.s.SignOut(ctx, session.Token); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Resolve(ctx, session.Token, uuid.Nil); !errors.Is(err, ErrNoSession) {
		t.Fatalf("after sign-out: %v", err)
	}
}

// The account `store init --owner-email` created has not claimed the store yet: it enters, and
// its session is the one that may claim it.
func TestHostTicketAdmitsTheAccountBeforeItClaimsTheStore(t *testing.T) {
	f := newHostFixture(t)
	session, err := f.s.EnterFromHost(t.Context(), f.ticket(nil))
	if err != nil {
		t.Fatal(err)
	}
	access, err := f.s.Resolve(t.Context(), session.Token, uuid.Nil)
	if err != nil || access.UserID != f.userID() || access.Role != "" {
		t.Fatalf("access = %+v, %v", access, err)
	}
}

func TestHostTicketRefusals(t *testing.T) {
	f := newHostFixture(t)
	f.own(f.userID())
	_, stranger, _ := ed25519.GenerateKey(rand.Reader)
	other := "other@example.test"
	if _, err := f.db.Exec(t.Context(), `INSERT INTO users(email,name,password_hash,email_verified_at) VALUES($1,'Other','',now())`, other); err != nil {
		t.Fatal(err)
	}
	valid := f.ticket(nil)
	payload, signature, _ := strings.Cut(valid, ".")
	cases := []struct {
		name, token string
		// audited: the ticket was signed by the control plane, so the refusal is in the audit log.
		audited bool
	}{
		{"expired", f.ticket(func(c map[string]any) { c["iat"], c["exp"] = f.now.Unix()-91, f.now.Unix()-31 }), true},
		{"wrong audience", f.ticket(func(c map[string]any) { c["aud"] = "https://admin.other.test" }), true},
		{"audience with a path", f.ticket(func(c map[string]any) { c["aud"] = hostOrigin + "/" }), true},
		{"wrong store", f.ticket(func(c map[string]any) { c["store_id"] = uuid.NewString() }), true},
		{"wrong issuer", f.ticket(func(c map[string]any) { c["iss"] = "merqa" }), true},
		{"wrong version", f.ticket(func(c map[string]any) { c["v"] = 2 }), true},
		{"dated in the future", f.ticket(func(c map[string]any) { c["iat"], c["exp"] = f.now.Unix()+31, f.now.Unix()+91 }), true},
		{"lives too long", f.ticket(func(c map[string]any) { c["exp"] = f.now.Unix() + 61 }), true},
		{"no id", f.ticket(func(c map[string]any) { c["jti"] = "short" }), true},
		{"unknown email", f.ticket(func(c map[string]any) { c["sub"] = "nobody@example.test" }), true},
		{"email not in lower case", f.ticket(func(c map[string]any) { c["sub"] = "Merchant@example.test" }), true},
		{"an account that is not the owner", f.ticket(func(c map[string]any) { c["sub"] = other }), true},
		{"wrong signature", signHostTicket(t, stranger, f.claims()), false},
		{"signature of another payload", strings.Split(f.ticket(nil), ".")[0] + "." + signature, false},
		{"altered payload", payload[:len(payload)-2] + "AA." + signature, false},
		{"no signature", payload, false},
		{"empty", "", false},
		{"oversized", valid + strings.Repeat("A", HostTicketMaxBytes), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before := f.count(`SELECT count(*) FROM audit_events WHERE action='account.host_sign_in' AND outcome='failed' AND user_id IS NULL`)
			session, err := f.s.EnterFromHost(t.Context(), tc.token)
			if !errors.Is(err, ErrHostTicket) || session.Token != "" {
				t.Fatalf("session %q, error %v", session.Token, err)
			}
			after := f.count(`SELECT count(*) FROM audit_events WHERE action='account.host_sign_in' AND outcome='failed' AND user_id IS NULL`)
			if (after-before == 1) != tc.audited || after-before > 1 {
				t.Fatalf("audit rows added = %d, audited = %t", after-before, tc.audited)
			}
		})
	}
	if n := f.count(`SELECT count(*) FROM sessions`); n != 0 {
		t.Fatalf("sessions = %d", n)
	}
	// The clock allowance: a ticket 30 seconds past its expiry, or dated 30 seconds ahead, enters.
	for name, shift := range map[string]int64{"just expired": -90, "just ahead": 30} {
		if _, err := f.s.EnterFromHost(t.Context(), f.ticket(func(c map[string]any) { c["iat"], c["exp"] = f.now.Unix()+shift, f.now.Unix()+shift+60 })); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	// The ticket that was valid all along still is: no refusal above spent it.
	if _, err := f.s.EnterFromHost(t.Context(), valid); err != nil {
		t.Fatal(err)
	}
}

func TestHostTicketWorksOnce(t *testing.T) {
	f := newHostFixture(t)
	f.own(f.userID())
	ticket := f.ticket(nil)
	if _, err := f.s.EnterFromHost(t.Context(), ticket); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.EnterFromHost(t.Context(), ticket); !errors.Is(err, ErrHostTicket) {
		t.Fatalf("replay: %v", err)
	}
	if n := f.count(`SELECT count(*) FROM sessions`); n != 1 {
		t.Fatalf("sessions = %d", n)
	}
	if n := f.count(`SELECT count(*) FROM audit_events WHERE action='account.host_sign_in' AND outcome='failed' AND error LIKE '%already used%'`); n != 1 {
		t.Fatalf("replay audit rows = %d", n)
	}
	// A ticket that named nobody is spent too.
	unknown := f.ticket(func(c map[string]any) { c["sub"] = "nobody@example.test" })
	for range 2 {
		if _, err := f.s.EnterFromHost(t.Context(), unknown); !errors.Is(err, ErrHostTicket) {
			t.Fatal(err)
		}
	}
	if n := f.count(`SELECT count(*) FROM host_sso_tickets`); n != 2 {
		t.Fatalf("remembered tickets = %d", n)
	}
	// The id is kept until the ticket could no longer enter anyway.
	var kept time.Time
	if err := f.db.QueryRow(t.Context(), `SELECT max(expires_at) FROM host_sso_tickets`).Scan(&kept); err != nil || !kept.Equal(f.now.Add(HostTicketLifetime+HostClockAllowance)) {
		t.Fatal(kept, err)
	}
}

func TestConcurrentReplayOfAHostTicketEntersOnce(t *testing.T) {
	f := newHostFixture(t)
	f.own(f.userID())
	ticket := f.ticket(nil)
	const presenters = 12
	var wg sync.WaitGroup
	var mu sync.Mutex
	entered, refused := 0, 0
	start := make(chan struct{})
	for range presenters {
		wg.Go(func() {
			<-start
			_, err := f.s.EnterFromHost(context.Background(), ticket)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				entered++
			case errors.Is(err, ErrHostTicket):
				refused++
			default:
				t.Error(err)
			}
		})
	}
	close(start)
	wg.Wait()
	if entered != 1 || refused != presenters-1 {
		t.Fatalf("entered %d, refused %d", entered, refused)
	}
	if n := f.count(`SELECT count(*) FROM sessions`); n != 1 {
		t.Fatalf("sessions = %d", n)
	}
}

func TestHostSignInIsOffWithoutAKeyOrAnOrigin(t *testing.T) {
	f := newHostFixture(t)
	f.own(f.userID())
	ticket := f.ticket(nil)
	// No Admin origin: nothing is read.
	off := New(Deps{DB: f.db, Now: f.s.deps.Now})
	if off.HostSignInConfigured() {
		t.Fatal("configured without ADMIN_ORIGIN")
	}
	if _, err := off.EnterFromHost(t.Context(), ticket); !errors.Is(err, ErrHostSSODisabled) {
		t.Fatal(err)
	}
	// No key: a self-hosted store.
	empty := ""
	if changed, _, err := ProvisionHost(t.Context(), f.db, HostProvision{PublicKey: &empty}); err != nil || len(changed) != 1 {
		t.Fatal(changed, err)
	}
	if _, err := f.s.EnterFromHost(t.Context(), ticket); !errors.Is(err, ErrHostSSODisabled) {
		t.Fatal(err)
	}
	if n := f.count(`SELECT (SELECT count(*) FROM sessions) + (SELECT count(*) FROM host_sso_tickets) + (SELECT count(*) FROM audit_events)`); n != 0 {
		t.Fatalf("rows written = %d", n)
	}
}

func TestSuspendedOwnerAndUnverifiedAccountDoNotEnterFromHost(t *testing.T) {
	f := newHostFixture(t)
	user := f.userID()
	f.own(user)
	if _, err := f.db.Exec(t.Context(), `UPDATE memberships SET suspended_at=now() WHERE user_id=$1`, user); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.EnterFromHost(t.Context(), f.ticket(nil)); !errors.Is(err, ErrHostTicket) {
		t.Fatalf("suspended owner: %v", err)
	}
	if _, err := f.db.Exec(t.Context(), `UPDATE memberships SET suspended_at=NULL; UPDATE users SET email_verified_at=NULL`); err != nil {
		t.Fatal(err)
	}
	// Where sessions count only for verified addresses, an unverified one gets none.
	strict := New(Deps{DB: f.db, AdminOrigin: hostOrigin, Mail: &codeMailer{}, Now: f.s.deps.Now})
	if _, err := strict.EnterFromHost(t.Context(), f.ticket(nil)); !errors.Is(err, ErrHostTicket) {
		t.Fatalf("unverified account: %v", err)
	}
	if _, err := f.s.EnterFromHost(t.Context(), f.ticket(nil)); err != nil {
		t.Fatalf("without account mail: %v", err)
	}
}

// The account Host created has no password: every password is wrong, with the answer an unknown
// email gets, until the owner sets one through recovery.
func TestHostAccountHasNoPassword(t *testing.T) {
	f := newHostFixture(t)
	for _, password := range []string{"", "x", "dummy password for timing"} {
		if _, _, err := f.s.SignIn(t.Context(), f.email, password); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("password %q: %v", password, err)
		}
	}
	mail := &codeMailer{}
	s := New(Deps{DB: f.db, Mail: mail, Now: func() time.Time { return time.Now().UTC() }})
	if err := s.RequestRecovery(t.Context(), f.email); err != nil {
		t.Fatal(err)
	}
	s.pending.Wait()
	if _, _, err := s.ResetPassword(t.Context(), f.email, mail.last(t, "reset"), "a password of their own"); err != nil {
		t.Fatal(err)
	}
	if _, session, err := s.SignIn(t.Context(), f.email, "a password of their own"); err != nil || session.Token == "" {
		t.Fatal(err)
	}
}

func TestProvisionHostIsIdempotent(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	pgtest.Store(t, db)
	public, _, _ := ed25519.GenerateKey(rand.Reader)
	email, key := " Merchant@Example.test ", base64.RawURLEncoding.EncodeToString(public)
	p := HostProvision{OwnerEmail: &email, PublicKey: &key}
	for i, want := range [][2]int{{2, 0}, {0, 2}} {
		changed, unchanged, err := ProvisionHost(t.Context(), db, p)
		if err != nil || len(changed) != want[0] || len(unchanged) != want[1] {
			t.Fatalf("run %d: %v %v %v", i, changed, unchanged, err)
		}
	}
	var users int
	var hash string
	var verified bool
	if err := db.QueryRow(t.Context(), `SELECT count(*) OVER (), password_hash, email_verified_at IS NOT NULL FROM users WHERE email='merchant@example.test'`).Scan(&users, &hash, &verified); err != nil || users != 1 || hash != "" || !verified {
		t.Fatal(users, hash, verified, err)
	}
	// The same key in the other alphabet and padding is the same key; another key replaces it.
	padded := base64.StdEncoding.EncodeToString(public)
	if changed, _, err := ProvisionHost(t.Context(), db, HostProvision{PublicKey: &padded}); err != nil || len(changed) != 0 {
		t.Fatal(changed, err)
	}
	next, _, _ := ed25519.GenerateKey(rand.Reader)
	rotated := base64.StdEncoding.EncodeToString(next)
	if changed, _, err := ProvisionHost(t.Context(), db, HostProvision{PublicKey: &rotated}); err != nil || len(changed) != 1 {
		t.Fatal(changed, err)
	}
	// An owner who signed up with a password keeps the account: nothing is created or reset.
	if _, err := db.Exec(t.Context(), `UPDATE users SET password_hash='kept'; INSERT INTO memberships(user_id,role) SELECT id,'owner' FROM users`); err != nil {
		t.Fatal(err)
	}
	if changed, unchanged, err := ProvisionHost(t.Context(), db, HostProvision{OwnerEmail: &email}); err != nil || len(changed) != 0 || len(unchanged) != 1 {
		t.Fatal(changed, unchanged, err)
	}
	if err := db.QueryRow(t.Context(), `SELECT password_hash FROM users`).Scan(&hash); err != nil || hash != "kept" {
		t.Fatal(hash, err)
	}
	// Another merchant's address does not take over a store that has its owner, and the key
	// sent with it is not stored either.
	someone := "someone@example.test"
	if _, _, err := ProvisionHost(t.Context(), db, HostProvision{OwnerEmail: &someone, PublicKey: &key}); !errors.Is(err, ErrHostOwner) {
		t.Fatal(err)
	}
	var stored []byte
	if err := db.QueryRow(t.Context(), `SELECT public_key FROM host_sso_keys`).Scan(&stored); err != nil || !ed25519.PublicKey(stored).Equal(next) {
		t.Fatal(err)
	}
	for name, bad := range map[string]HostProvision{
		"short key": {PublicKey: new("c2hvcnQ")}, "not base64": {PublicKey: new("!!!")}, "no address": {OwnerEmail: new("merchant")},
	} {
		if _, _, err := ProvisionHost(t.Context(), db, bad); !errors.Is(err, ErrHostKey) && !errors.Is(err, ErrHostEmail) {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

func TestAdminOriginForm(t *testing.T) {
	for raw, want := range map[string]string{
		"https://Admin.Shop.test": "https://admin.shop.test", "https://admin.shop.test/": "https://admin.shop.test",
		"https://shop.test:8443": "https://shop.test:8443", "http://admin.localhost:8080": "http://admin.localhost:8080",
		"": "", "admin.shop.test": "", "https://admin.shop.test/x": "", "https://u@admin.shop.test": "", "ftp://admin.shop.test": "",
	} {
		if got := AdminOrigin(raw); got != want {
			t.Errorf("AdminOrigin(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestSupportHostTicket(t *testing.T) {
	f := newHostFixture(t)
	ctx := t.Context()
	f.own(f.userID())
	const subject = "support@merqa.invalid"
	ticket := func(sub, role, scope, act string) string {
		return f.ticket(func(c map[string]any) { c["sub"], c["role"], c["scope"], c["act"] = sub, role, scope, act })
	}
	for _, raw := range []string{
		ticket(f.email, "support", "edit", "Kim"), ticket(f.email, "", "view", "Kim"), ticket(f.email, "owner", "", ""),
		ticket(subject, "support", "admin", "Kim"), ticket(subject, "support", "view", "   "), ticket(subject, "support", "view", "K\nim"),
	} {
		if _, err := f.s.EnterFromHost(ctx, raw); !errors.Is(err, ErrHostTicket) {
			t.Fatalf("invalid grant accepted: %v", err)
		}
	}
	// Even if a pre-existing account has this address, it cannot become the support principal.
	if _, err := f.db.Exec(ctx, "UPDATE users SET email=$1 WHERE email=$2", subject, f.email); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.EnterFromHost(ctx, ticket(subject, "", "", "")); !errors.Is(err, ErrHostTicket) {
		t.Fatal(err)
	}
	raw := ticket(subject, "support", "view", "Kim")
	session, err := f.s.EnterFromHost(ctx, raw)
	if err != nil || !session.ExpiresAt.Equal(f.now.Add(time.Hour)) {
		t.Fatal(session.ExpiresAt, err)
	}
	if _, err := f.s.EnterFromHost(ctx, raw); !errors.Is(err, ErrHostTicket) {
		t.Fatal("replay", err)
	}
	if f.count("SELECT count(*) FROM sessions") != 0 || f.count("SELECT count(*) FROM users") != 1 {
		t.Fatal("unexpected account or session")
	}
	if _, err := f.s.Resolve(ctx, session.Token, uuid.Nil); !errors.Is(err, ErrNoSession) {
		t.Fatal("support resolved as account", err)
	}
	access, err := f.s.ResolveAdmin(ctx, session.Token, uuid.Nil)
	if err != nil || access.Role != "support" || access.UserID != uuid.Nil || access.SupportName != "Kim" || access.StoreID != f.store || access.Can("products.write") {
		t.Fatal(access, err)
	}
	f.now = f.now.Add(time.Hour)
	if _, err := f.s.ResolveAdmin(ctx, session.Token, uuid.Nil); !errors.Is(err, ErrNoSession) {
		t.Fatal("expired support", err)
	}
	session, err = f.s.EnterFromHost(ctx, ticket(subject, "support", "edit", "Kim"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(ctx, "DELETE FROM host_sso_keys"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.ResolveAdmin(ctx, session.Token, uuid.Nil); !errors.Is(err, ErrNoSession) {
		t.Fatal("removed key", err)
	}
}
