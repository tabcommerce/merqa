package paymentledger

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"tabcommerce.io/api/testdata/checkoutgrant"
	"tabcommerce.io/api/testdata/nativeorder"
	checkoutwire "tabcommerce.io/domain/commerce/pricing/checkout"
	ledger "tabcommerce.io/domain/payments"
	"tabcommerce.io/platform/pgtest"
)

func TestCheckoutPolicyChangeBeforeChargeReleasesOriginalReservation(t *testing.T) {
	for _, scenario := range []string{"new translation after absence", "changed localized digest", "unchanged proof"} {
		t.Run(scenario, func(t *testing.T) {
			db := pgtest.Pool(t)
			ctx := t.Context()
			store := pgtest.Store(t, db)
			source := store // a native attempt's origin is its own store
			now := time.Now().UTC().Truncate(time.Microsecond)
			checkout, order := nativeorder.Place(t, db, store, "USD", "7.99")
			a := CheckoutIntent{Store: store, Checkout: checkout, Revision: 1, Attempt: 1, Generation: 1, Inventory: json.RawMessage(`{"owners":[7]}`), Change: uuid.New(), Prepare: uuid.New(), AbandonAt: now.Add(time.Hour), Provider: "stripe", Mode: "test", Merchant: "merchant", ConnectionGeneration: 1}
			checkoutgrant.Select(t, db, &a)
			exec := func(query string, args ...any) {
				t.Helper()
				if _, err := db.Exec(ctx, query, args...); err != nil {
					t.Fatal(err)
				}
			}
			change := func(text string) {
				exec(`INSERT INTO commerce.translation_fields(source_id,object_type,object_id,market_id,locale,field,value,source_digest,revision)
      VALUES($1,'page',8,'home','de_DE','content',$2,repeat('a',64),gen_random_uuid())
      ON CONFLICT (source_id,object_type,object_id,market_id,locale,field) DO UPDATE SET value=excluded.value,revision=excluded.revision`, source, text)
			}
			if scenario == "changed localized digest" {
				change("German terms")
			}
			var raw []byte
			if err := db.QueryRow(ctx, `SELECT commerce.checkout_policy_fields($1,8,'home','de_DE')`, source).Scan(&raw); err != nil {
				t.Fatal(err)
			}
			var fields struct {
				Revisions []string
				Digest    string
			}
			if json.Unmarshal(raw, &fields) != nil || len(fields.Revisions) != 9 {
				t.Fatal("incomplete page revisions")
			}
			digest := fmt.Sprintf("%x", sha256.Sum256([]byte("Terms")))
			if fields.Digest == "" {
				fields.Digest = digest
			}
			policy := &checkoutwire.CheckoutPolicy{Market: "home", Locale: "de_DE", Pages: map[string]checkoutwire.PolicyPage{"terms": {ID: 8, NativeDigest: digest, LocalizedDigest: fields.Digest, Revisions: fields.Revisions}}}
			a.Quote, _ = json.Marshal(FrozenCheckout{Quote: checkoutwire.PrepareQuote{Policy: policy, PaymentMethod: "merqa_stripe", Items: []checkoutwire.PrepareItem{{Product: 17, Quantity: 1, Total: "7.99"}}, Currency: "USD", Totals: map[string]string{"total": "7.99"}}, Fingerprint: strings.Repeat("a", 64), Minor: 799, Scale: 2, Issued: now, Expires: now.Add(10 * time.Minute)})
			key := CheckoutKey{store, a.Checkout, 1, 1}
			released := 0
			charges := 0
			d := CheckoutDriver{DB: db, Admission: ledger.CheckoutAdmission{Request: uuid.New(), Source: [32]byte{1}}, AdmissionExpires: now.Add(time.Minute),
				Native: func(_ context.Context, j CheckoutDispatch) (CheckoutObservation, error) {
					n := ledger.Native{Stock: ledger.Reserved, Woo: ledger.Pending, RenewAt: now.Add(8 * time.Minute), Until: now.Add(10 * time.Minute)}
					version := int64(1)
					switch j.Work.Action {
					case ledger.Prepare:
						if scenario != "unchanged proof" {
							change("Updated terms")
						}
					case ledger.Release:
						n = ledger.Native{Stock: ledger.Released, Woo: ledger.WooCancelled}
						version = 2
						released++
					default:
						t.Fatalf("unexpected native command %s", j.Work.Action)
					}
					return CheckoutObservation{Command: j.Work.Command.ID, Order: order, Version: version, LineIDs: checkoutwire.CheckoutLineIDs{Items: []int64{52}}, Native: &n}, nil
				}, Provider: func(context.Context, CheckoutDispatch) (CheckoutObservation, error) {
					charges++
					return CheckoutObservation{}, context.DeadlineExceeded
				}}
			if err := BeginCheckout(ctx, db, a); err != nil {
				t.Fatal(err)
			}
			if _, err := d.Step(ctx, key); err != nil {
				t.Fatal(err)
			}
			_, err := d.Step(ctx, key)
			if scenario == "unchanged proof" {
				if !errors.Is(err, context.DeadlineExceeded) || charges != 1 {
					t.Fatalf("unchanged proof: %v, charges %d", err, charges)
				}
				return
			}
			if !errors.Is(err, ledger.ErrCheckoutPolicyChanged) {
				t.Fatalf("charge after translation change: %v", err)
			}
			state, err := d.Step(ctx, key)
			if err != nil || charges != 0 || released != 1 || state.Woo != ledger.WooCancelled || state.Stock != ledger.Released {
				t.Fatalf("release %+v, charges %d releases %d: %v", state, charges, released, err)
			}
		})
	}
}
