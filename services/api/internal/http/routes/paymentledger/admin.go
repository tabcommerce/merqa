package paymentledger

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/api/internal/http/identity"
	ledger "tabcommerce.io/api/internal/modules/paymentledger"
	platformhttp "tabcommerce.io/platform/http"
)

type PaymentRefundInput struct {
	Command           uuid.UUID                    `json:"command_id" format:"uuid"`
	Kind              string                       `json:"kind" enum:"online,external"`
	Currency          string                       `json:"currency" pattern:"^[A-Z]{3}$"`
	Lines             map[string]ledger.Allocation `json:"lines" minProperties:"1" maxProperties:"256"`
	ExternalReference string                       `json:"external_reference,omitempty" minLength:"1" maxLength:"255"`
}

type refundInput struct {
	Receipt uuid.UUID `path:"receipt_id" format:"uuid"`
	Body    PaymentRefundInput
}
type refundOutput struct {
	Body platformhttp.Envelope[ledger.RefundBalance]
}

// RegisterAdmin runs only on the merchant API; RefundIntent runs only on the payments listener.
func RegisterAdmin(api huma.API, client *ledger.AdminClient) {
	registerResolution(api, client, "replenish", "replenishPaymentStock", "replenish", "Replenish a captured order with a stock shortfall")
	registerResolution(api, client, "approve_discrepancy", "approvePaymentDiscrepancy", "approve-discrepancy", "Approve a reconciled native order discrepancy")
	huma.Register(api, huma.Operation{OperationID: "claimPaymentRefund", Method: "POST", Path: "/api/v1/payment-receipts/{receipt_id}/refunds", Summary: "Request a refund against a captured payment", Description: "Requires orders.refund. For a paid order with stock_shortfall or shipping_blocked, explicitly choose kind online to request funds movement or external to record a refund already issued with its external_reference. Use the same command UUID on retry. An external record never contacts a provider. The response is the saved intent, not proof of Woo projection.", Tags: []string{"orders"}, Errors: []int{401, 403, 409, 422, 503}, MaxBodyBytes: 128 << 10}, func(ctx context.Context, in *refundInput) (*refundOutput, error) {
		if err := identity.Permit(ctx, "orders.refund"); err != nil {
			return nil, err
		}
		actor, err := identity.Actor(ctx)
		if err != nil {
			return nil, err
		}
		b := in.Body
		if (b.Kind == "external") != (strings.TrimSpace(b.ExternalReference) != "") || b.ExternalReference != strings.TrimSpace(b.ExternalReference) {
			return nil, huma.Error422UnprocessableEntity("only an external refund requires an external reference")
		}
		v, err := client.Refund(ctx, ledger.RefundRequest{Store: actor.StoreID, Actor: actor.UserID, Receipt: in.Receipt, Command: b.Command, Currency: b.Currency, Lines: b.Lines, ExternalReference: b.ExternalReference})
		if errors.Is(err, ledger.ErrRefundConflict) {
			return nil, huma.Error409Conflict("refund conflicts with the receipt or command")
		}
		if err != nil {
			return nil, huma.Error503ServiceUnavailable("payment receipt unavailable; retry the same command")
		}
		return &refundOutput{Body: platformhttp.Data(v)}, nil
	})
}

func RefundIntent(db *pgxpool.Pool, public ed25519.PublicKey) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Signature ")
		sig, err := base64.RawURLEncoding.Strict().DecodeString(token)
		if !ok || err != nil || len(sig) != ed25519.SignatureSize {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 256<<10))
		if err != nil || r.URL.RawQuery != "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		v, err := ledger.ClaimSignedRefund(r.Context(), db, public, sig, body)
		switch {
		case errors.Is(err, ledger.ErrAdminDenied):
			w.WriteHeader(http.StatusForbidden)
		case errors.Is(err, ledger.ErrRefundConflict):
			w.WriteHeader(http.StatusConflict)
		case err != nil:
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(v)
		}
	}
}
