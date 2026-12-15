package dataretention

import (
	"log/slog"
	"testing"

	"github.com/google/uuid"

	"tabcommerce.io/domain/commerce/nativesource"
	"tabcommerce.io/platform/eventbus"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/pgtest/roletest"
	"tabcommerce.io/platform/riverqueue"
)

// A customer's account is written by Storefront under the store's native source
// (nativesource.ID, used by services/storefront/internal/modules/account), and the Admin API binds an
// erasure request for a customer ID to the same value. The erasure therefore deletes the binding with its
// wishlist, every session of it and the sign-in codes issued to the customer. A request bound to any other
// source (what a Woo connection's source_id used to be) names no account and deletes nothing.
func TestAccountErasureDeletesTheStorefrontBinding(t *testing.T) {
	ctx := t.Context()
	db := pgtest.PristinePool(t)
	logger := slog.New(slog.DiscardHandler)
	if err := riverqueue.Migrate(ctx, db, logger); err != nil {
		t.Fatal(err)
	}
	if err := eventbus.Initialize(ctx, db, eventbus.Topic); err != nil {
		t.Fatal(err)
	}
	store, other := pgtest.Store(t, db), uuid.New()
	const subject, bystander = int64(9007199254740993), int64(17)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	// What Storefront writes when a customer signs in: binding, session, sign-in code, all under the
	// store's native source. The bystander and the other store's customer with the same ID must survive.
	for _, row := range []struct {
		store    uuid.UUID
		customer int64
		tag      string
	}{{store, subject, "a"}, {store, bystander, "b"}, {other, subject, "c"}} {
		source := nativesource.ID(row.store)
		exec(`INSERT INTO customer_account_bindings(source_id,customer_id,wishlist) VALUES ($1, $2, '{4,5}')`, source, row.customer)
		exec(`INSERT INTO customer_account_sessions(source_id,customer_id,session_hash,address_hash,expires_at) VALUES ($1, $2, sha256(convert_to('session-'||$3,'UTF8')), sha256(convert_to('address-'||$3,'UTF8')), now()+interval '1 day')`, source, row.customer, row.tag)
		exec(`INSERT INTO customer_signin_codes(source_id,address_hash,code_hash,customer_id,issued_at,attempts_left) VALUES ($1, sha256(convert_to('address-'||$3,'UTF8')), sha256(convert_to('code-'||$3,'UTF8')), $2, now(), 5)`, source, row.customer, row.tag)
	}
	counts := func(store uuid.UUID, customer int64) (bindings, sessions, codes int) {
		t.Helper()
		if err := db.QueryRow(ctx, `SELECT
			(SELECT count(*) FROM customer_account_bindings WHERE customer_id=$1 AND source_id=$2),
			(SELECT count(*) FROM customer_account_sessions WHERE customer_id=$1 AND source_id=$2),
			(SELECT count(*) FROM customer_signin_codes WHERE customer_id=$1 AND source_id=$2)`, customer, nativesource.ID(store)).Scan(&bindings, &sessions, &codes); err != nil {
			t.Fatal(err)
		}
		return bindings, sessions, codes
	}
	jobs := roletest.Committed(t, db, "../../../../../db/roles/jobs.sql", "account_erasure_jobs_")
	worker := &Erasures{DB: jobs, Logger: logger}
	request := func(source uuid.UUID) {
		t.Helper()
		exec(`INSERT INTO commerce.privacy_erasures(requested_by,email,customer_source_id,customer_id,state) VALUES (gen_random_uuid(), '', $1, $2, 'accounts')`, source, subject)
		if claimed, err := worker.RunOne(ctx); !claimed || err != nil {
			t.Fatalf("account erasure claimed=%t: %v", claimed, err)
		}
	}

	// A request bound to a source that is not the store's own deletes nothing.
	request(uuid.New())
	if b, s, c := counts(store, subject); b != 1 || s != 1 || c != 1 {
		t.Fatalf("a foreign source erased the account: bindings=%d sessions=%d codes=%d", b, s, c)
	}

	// The request the Admin API records for a customer ID.
	request(nativesource.ID(store))
	if b, s, c := counts(store, subject); b != 0 || s != 0 || c != 0 {
		t.Fatalf("the customer's account survived its erasure: bindings=%d sessions=%d codes=%d", b, s, c)
	}
	if b, s, c := counts(store, bystander); b != 1 || s != 1 || c != 1 {
		t.Fatalf("another customer's account was erased: bindings=%d sessions=%d codes=%d", b, s, c)
	}
	if b, s, c := counts(other, subject); b != 1 || s != 1 || c != 1 {
		t.Fatalf("another store's customer with the same ID was erased: bindings=%d sessions=%d codes=%d", b, s, c)
	}
}
