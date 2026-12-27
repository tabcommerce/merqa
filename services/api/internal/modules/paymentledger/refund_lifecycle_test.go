package paymentledger

import (
	"context"
	"testing"

	"github.com/google/uuid"
	p "tabcommerce.io/platform/payments"
)

type refundAccount struct {
	merchant       p.Merchant
	payment, order string
	balance        int64
	posted         map[string]p.RefundObservation
}

func (f *refundAccount) Refund(_ context.Context, a p.Attempt, c p.RefundClaim, start p.StartRefund) (string, error) {
	if a.Merchant != f.merchant || c.Payment != f.payment || c.Order != f.order || f.balance != a.Amount.Minor-c.PriorRefunded || c.Amount.Minor > f.balance {
		return "", p.ErrMismatch
	}
	if err := start(); err != nil {
		return "", err
	}
	ref := "refund_" + c.Command
	f.balance -= c.Amount.Minor
	f.posted[c.Command] = p.RefundObservation{Reference: ref, State: p.RefundSucceeded, Amount: c.Amount}
	return ref, nil
}
func (f *refundAccount) LookupRefund(_ context.Context, _ p.Attempt, c p.RefundClaim, ref string) (p.RefundObservation, error) {
	ob, ok := f.posted[c.Command]
	if !ok || ob.Reference != ref {
		return p.RefundObservation{}, p.ErrMismatch
	}
	return ob, nil
}
func (*refundAccount) RecoverRefund(context.Context, p.Attempt, p.RefundClaim) (p.RefundObservation, error) {
	return p.RefundObservation{}, p.ErrUnknown
}

func TestProviderPartialAndFullRefundReplay(t *testing.T) {
	for _, name := range []string{"stripe", "paypal"} {
		t.Run(name, func(t *testing.T) {
			db, r := captureFixture(t)
			ctx := t.Context()
			account := &refundAccount{merchant: p.Merchant{Store: r.Store.String(), Provider: name, Mode: "test", Account: "merchant", Generation: 1, Source: "native"}, payment: "pi_1", balance: 1088, posted: map[string]p.RefundObservation{}}
			if name == "paypal" {
				account.payment, account.order = "CAP1", "ORDER1"
			}
			if _, err := db.Exec(ctx, `UPDATE commerce.payment_captures SET provider=$2,source='native',merchant='merchant',payment_reference=$3,provider_order=NULLIF($4,''),order_version=1,currency_scale=2 WHERE id=$1`, r.Receipt, name, account.payment, account.order); err != nil {
				t.Fatal(err)
			}
			seedDispatchGrant(t, db, r)
			resolve := func(context.Context, p.Merchant) (RefundProvider, error) { return account, nil }
			for i, net := range []int64{600, 400} {
				r.Command = uuid.New()
				r.Lines = map[string]Allocation{"42": {Quantity: 1, Net: net, Taxes: map[int64]int64{7: 35, 9: 9}}}
				if _, err := ClaimRefund(ctx, db, r); err != nil {
					t.Fatal(err)
				}
				for range 2 {
					if err := DispatchRefund(ctx, db, r.Store, r.Receipt, r.Command, resolve); err != nil {
						t.Fatal(err)
					}
					if err := ProjectRefund(ctx, db, r.Receipt, r.Command, account.posted[r.Command.String()].Reference, 51, int64(90+i)); err != nil {
						t.Fatal(err)
					}
				}
				if i == 0 && account.balance != 444 {
					t.Fatalf("after partial refund: %d", account.balance)
				}
			}
			if len(account.posted) != 2 || account.balance != 0 {
				t.Fatalf("refunds %d provider balance %d", len(account.posted), account.balance)
			}
			var total int
			if err := db.QueryRow(ctx, `SELECT sum(amount_minor) FROM commerce.payment_refunds WHERE receipt_id=$1 AND state='projected'`, r.Receipt).Scan(&total); err != nil || total != 1088 {
				t.Fatalf("projected total %d: %v", total, err)
			}
		})
	}
}
