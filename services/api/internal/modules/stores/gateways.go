package stores

import (
	"context"
	"time"

	"github.com/google/uuid"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

// Gateway readiness: whether checkout can take payments, read from the payment accounts the store bound
// (commerce.payment_grant_status).

// Gateway is one bound payment account: a provider in live or test mode.
type Gateway struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Enabled   bool   `json:"enabled"`
	Supported bool   `json:"supported" doc:"Merqa checkout can take payments with it"`
}

type GatewayReadiness struct {
	ScannedAt   time.Time `json:"scanned_at"`
	Stale       bool      `json:"stale" doc:"Always false: the store's payment accounts are read when asked"`
	Ready       bool      `json:"ready" doc:"An enabled gateway is supported by Merqa checkout"`
	WooPayments bool      `json:"woopayments" doc:"Always false: a store binds its own payment accounts"`
	Gateways    []Gateway `json:"gateways"`
}

var gatewayTitles = map[string]string{"stripe": "Stripe", "paypal": "PayPal", "mollie": "Mollie"}

// Gateways is the store's checkout readiness now: one gateway per bound payment account, enabled while
// selected for checkout. A store that bound none has no gateways and is not ready.
func (s *Service) Gateways(ctx context.Context, store uuid.UUID) (GatewayReadiness, error) {
	rows, err := sqlc.New(s.deps.DB).StorePaymentGateways(ctx)
	if err != nil {
		return GatewayReadiness{}, err
	}
	out := GatewayReadiness{ScannedAt: time.Now().UTC(), Gateways: make([]Gateway, 0, len(rows))}
	for _, row := range rows {
		g := Gateway{ID: row.Provider, Title: gatewayTitles[row.Provider], Enabled: row.Enabled, Supported: true}
		if g.Title == "" {
			g.Title = row.Provider
		}
		if !row.Live {
			g.ID, g.Title = g.ID+"_test", g.Title+" (test mode)"
		}
		out.Ready = out.Ready || g.Enabled
		out.Gateways = append(out.Gateways, g)
	}
	return out, nil
}
