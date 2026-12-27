package paymentledger

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"tabcommerce.io/api/testdata/checkoutgrant"
	"tabcommerce.io/api/testdata/nativeorder"

	"github.com/google/uuid"
	checkoutwire "tabcommerce.io/domain/commerce/pricing/checkout"
	ledger "tabcommerce.io/domain/payments"
	provider "tabcommerce.io/platform/payments"
	"tabcommerce.io/platform/pgtest"
)

func TestAuditedResolutionRequiresOriginalReceiptAndSurvivesLostNativeReply(t *testing.T) {
	for _, op := range []ledger.Operation{ledger.Replenish, ledger.ApproveDiscrepancy} {
		t.Run(string(op), func(t *testing.T) {
			db := pgtest.Pool(t)
			ctx := t.Context()
			store := pgtest.Store(t, db)
			reference := "pi_" + uuid.NewString()
			now := time.Now().UTC().Truncate(time.Microsecond)
			checkout, order := nativeorder.Place(t, db, store, "USD", "7.99")
			intent := CheckoutIntent{Store: store, Checkout: checkout, Revision: 1, Attempt: 1, Source: "original", Generation: 3, Inventory: json.RawMessage(`{"owners":[7]}`), Change: uuid.New(), Prepare: uuid.New(), AbandonAt: now.Add(time.Hour), Provider: "stripe", Mode: "test", Merchant: "acct_one", ConnectionGeneration: 1}
			checkoutgrant.Select(t, db, &intent)
			intent.Quote, _ = json.Marshal(FrozenCheckout{Quote: checkoutwire.PrepareQuote{PaymentMethod: "merqa_stripe", Items: []checkoutwire.PrepareItem{{Product: 17, Quantity: 1, Total: "7.99"}}, Currency: "USD", Totals: map[string]string{"total": "7.99"}}, Fingerprint: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Minor: 799, Scale: 2, Issued: now, Expires: now.Add(10 * time.Minute)})
			if err := BeginCheckout(ctx, db, intent); err != nil {
				t.Fatal(err)
			}
			key := CheckoutKey{store, intent.Checkout, 1, 1}
			d := CheckoutDriver{Admission: ledger.CheckoutAdmission{Request: uuid.New(), Source: [32]byte{1}}, AdmissionExpires: now.Add(time.Minute), DB: db, Native: func(ctx context.Context, j CheckoutDispatch) (CheckoutObservation, error) {
				n := ledger.Native{Stock: ledger.Reserved, Woo: ledger.Pending, RenewAt: now.Add(8 * time.Minute), Until: now.Add(10 * time.Minute)}
				version := int64(1)
				if j.Work.Action == ledger.SettlePaid {
					version = 2
					n = ledger.Native{Stock: ledger.Shortfall, Woo: ledger.Pending, Holds: ledger.StockShortfall}
					if op == ledger.ApproveDiscrepancy {
						n = ledger.Native{Stock: ledger.Deducted, Woo: ledger.Mismatch, Holds: ledger.ManualReview}
					}
				}
				return CheckoutObservation{Command: j.Work.Command.ID, Order: order, Version: version, LineIDs: checkoutwire.CheckoutLineIDs{Items: []int64{52}}, Native: &n}, nil
			}, Provider: func(ctx context.Context, j CheckoutDispatch) (CheckoutObservation, error) {
				return CheckoutObservation{Command: j.Work.Command.ID, Funds: ledger.PaymentCaptured, Provider: &provider.Observation{Reference: reference, State: provider.Captured, Amount: j.Payment.Amount}}, nil
			}}
			for range 3 {
				if _, err := d.Step(ctx, key); err != nil {
					t.Fatal(err)
				}
			}
			r := ResolutionRequest{Store: store, Actor: uuid.New(), Command: uuid.New(), Operation: op, NativeVersion: 2, Reason: "Original Woo inventory and receipt checked."}
			if err := db.QueryRow(ctx, `SELECT c.id,a.version,c.woo_hold_reasons FROM commerce.payment_captures c JOIN commerce.checkout_attempts a USING(checkout_id,attempt_id,quote_revision)`).Scan(&r.Receipt, &r.ExpectedVersion, &r.Holds); err != nil {
				t.Fatal(err)
			}
			bad := r
			bad.NativeVersion++
			if _, err := ClaimResolution(ctx, db, bad); !errors.Is(err, ErrCheckoutConflict) {
				t.Fatal("stale native version", err)
			}
			bad = r
			bad.Store = uuid.New()
			if _, err := ClaimResolution(ctx, db, bad); !errors.Is(err, ErrCheckoutConflict) {
				t.Fatal("foreign receipt", err)
			}
			result, err := ClaimResolution(ctx, db, r)
			if err != nil || result.State != "pending" {
				t.Fatal(result, err)
			}
			bad = r
			bad.Reason = "changed"
			if _, err := ClaimResolution(ctx, db, bad); !errors.Is(err, ErrCheckoutConflict) {
				t.Fatal("semantic replay", err)
			}
			bad = r
			bad.Command = uuid.New()
			if _, err := ClaimResolution(ctx, db, bad); !errors.Is(err, ErrCheckoutConflict) {
				t.Fatal("competing resolution", err)
			}
			if _, err := ClaimRefund(ctx, db, RefundRequest{Store: store, Receipt: r.Receipt, Actor: r.Actor, Command: uuid.New(), Currency: "USD", Lines: map[string]Allocation{"52": {Net: 12}}}); !errors.Is(err, ErrRefundConflict) {
				t.Fatal("refund raced resolution", err)
			}
			calls := 0
			native := func(ctx context.Context, j CheckoutDispatch) (CheckoutObservation, error) {
				calls++
				if _, err := db.Exec(ctx, `SELECT version FROM commerce.checkout_attempts FOR UPDATE NOWAIT`); err != nil {
					t.Fatal(err)
				}
				if j.Reference != reference || j.NativeOrder != order || j.NativeVersion != 2 || j.Review.Receipt != r.Receipt.String() || j.Review.Actor != r.Actor.String() || j.Work.Command.ID != r.Command.String() {
					t.Fatal("lost original case binding", j)
				}
				if calls == 1 {
					return CheckoutObservation{}, context.DeadlineExceeded
				}
				return CheckoutObservation{Command: j.Work.Command.ID, Order: order, Version: 3, Native: &ledger.Native{Stock: ledger.Deducted, Woo: ledger.Paid, PaidMarker: true}}, nil
			}
			for _, want := range []string{"uncertain", "completed"} {
				if err := projectResolution(ctx, db, native, store, r.Command); err != nil {
					t.Fatal(err)
				}
				result, err = ClaimResolution(ctx, db, r)
				if err != nil || result.State != want {
					t.Fatal(result, err)
				}
			}
			var ok bool
			if err := db.QueryRow(ctx, `SELECT a.eligibility='eligible' AND a.funds='captured' AND a.order_version=3 AND c.actor_id=$1 AND c.reason=$2 AND c.original_receipt=$3 AND c.woo_receipt IS NOT NULL FROM commerce.checkout_attempts a JOIN commerce.checkout_commands c USING(checkout_id,quote_revision,attempt_id) WHERE c.command_id=$4`, r.Actor, r.Reason, r.Receipt, r.Command).Scan(&ok); err != nil || !ok {
				t.Fatal(ok, err)
			}
		})
	}
}
