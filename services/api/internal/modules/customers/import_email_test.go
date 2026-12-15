package customers

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"tabcommerce.io/platform/pgtest"
)

// One customer per address (customers_email_key). An import meets an address the store already knows in
// three ways: a shopper who registered before the import reached them, a source customer whose address
// changed to a held one, and a second source customer with the address of one already imported.
func TestImportedCustomerSharesNoAddress(t *testing.T) {
	db := pgtest.Pool(t)
	pgtest.Store(t, db)
	ctx := t.Context()
	at := time.Date(2019, 3, 1, 9, 0, 0, 0, time.UTC)
	write := func(target int64, in ImportCustomer, adopt func(int64) (bool, error)) (id int64, err error) {
		in.Registered = at
		err = pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
			id, err = WriteImportedCustomer(ctx, tx, target, in, adopt)
			if err == nil || !errors.Is(err, ErrImportEmailTaken) {
				return err
			}
			// A refused record leaves the import's transaction usable for the records after it.
			var one int
			if scanErr := tx.QueryRow(ctx, `SELECT 1`).Scan(&one); scanErr != nil {
				t.Errorf("the transaction after a refused record: %v", scanErr)
			}
			return err
		})
		return id, err
	}
	type customer struct {
		First, Last, Phone string
		Marketing          bool
		Created            time.Time
		Version            int64
	}
	read := func(id int64) (c customer) {
		t.Helper()
		if err := db.QueryRow(ctx, `SELECT first_name,last_name,phone,accepts_marketing,created_at,version FROM commerce.customers WHERE id=$1`, id).
			Scan(&c.First, &c.Last, &c.Phone, &c.Marketing, &c.Created, &c.Version); err != nil {
			t.Fatal(err)
		}
		return c
	}
	joined := time.Date(2026, 5, 4, 12, 0, 0, 0, time.UTC)
	var shopper int64
	if err := db.QueryRow(ctx, `INSERT INTO commerce.customers(email,first_name,accepts_marketing,created_at) VALUES ('ada@example.test','Ada',true,$1) RETURNING id`, joined).Scan(&shopper); err != nil {
		t.Fatal(err)
	}

	// The shopper registered on the storefront before the import reached them: the import adopts the row.
	// Name and phone follow the source; the consent they gave here and the day they joined do not.
	source := ImportCustomer{Email: "Ada@Example.test", FirstName: "Ada", LastName: "Lovelace", Marketing: false, Billing: ImportAddress{City: "London", Phone: "555"}}
	got, err := write(0, source, nil)
	if err != nil || got != shopper {
		t.Fatalf("an import of a known address: customer %d (want %d) %v", got, shopper, err)
	}
	if c := read(shopper); c.Last != "Lovelace" || c.Phone != "555" || !c.Marketing || !c.Created.Equal(joined) {
		t.Fatalf("the adopted customer: %+v", c)
	}
	var count int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM commerce.customers WHERE lower(email)='ada@example.test'`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("customers with the address: %d %v", count, err)
	}
	// From then on the customer is the import's, like one it created: a later run writes the source's values.
	source.LastName = "King"
	if got, err := write(shopper, source, nil); err != nil || got != shopper {
		t.Fatalf("a later run: %d %v", got, err)
	}
	if c := read(shopper); c.Last != "King" || c.Marketing || !c.Created.Equal(at) {
		t.Fatalf("the customer after a later run: %+v", c)
	}

	// A customer the import creates takes every value from the source.
	other, err := write(0, ImportCustomer{Email: "grace@example.test", FirstName: "Grace", Marketing: true}, nil)
	if err != nil || other == shopper {
		t.Fatalf("a new address: %d %v", other, err)
	}
	if c := read(other); !c.Marketing || !c.Created.Equal(at) {
		t.Fatalf("the created customer: %+v", c)
	}
	// The source renamed Grace's account to Ada's address. Nothing is merged and nothing is written.
	before := read(other)
	if _, err = write(other, ImportCustomer{Email: "ada@example.test", FirstName: "Changed"}, nil); !errors.Is(err, ErrImportEmailTaken) {
		t.Fatalf("an imported customer moved onto a held address: %v", err)
	}
	if c := read(other); c != before {
		t.Fatalf("the refused change was written: %+v", c)
	}
	// A second source customer with the address of a customer the import may not adopt.
	asked := int64(0)
	refuse := func(held int64) (bool, error) { asked = held; return false, nil }
	before = read(other)
	if _, err = write(0, ImportCustomer{Email: "GRACE@example.test", FirstName: "Impostor"}, refuse); !errors.Is(err, ErrImportEmailTaken) || asked != other {
		t.Fatalf("a first write onto a customer it may not adopt: asked about %d, %v", asked, err)
	}
	if c := read(other); c != before {
		t.Fatalf("the refused record was written: %+v", c)
	}
}

// A storefront registration and an import that reach the same address at once produce one customer:
// both take the store's customer lock, so the import sees the registration and adopts it.
func TestImportWaitsForARegistrationOfTheSameAddress(t *testing.T) {
	db := pgtest.Pool(t)
	pgtest.Store(t, db)
	ctx := t.Context()
	signup, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = signup.Rollback(context.Background()) }()
	var shopper int64
	if _, err := signup.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('storefront-customers:'||(SELECT store_id::text FROM store_identity),0))`); err != nil {
		t.Fatal(err)
	}
	if err := signup.QueryRow(ctx, `INSERT INTO commerce.customers(email) VALUES ('lin@example.test') RETURNING id`).Scan(&shopper); err != nil {
		t.Fatal(err)
	}
	type result struct {
		id  int64
		err error
	}
	done := make(chan result, 1)
	go func() {
		var r result
		r.err = pgx.BeginFunc(context.Background(), db, func(tx pgx.Tx) error {
			var err error
			r.id, err = WriteImportedCustomer(context.Background(), tx, 0, ImportCustomer{Email: "lin@example.test", Registered: time.Now()}, nil)
			return err
		})
		done <- r
	}()
	deadline := time.Now().Add(10 * time.Second)
	for waiting := false; !waiting; {
		select {
		case r := <-done:
			t.Fatalf("the import did not wait for the registration: %+v", r)
		case <-time.After(10 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			t.Fatal("the import never reached the customer lock")
		}
		if err := db.QueryRow(ctx, `SELECT EXISTS (SELECT FROM pg_stat_activity
 WHERE datname = current_database() AND wait_event_type = 'Lock' AND wait_event = 'advisory')`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
	}
	if err := signup.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if r := <-done; r.err != nil || r.id != shopper {
		t.Fatalf("the import after the registration: customer %d (want %d) %v", r.id, shopper, r.err)
	}
}
