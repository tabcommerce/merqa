package paymentledger

import (
	"context"
	"time"

	"tabcommerce.io/api/internal/modules/paymentledger/internal/ledgerdb"
	"tabcommerce.io/platform/wake"
)

// RegisterServicing resumes confirmed and uncertain work even after the shopper leaves.
func (d CheckoutDriver) RegisterServicing(s *wake.Scheduler) error {
	d.servicing = true
	q := ledgerdb.New(d.DB)
	if err := s.Register("purchase_escalations", func(ctx context.Context) (time.Time, error) {
		if err := q.EscalatePurchasePayments(ctx); err != nil {
			return time.Time{}, err
		}
		return wake.DueTime(q.NextPurchaseEscalation(ctx))
	}); err != nil {
		return err
	}
	var cursor ledgerdb.DueCheckoutServiceParams
	return s.Register("checkout_service", func(ctx context.Context) (time.Time, error) {
		rows, err := q.DueCheckoutService(ctx, cursor)
		if err != nil {
			return time.Time{}, err
		}
		for _, r := range rows {
			cursor = ledgerdb.DueCheckoutServiceParams{AfterCheckout: r.CheckoutID, AfterRevision: r.QuoteRevision, AfterAttempt: r.AttemptID}
			turn := d
			turn.serviceVersion = r.Version
			_, _ = turn.Step(ctx, CheckoutKey{r.Identity, r.CheckoutID, r.QuoteRevision, r.AttemptID})
		}
		if len(rows) > 0 {
			return time.Now().Add(5 * time.Second), nil
		}
		cursor = ledgerdb.DueCheckoutServiceParams{}
		return wake.DueTime(q.NextCheckoutServiceDeadline(ctx))
	})
}
