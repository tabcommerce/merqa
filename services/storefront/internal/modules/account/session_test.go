package account

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/pgtest/roletest"
)

func TestPrivacyErasureWithIssuedCredentialHashes(t *testing.T) {
	ctx, db := t.Context(), pgtest.Pool(t)
	store := pgtest.Store(t, db)
	current, replaced, other := CustomerScope{store, uuid.New()}, CustomerScope{store, uuid.New()}, CustomerScope{store, uuid.New()}
	const id int64 = 9007199254740993
	const address = "customer@example.invalid"
	const peer = "192.0.2.68"
	now := time.Now()
	codes := map[CustomerScope]string{}
	tokens := map[CustomerScope]string{}
	auth := Credentials{
		DB: db, Key: []byte("fixture-customer-pepper-not-shared-with-jobs"), Now: func() time.Time { return now },
		Lookup: func(_ context.Context, _ CustomerScope, email string, nativeID int64) (NativeIdentity, error) {
			if email == address || nativeID == id {
				return NativeIdentity{ID: id, Email: address}, nil
			}
			return NativeIdentity{}, nil
		},
		Deliver: func(_ context.Context, scope CustomerScope, _, _, code string) error { codes[scope] = code; return nil },
	}
	issue := func(scope CustomerScope) {
		t.Helper()
		if err := auth.Request(ctx, scope, " Customer@Example.Invalid ", peer); err != nil {
			t.Fatal(err)
		}
	}
	for _, scope := range []CustomerScope{current, replaced, other} {
		issue(scope)
		token, err := auth.Exchange(ctx, scope, address, codes[scope], peer)
		if err != nil {
			t.Fatal(err)
		}
		tokens[scope] = token
		if saved, err := auth.ChangeWishlist(ctx, scope, token, []int64{43}, 0); err != nil || !slices.Equal(saved, []int64{43}) {
			t.Fatalf("seed wishlist: %v %v", saved, err)
		}
	}
	queries := map[string]string{}
	for _, q := range roletest.Queries(t, "../../../../jobs/internal/persistence/postgres/sqlc/privacy_erasures.sql.go") {
		queries[q.Name] = q.SQL
	}
	seedRecovery := func(scope CustomerScope) {
		t.Helper()
		if _, err := db.Exec(ctx, `INSERT INTO commerce.recovery_generations(source_id,email,lines,state,created_at,mutated_at,expires_at) VALUES($1,' Customer@Example.Invalid ','[]','expired',now(),now(),now()+interval '1 day')`, scope.Source); err != nil {
			t.Fatal(err)
		}
	}
	seedRecovery(current)
	seedRecovery(replaced)
	now = now.Add(time.Minute)
	issue(current)
	var count int
	if err := db.QueryRow(ctx, queries["ErasePrivacyRecoveryWindow"], address, 16).Scan(&count); err != nil || count != 2 {
		t.Fatalf("email erasure did not find both recovery sources: %d %v", count, err)
	}
	if got, err := auth.Resolve(ctx, current, tokens[current]); err != nil || got.ID != id {
		t.Fatalf("email erased a live HMAC-backed session: %d %v", got.ID, err)
	}
	if _, err := auth.Exchange(ctx, current, address, codes[current], peer); err != nil {
		t.Fatalf("email erased an unspent HMAC-backed code: %v", err)
	}
	seedRecovery(current)
	now = now.Add(time.Minute)
	issue(current)
	if err := db.QueryRow(ctx, queries["ErasePrivacyAccount"], current.Source, id).Scan(&count); err != nil || count != 2 {
		t.Fatalf("ID erasure did not remove binding and code: %d %v", count, err)
	}
	if _, err := auth.Resolve(ctx, current, tokens[current]); !errors.Is(err, ErrSignedOut) {
		t.Fatalf("ID erasure left a live session: %v", err)
	}
	if _, err := auth.Exchange(ctx, current, address, codes[current], peer); !errors.Is(err, ErrInvalidCode) {
		t.Fatalf("ID erasure left a live code: %v", err)
	}
	if err := db.QueryRow(ctx, `SELECT count(*) FROM commerce.recovery_generations`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("ID erasure changed email-selected recoveries: %d %v", count, err)
	}
	for _, scope := range []CustomerScope{replaced, other} {
		saved, err := auth.ChangeWishlist(ctx, scope, tokens[scope], nil, 0)
		if err != nil || !slices.Equal(saved, []int64{43}) {
			t.Fatalf("another source lost its same-ID wishlist: %v %v", saved, err)
		}
	}
}

func TestStoreBoundCustomerSessionLifecycle(t *testing.T) {
	ctx := t.Context()
	pool := pgtest.Pool(t)
	a := CustomerScope{pgtest.Store(t, pool), uuid.New()}
	b := CustomerScope{pgtest.Store(t, pool), uuid.New()}
	now := time.Now().UTC()
	email := "shopper@example.invalid"
	native := NativeIdentity{ID: 17, Email: email}
	code := ""
	auth := Credentials{DB: pool, Key: []byte("test-only-32-byte-credential-key"), Now: func() time.Time { return now },
		Lookup: func(_ context.Context, scope CustomerScope, address string, id int64) (NativeIdentity, error) {
			if scope != a || (address != "" && address != native.Email) || (id != 0 && id != 17) {
				return NativeIdentity{}, nil
			}
			return native, nil
		}, Deliver: func(_ context.Context, _ CustomerScope, _, _ string, value string) error { code = value; return nil },
	}
	issue := func(scope CustomerScope, address string) {
		t.Helper()
		if err := auth.Request(ctx, scope, address, "2001:db8::1"); err != nil {
			t.Fatal(err)
		}
	}
	issue(b, email)
	if code != "" {
		t.Fatal("unknown address got code")
	}
	native.Staff = true
	issue(a, email)
	if code != "" {
		t.Fatal("staff got code")
	}
	native.Staff = false
	now = now.Add(time.Minute)
	issue(a, email)
	if len(code) != 6 {
		t.Fatal("expected six digit email code")
	}
	verify := func(scope CustomerScope, value string) (string, error) {
		return auth.Exchange(ctx, scope, email, value, "2001:db8::1")
	}
	if _, err := verify(b, code); !errors.Is(err, ErrInvalidCode) {
		t.Fatalf("cross-store exchange: %v", err)
	}
	var wg sync.WaitGroup
	results := make(chan string, 2)
	for range 2 {
		wg.Go(func() {
			token, err := verify(a, code)
			if err != nil && !errors.Is(err, ErrInvalidCode) {
				t.Error(err)
			}
			results <- token
		})
	}
	wg.Wait()
	close(results)
	var tokens []string
	for token := range results {
		if token != "" {
			tokens = append(tokens, token)
		}
	}
	if len(tokens) != 1 {
		t.Fatalf("concurrent exchange minted %d sessions", len(tokens))
	}
	token := tokens[0]
	for _, scope := range []CustomerScope{b, {a.Store, uuid.New()}} {
		if _, err := auth.Resolve(ctx, scope, token); !errors.Is(err, ErrSignedOut) {
			t.Fatalf("wrong scope accepted: %v", err)
		}
	}
	if got, err := auth.Resolve(ctx, a, token); err != nil || got.ID != 17 {
		t.Fatalf("own identity: %v %v", got, err)
	}
	if ids, err := auth.ChangeWishlist(ctx, a, token, []int64{4, 2, 4}, 0); err != nil || !slices.Equal(ids, []int64{4, 2}) {
		t.Fatalf("initial wishlist: %v %v", ids, err)
	}
	if ids, err := auth.ChangeWishlist(ctx, a, token, []int64{8, 4, 9}, 0); err != nil || !slices.Equal(ids, []int64{8, 9, 4, 2}) {
		t.Fatalf("guest merge reordered existing entries: %v %v", ids, err)
	}
	if ids, err := auth.ChangeWishlist(ctx, b, token, nil, 8); !errors.Is(err, ErrSignedOut) || len(ids) != 0 {
		t.Fatalf("foreign wishlist: %v %v", ids, err)
	}
	if ids, err := auth.ChangeWishlist(ctx, a, token, nil, 8); err != nil || !slices.Equal(ids, []int64{9, 4, 2}) {
		t.Fatalf("remove: %v %v", ids, err)
	}
	native.Email = "replaced@example.invalid"
	if _, err := auth.Resolve(ctx, a, token); !errors.Is(err, ErrSignedOut) {
		t.Fatalf("changed email accepted: %v", err)
	}
	native.Email = email
	if _, err := auth.Resolve(ctx, a, token); !errors.Is(err, ErrSignedOut) {
		t.Fatalf("revoked session revived: %v", err)
	}
	now = now.Add(time.Minute)
	issue(a, email)
	token, err := verify(a, code)
	if err != nil {
		t.Fatal(err)
	}
	if err = auth.Logout(ctx, a, token); err != nil {
		t.Fatal(err)
	}
	if _, err = auth.Resolve(ctx, a, token); !errors.Is(err, ErrSignedOut) {
		t.Fatalf("logged-out token accepted: %v", err)
	}
	now = now.Add(time.Hour)
	issue(a, email)
	token, err = verify(a, code)
	if err != nil {
		t.Fatal(err)
	}
	const target = "new@example.invalid"
	auth.UpdateEmail = func(_ context.Context, s CustomerScope, id int64, oldEmail, newEmail string) error {
		if s != a || id != 17 || oldEmail != native.Email || newEmail != target {
			t.Fatal("bad native email mutation")
		}
		native.Email = newEmail
		return nil
	}
	if err = auth.RequestEmailChange(ctx, a, token, target, "192.0.2.1"); err != nil {
		t.Fatal(err)
	}
	if _, err = auth.Exchange(ctx, a, target, code, "192.0.2.1"); !errors.Is(err, ErrInvalidCode) {
		t.Fatalf("change proof used for sign-in: %v", err)
	}
	if err = auth.ConfirmEmailChange(ctx, a, token, target, code, "192.0.2.1"); err != nil {
		t.Fatal(err)
	}
	if _, err = auth.Resolve(ctx, a, token); !errors.Is(err, ErrSignedOut) {
		t.Fatalf("email change kept old session: %v", err)
	}
}

func TestCustomerSigninWindows(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Pool(t)
	s := CustomerScope{pgtest.Store(t, db), uuid.New()}
	now := time.Now().UTC()
	const email = "customer@example.invalid"
	const ip = "2001:db8::1"
	var code string
	c := Credentials{DB: db, Key: []byte("test-only-32-byte-credential-key"), Now: func() time.Time { return now }, Lookup: func(_ context.Context, _ CustomerScope, addr string, id int64) (NativeIdentity, error) {
		if addr == email || id == 9 {
			return NativeIdentity{ID: 9, Email: email}, nil
		}
		return NativeIdentity{}, nil
	}, Deliver: func(_ context.Context, _ CustomerScope, _, _ string, value string) error { code = value; return nil }}
	issue := func() {
		t.Helper()
		if err := c.Request(ctx, s, email, ip); err != nil {
			t.Fatal(err)
		}
	}
	issue()
	now = now.Add(59 * time.Second)
	if err := c.Request(ctx, s, email, ip); !errors.Is(err, ErrCodeLimit) {
		t.Fatalf("early resend: %v", err)
	}
	now = now.Add(time.Second)
	issue()
	invalid := func(value string) {
		t.Helper()
		if _, err := c.Exchange(ctx, s, email, value, ip); !errors.Is(err, ErrInvalidCode) {
			t.Fatalf("expected invalid code, got %v", err)
		}
	}
	for range 5 {
		invalid("bad")
	}
	invalid(code)
	now = now.Add(time.Minute)
	issue()
	now = now.Add(10 * time.Minute)
	invalid(code)
	issue()
	now = now.Add(10*time.Minute - time.Second)
	token, err := c.Exchange(ctx, s, email, code, ip)
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(14 * 24 * time.Hour)
	if _, err = c.Resolve(ctx, s, token); !errors.Is(err, ErrSignedOut) {
		t.Fatalf("expired session: %v", err)
	}
	for i := range 10 {
		if err = c.Request(ctx, s, fmt.Sprintf("unknown%d@example.invalid", i), fmt.Sprintf("2001:db8::%x", i+1)); err != nil {
			t.Fatal(err)
		}
	}
	if err = c.Request(ctx, s, email, "2001:db8::fe"); !errors.Is(err, ErrCodeLimit) {
		t.Fatalf("same /64 limit: %v", err)
	}
	if err = c.Request(ctx, s, email, "2001:db8:0:1::1"); err != nil {
		t.Fatalf("different /64 refused: %v", err)
	}
}

func TestRestoredWishlistIsNotASession(t *testing.T) {
	ctx := t.Context()
	source, target := pgtest.IsolatedPool(t), pgtest.IsolatedPool(t)
	scope := CustomerScope{pgtest.Store(t, source), uuid.New()}
	const email = "buyer@example.invalid"
	var code string
	c := Credentials{DB: source, Key: []byte("test-only-32-byte-credential-key"), Lookup: func(context.Context, CustomerScope, string, int64) (NativeIdentity, error) {
		return NativeIdentity{ID: 17, Email: email}, nil
	}, Deliver: func(_ context.Context, _ CustomerScope, _, _ string, value string) error { code = value; return nil }}
	if err := c.Request(ctx, scope, email, "192.0.2.1"); err != nil {
		t.Fatal(err)
	}
	cookie, err := c.Exchange(ctx, scope, email, code, "192.0.2.1")
	if err != nil {
		t.Fatal(err)
	}
	want := []int64{91, 7, 42}
	if _, err = c.ChangeWishlist(ctx, scope, cookie, want, 0); err != nil {
		t.Fatal(err)
	}
	var bound CustomerScope
	var customerID int64
	var saved []int64
	if err = source.QueryRow(ctx, `SELECT source_id,customer_id,wishlist FROM customer_account_bindings`).Scan(&bound.Source, &customerID, &saved); err != nil {
		t.Fatal(err)
	}
	if _, err = target.Exec(ctx, `INSERT INTO stores(name) VALUES ('clean target')`); err != nil {
		t.Fatal(err)
	}
	if _, err = target.Exec(ctx, `INSERT INTO customer_account_bindings(source_id,customer_id,wishlist) VALUES($1,$2,$3)`, bound.Source, customerID, saved); err != nil {
		t.Fatal(err)
	}
	c.DB = target // Same scope, key, Woo authority and unexpired cookie, but no imported credentials.
	c.Deliver = func(context.Context, CustomerScope, string, string, string) error {
		t.Fatal("binding restore sent mail")
		return nil
	}
	if _, err = c.Resolve(ctx, scope, cookie); !errors.Is(err, ErrSignedOut) {
		t.Fatalf("restored cookie: %v", err)
	}
	if _, err = c.ChangeWishlist(ctx, scope, cookie, nil, 91); !errors.Is(err, ErrSignedOut) {
		t.Fatalf("old cookie modified wishlist: %v", err)
	}
	if err = target.QueryRow(ctx, `SELECT wishlist FROM customer_account_bindings WHERE source_id=$1 AND customer_id=17`, scope.Source).Scan(&saved); err != nil || !slices.Equal(saved, want) {
		t.Fatalf("restored wishlist %v, err=%v", saved, err)
	}
}
