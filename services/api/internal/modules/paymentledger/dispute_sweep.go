package paymentledger

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/modules/paymentledger/internal/ledgerdb"
	"tabcommerce.io/platform/payments"
	"tabcommerce.io/platform/wake"
)

// disputeSweepProviders each get their own worker and budget: a provider
// that is slow or down delays only its own receipts.
var disputeSweepProviders = []string{"stripe", "mollie", "paypal"}

// RegisterDisputeSweep gives each provider an independent lookup budget.
func RegisterDisputeSweep(s *wake.Scheduler, db *pgxpool.Pool, resolve RefundResolver, logger *slog.Logger) error {
	q := ledgerdb.New(db)
	for _, provider := range disputeSweepProviders {
		if err := s.Register("disputes_"+provider, func(ctx context.Context) (time.Time, error) {
			return nextDisputeSweep(ctx, q, provider, resolve, logger)
		}); err != nil {
			return err
		}
	}
	return nil
}

func nextDisputeSweep(ctx context.Context, q *ledgerdb.Queries, provider string, resolve RefundResolver, logger *slog.Logger) (time.Time, error) {
	exhausted, err := sweepProvider(ctx, q, provider, resolve, logger)
	if err != nil {
		return time.Time{}, err
	}
	if exhausted {
		return time.Now().Add(15 * time.Second), nil
	}
	return wake.DueTime(q.NextDisputeDeadline(ctx, provider))
}

func sweepProvider(ctx context.Context, q *ledgerdb.Queries, provider string, resolve RefundResolver, logger *slog.Logger) (bool, error) {
	for range 16 {
		claimed, err := disputeSweepTurn(ctx, q, provider, resolve)
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		if err != nil && !errors.Is(err, payments.ErrUnknown) {
			logger.WarnContext(ctx, "dispute sweep could not complete a lookup", "provider", provider)
		}
		if !claimed {
			return false, err
		}
	}
	return true, nil
}

func disputeSweepTurn(ctx context.Context, q *ledgerdb.Queries, provider string, resolve RefundResolver) (bool, error) {
	claim, cancel := context.WithTimeout(ctx, 5*time.Second)
	r, err := q.ClaimDisputeSweep(claim, provider)
	cancel()
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}

	// The claim commits before credential resolution and provider I/O.
	m := payments.Merchant{Store: r.Identity.String(), Source: r.Source, Provider: r.Provider, Mode: r.Mode, Account: r.Merchant, Generation: r.ConnectionGeneration}
	a := payments.Attempt{Merchant: m, Checkout: r.CheckoutID, Revision: r.QuoteRevision, Number: r.AttemptID, Amount: payments.Money{Minor: r.CapturedMinor, Currency: r.Currency}}
	lookup, cancel := context.WithTimeout(ctx, 30*time.Second)
	rows, err := lookupOriginalDisputes(lookup, resolve, a, r.ProviderOrder, r.PaymentReference)
	err = disputeLookupError(lookup, err)
	cancel()
	if err != nil {
		return true, err
	}
	write, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return true, recordDisputes(write, q, ledgerdb.RecordCaptureDisputesParams{ID: r.ID, Revision: r.DisputeRevision, ObservationSeq: r.DisputeObservationSeq}, rows)
}

func lookupOriginalDisputes(ctx context.Context, resolve RefundResolver, a payments.Attempt, order, payment string) (map[string]payments.DisputeState, error) {
	client, err := resolve(ctx, a.Merchant)
	if err != nil {
		return nil, err
	}
	if a.Provider == "paypal" {
		p, ok := client.(interface {
			LookupDisputes(context.Context, payments.Attempt, string, string) (map[string]payments.DisputeState, error)
		})
		if !ok || order == "" {
			return nil, payments.ErrInvalid
		}
		return p.LookupDisputes(ctx, a, order, payment)
	}
	p, ok := client.(interface {
		LookupDisputes(context.Context, payments.Attempt, string) (map[string]payments.DisputeState, error)
	})
	if !ok || (a.Provider != "stripe" && a.Provider != "mollie") || order != "" {
		return nil, payments.ErrInvalid
	}
	return p.LookupDisputes(ctx, a, payment)
}
