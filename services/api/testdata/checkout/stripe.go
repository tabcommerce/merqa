package checkout

import (
	"context"
	"crypto/ed25519"
	"net/http"
	"net/netip"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/api/internal/modules/paymentledger"
	"tabcommerce.io/platform/payments"
	"tabcommerce.io/platform/sealedbox"
)

// IsolatedStripe seals an original test-mode enrollment. Each financial command
// reopens its own grant and uses the real adapter against the gate's loopback peer.
func IsolatedStripe(t *testing.T, db, restricted *pgxpool.Pool, verifier ed25519.PublicKey, jobs netip.AddrPort, m payments.Merchant, transport http.RoundTripper) http.Handler {
	t.Helper()
	if m.Provider != "stripe" || m.Mode != "test" || m.Generation < 1 || transport == nil {
		t.Fatal("isolated Stripe test grant required")
	}
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(t.Context(), `INSERT INTO commerce.payment_grants(provider,mode,generation,source,merchant,enrollment_pending) VALUES($1,$2,$3,$4,$5,true)`, m.Provider, m.Mode, m.Generation, m.Source, m.Account)
	if err != nil {
		t.Fatal(err)
	}
	grants := paymentledger.Grants{DB: restricted, Key: key}
	if err = grants.Save(t.Context(), isolatedGrant(m), time.Time{}); err != nil {
		t.Fatal(err)
	}
	tag, err := db.Exec(t.Context(), `UPDATE commerce.payment_grants SET checkout_selection='selected',checkout_publishable_key='pk_test_isolated' WHERE provider=$1 AND mode=$2 AND generation=$3 AND source=$4 AND merchant=$5 AND sealed IS NOT NULL`, m.Provider, m.Mode, m.Generation, m.Source, m.Account)
	if err != nil || tag.RowsAffected() != 1 {
		t.Fatal("activate isolated grant", err)
	}
	return paymentsHandler(restricted, verifier, jobs, func(ctx context.Context, want payments.Merchant) (paymentledger.CheckoutProvider, error) {
		grant, err := grants.Load(ctx, want)
		if err != nil || grant.Merchant != m || grant != isolatedGrant(m) {
			return nil, payments.ErrUnauthorized
		}
		return isolatedAdapter(ctx, grant, transport)
	})
}
