package paymentledger

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/api/testdata/checkoutgrant"
	"tabcommerce.io/api/testdata/nativeorder"
	checkoutwire "tabcommerce.io/domain/commerce/pricing/checkout"
	ledger "tabcommerce.io/domain/payments"
	provider "tabcommerce.io/platform/payments"
	"tabcommerce.io/platform/pgtest"
)

var errNativeReplyLost = errors.New("native reply lost")

// placedAttempt begins the first payment attempt for a freshly placed native
// order of 7.99 USD whose quote expires after the given time.
func placedAttempt(t *testing.T, db *pgxpool.Pool, expires time.Duration) (CheckoutKey, int64) {
	t.Helper()
	store := pgtest.Store(t, db)
	checkout, order := nativeorder.Place(t, db, store, "USD", "7.99")
	now := time.Now().UTC().Truncate(time.Microsecond)
	a := CheckoutIntent{Store: store, Checkout: checkout, Revision: 1, Attempt: 1, Source: "original", Generation: 1, Inventory: json.RawMessage(`{}`), Change: uuid.New(), Prepare: uuid.New(), AbandonAt: now.Add(time.Hour), Provider: "stripe", Mode: "test", Merchant: "acct_one", ConnectionGeneration: 1}
	checkoutgrant.Select(t, db, &a)
	a.Quote, _ = json.Marshal(FrozenCheckout{Quote: checkoutwire.PrepareQuote{PaymentMethod: "merqa_stripe", Items: []checkoutwire.PrepareItem{{Product: 17, Quantity: 1, Total: "7.99"}}, Currency: "USD", Totals: map[string]string{"total": "7.99"}}, Fingerprint: strings.Repeat("a", 64), TenderDigest: ledger.CheckoutTenderDigest("pm_test"), Minor: 799, Scale: 2, Issued: now, Expires: now.Add(expires)})
	if err := BeginCheckout(t.Context(), db, a); err != nil {
		t.Fatal(err)
	}
	return CheckoutKey{store, checkout, 1, 1}, order
}

// nativeOrderStandIn answers native commands as Jobs does for the order it was
// given: every write is applied once and witnessed, and a read-only lookup
// returns the witness kept for that command.
type nativeOrderStandIn struct {
	t        *testing.T
	order    int64
	version  int64
	renewDue bool                      // the first hold is already due for renewal
	lose     map[ledger.Operation]bool // the reply to this operation's write is lost once
	inside   func(CheckoutDispatch)    // runs while the driver waits for the answer
	writes   map[string]int            // writes per command ID
	ops      []ledger.Operation        // the operations written, in order
	kept     map[string]CheckoutObservation
}

func (n *nativeOrderStandIn) call(_ context.Context, j CheckoutDispatch) (CheckoutObservation, error) {
	if n.inside != nil {
		n.inside(j)
	}
	id := j.Work.Command.ID
	if j.Work.Action == ledger.WooState {
		witness, ok := n.kept[id]
		if !ok {
			return CheckoutObservation{}, provider.ErrUnknown
		}
		return witness, nil
	}
	if n.writes == nil {
		n.writes, n.kept = map[string]int{}, map[string]CheckoutObservation{}
	}
	n.writes[id]++
	n.ops = append(n.ops, j.Work.Action)
	if j.Work.Action != ledger.Prepare && j.NativeOrder != n.order {
		n.t.Errorf("%s for order %d, want %d", j.Work.Action, j.NativeOrder, n.order)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	state := ledger.Native{Stock: ledger.Reserved, Woo: ledger.Pending, RenewAt: now.Add(8 * time.Minute), Until: now.Add(10 * time.Minute)}
	switch j.Work.Action {
	case ledger.Prepare:
		n.version = 1
		if n.renewDue {
			state.RenewAt = now.Add(-time.Second)
		}
	case ledger.Renew:
		state.Renewed = true
	case ledger.SettlePaid:
		n.version++
		state = ledger.Native{Stock: ledger.Deducted, Woo: ledger.Paid, PaidMarker: true}
	case ledger.SettleFailed:
		n.version++
		state = ledger.Native{Stock: ledger.Released, Woo: ledger.WooFailed}
	case ledger.Release:
		n.version++
		state = ledger.Native{Stock: ledger.Released, Woo: ledger.WooCancelled}
	default:
		n.t.Errorf("unexpected native command %s", j.Work.Action)
		return CheckoutObservation{}, ErrCheckoutConflict
	}
	witness := CheckoutObservation{Command: id, Order: n.order, Version: n.version, LineIDs: checkoutwire.CheckoutLineIDs{Items: []int64{527}}, Native: &state}
	n.kept[id] = witness
	if n.lose[j.Work.Action] {
		delete(n.lose, j.Work.Action)
		return CheckoutObservation{}, errNativeReplyLost
	}
	return witness, nil
}

// Each native command reaches the order and its stock once, whatever happens to
// the reply, and the ledger keeps exactly one witness of it.
func TestEachCheckoutCommandWitnessesStockOnce(t *testing.T) {
	answer := func(state provider.State, funds ledger.ProviderOutcome) CheckoutAuthority {
		return func(_ context.Context, j CheckoutDispatch) (CheckoutObservation, error) {
			return CheckoutObservation{Command: j.Work.Command.ID, Funds: funds, Provider: &provider.Observation{Reference: "pi_" + j.Work.Command.ID, State: state, Amount: j.Payment.Amount}}, nil
		}
	}
	unreachable := func(context.Context, CheckoutDispatch) (CheckoutObservation, error) {
		t.Error("an abandoned attempt reached the provider")
		return CheckoutObservation{}, provider.ErrUnknown
	}
	for _, tc := range []struct {
		name     string
		expires  time.Duration
		renewDue bool
		lose     ledger.Operation
		provider CheckoutAuthority
		native   []ledger.Operation
		stock    []ledger.Stock
		funds    ledger.Funds
	}{
		{"paid", 10 * time.Minute, true, ledger.SettlePaid, answer(provider.Captured, ledger.PaymentCaptured), []ledger.Operation{ledger.Prepare, ledger.Renew, ledger.SettlePaid}, []ledger.Stock{ledger.Reserved, ledger.Deducted}, ledger.Captured},
		{"declined", 10 * time.Minute, false, ledger.SettleFailed, answer(provider.Failed, ledger.Declined), []ledger.Operation{ledger.Prepare, ledger.SettleFailed}, []ledger.Stock{ledger.Reserved, ledger.Released}, ledger.Failed},
		{"abandoned", 2 * time.Second, false, ledger.Release, unreachable, []ledger.Operation{ledger.Prepare, ledger.Release}, []ledger.Stock{ledger.Reserved, ledger.Released}, ledger.Cancelled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := pgtest.Pool(t)
			ctx := t.Context()
			key, order := placedAttempt(t, db, tc.expires)
			native := &nativeOrderStandIn{t: t, order: order, renewDue: tc.renewDue, lose: map[ledger.Operation]bool{tc.lose: true}}
			d := CheckoutDriver{DB: db, Admission: ledger.CheckoutAdmission{Request: uuid.New(), Source: [32]byte{1}}, AdmissionExpires: time.Now().Add(time.Minute), Native: native.call, Provider: tc.provider}
			var stock []ledger.Stock
			var axes ledger.Axes
			step := func() {
				t.Helper()
				var err error
				if axes, err = d.Step(ctx, key); err != nil && !errors.Is(err, errNativeReplyLost) {
					t.Fatal(err)
				}
				if axes.Stock != ledger.NoStock && (len(stock) == 0 || stock[len(stock)-1] != axes.Stock) {
					stock = append(stock, axes.Stock)
				}
			}
			step()
			if axes.Stock != ledger.Reserved {
				t.Fatalf("prepared order holds no stock: %+v", axes)
			}
			if tc.funds == ledger.Cancelled {
				// The shopper never pays: the quote runs out with the stock still held.
				for deadline := time.Now().Add(tc.expires + 10*time.Second); ; time.Sleep(50 * time.Millisecond) {
					var expired bool
					if err := db.QueryRow(ctx, `SELECT (frozen_quote->>'Expires')::timestamptz<=clock_timestamp() FROM commerce.checkout_attempts WHERE checkout_id=$1`, key.Checkout).Scan(&expired); err != nil {
						t.Fatal(err)
					}
					if expired {
						break
					}
					if time.Now().After(deadline) {
						t.Fatal("quote did not expire")
					}
				}
			}
			for range 8 {
				step()
			}
			if axes.Funds != tc.funds || !slices.Equal(stock, tc.stock) {
				t.Fatalf("funds %s, stock went %v, want %s and %v", axes.Funds, stock, tc.funds, tc.stock)
			}
			// The lost reply was recovered by reading the command, not by writing it again.
			if !slices.Equal(native.ops, tc.native) {
				t.Fatalf("native writes %v, want %v", native.ops, tc.native)
			}
			for id, n := range native.writes {
				if n != 1 {
					t.Fatalf("command %s written %d times", id, n)
				}
			}
			rows, err := db.Query(ctx, `SELECT operation,command_id::text,state='completed',coalesce(woo_receipt->>'Command',''),coalesce((woo_receipt->>'Order')::bigint,0),coalesce(woo_receipt#>>'{Native,Stock}','')
 FROM commerce.checkout_commands WHERE checkout_id=$1 AND (woo_receipt IS NOT NULL OR operation=ANY($2)) ORDER BY created_at,command_id`, key.Checkout, []string{"prepare", "renew", "settle_paid", "settle_failed", "release"})
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			var witnessed []ledger.Operation
			for rows.Next() {
				var op, id, receipt, held string
				var completed bool
				var at int64
				if err := rows.Scan(&op, &id, &completed, &receipt, &at, &held); err != nil {
					t.Fatal(err)
				}
				if !completed || receipt != id || at != order || native.writes[id] != 1 || held != string(native.kept[id].Native.Stock) {
					t.Fatalf("%s %s: completed=%t witness of %q at order %d stock %q", op, id, completed, receipt, at, held)
				}
				witnessed = append(witnessed, ledger.Operation(op))
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			slices.Sort(witnessed)
			want := slices.Clone(tc.native)
			slices.Sort(want)
			if !slices.Equal(witnessed, want) {
				t.Fatalf("witnessed commands %v, want one each of %v", witnessed, want)
			}
			var held string
			if err := db.QueryRow(ctx, `SELECT stock FROM commerce.checkout_attempts WHERE checkout_id=$1`, key.Checkout).Scan(&held); err != nil || held != string(tc.stock[len(tc.stock)-1]) {
				t.Fatalf("attempt stock %q: %v", held, err)
			}
		})
	}
}
