package customdata

import (
	"context"
	"errors"
	"testing"
	"time"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/pgtest"
)

func TestCompanyDeleteRechecksAfterLockWait(t *testing.T) {
	for _, scenario := range []string{"checkout", "manual draft", "contact revoked"} {
		t.Run(scenario, func(t *testing.T) {
			db := pgtest.IsolatedPool(t)
			store := pgtest.Store(t, db)
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			if _, err := db.Exec(ctx, `INSERT INTO commerce.customers(id,email) VALUES(31,'buyer@example.test');
				INSERT INTO commerce.company_records(id,name,main_contact_id) VALUES(7,'Books',31);
				INSERT INTO commerce.company_records(id,name,parent_id,purchasing) VALUES(8,'North',7,'{"buyers":{"31":"ordering"}}')`); err != nil {
				t.Fatal(err)
			}

			tx, err := db.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback(ctx)
			want := ErrReferenceInUse
			switch scenario {
			case "checkout":
				var authorized bool
				if err := tx.QueryRow(ctx, "SELECT commerce.check_purchase_location(8,31,1)").Scan(&authorized); err != nil || !authorized {
					t.Fatalf("checkout authorization: %t, %v", authorized, err)
				}
			case "manual draft":
				if _, err := sqlc.New(tx).BusinessLocation(ctx, sqlc.BusinessLocationParams{LocationID: 8, Buyer: "31"}); err != nil {
					t.Fatal(err)
				}
			case "contact revoked":
				// An email change advances the company revision outside the custom data writer.
				if _, err := tx.Exec(ctx, "UPDATE commerce.customers SET email='changed@example.test' WHERE id=31"); err != nil {
					t.Fatal(err)
				}
				want = ErrEditConflict
			}

			const body = `{"id":"7","parent":"0","name":"Books","expected_revision":"1","expected_schema_revision":"0","idempotency_key":"remove","delete":true}`
			done := make(chan error, 1)
			go func() {
				done <- (Metaobjects{DB: db}).write(ctx, store, "companies/save", []byte(body), &CompanyRecord{})
			}()
			waitingOn(t, ctx, db, "transactionid", done)
			if scenario != "contact revoked" {
				state := "pending"
				if scenario == "manual draft" {
					state = "checkout-draft"
				}
				if _, err := tx.Exec(ctx, `INSERT INTO commerce.orders(id,order_state,business_purchase) VALUES(9,$1,'{"location_id":"8"}')`, state); err != nil {
					t.Fatal(err)
				}
			}
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			if err := <-done; !errors.Is(err, want) {
				t.Fatalf("delete returned %v, want %v", err, want)
			}
			var count int
			if err := db.QueryRow(ctx, "SELECT count(*) FROM commerce.company_records WHERE id IN (7,8)").Scan(&count); err != nil || count != 2 {
				t.Fatalf("retained %d records: %v", count, err)
			}
		})
	}
}
