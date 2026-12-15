package paymentledger

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/netip"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/api/internal/modules/paymentledger/internal/ledgerdb"
	checkoutwire "tabcommerce.io/domain/commerce/pricing/checkout"
)

// The permit binds this exact body and one random nonce to the current native
// command lease. Jobs consumes it before reading or writing a native order receipt.
func NativeCheckoutRelay(db *pgxpool.Pool, address netip.AddrPort) CheckoutAuthority {
	client := http.Client{Transport: &http.Transport{}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return func(ctx context.Context, j CheckoutDispatch) (CheckoutObservation, error) {
		if db == nil || !address.Addr().IsLoopback() || address.Port() == 0 {
			return CheckoutObservation{}, ErrCheckoutConflict
		}
		p, err := NativeCheckoutCommand(j)
		if err != nil {
			return CheckoutObservation{}, err
		}
		body, err := json.Marshal(p)
		if err != nil {
			return CheckoutObservation{}, err
		}
		id, err := uuid.Parse(p.Command)
		if err != nil {
			return CheckoutObservation{}, err
		}
		nonce := uuid.NewString()
		digest := checkoutwire.CheckoutRelayDigest(nonce, body)
		err = single(ledgerdb.New(db).PermitNativeCheckout(ctx, ledgerdb.PermitNativeCheckoutParams{CommandID: id, LeaseID: pgtype.UUID{Bytes: j.Lease, Valid: true}, Permit: digest[:]}))
		if err != nil {
			return CheckoutObservation{}, err
		}
		r, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+address.String()+checkoutwire.CheckoutRelayPath, bytes.NewReader(body))
		if err != nil {
			return CheckoutObservation{}, err
		}
		r.GetBody = nil
		r.Header.Set("Authorization", "Bearer "+nonce)
		r.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(r)
		if err != nil {
			return CheckoutObservation{}, err
		}
		defer resp.Body.Close()
		var witness checkoutwire.CheckoutWitness
		d := json.NewDecoder(io.LimitReader(resp.Body, 512<<10))
		if resp.StatusCode != http.StatusOK || d.Decode(&witness) != nil || d.Decode(&struct{}{}) != io.EOF || witness.Checkout != p.Checkout || witness.Command != p.Command || witness.Attempt != p.Attempt || witness.Revision != p.Revision {
			return CheckoutObservation{}, ErrCheckoutConflict
		}
		return NativeCheckoutObservation(witness)
	}
}
