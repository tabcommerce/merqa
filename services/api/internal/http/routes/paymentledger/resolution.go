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
	domain "tabcommerce.io/domain/payments"
	platformhttp "tabcommerce.io/platform/http"
)

type CheckoutResolutionInput struct {
	Command       uuid.UUID `json:"command_id" format:"uuid"`
	Version       int64     `json:"expected_version" minimum:"1"`
	NativeVersion int64     `json:"expected_woo_version" minimum:"1"`
	Holds         []string  `json:"expected_holds" minItems:"1" maxItems:"4" uniqueItems:"true" doc:"Complete native hold set observed for the original receipt."`
	Reason        string    `json:"reason" minLength:"1" maxLength:"500"`
}
type resolutionInput struct {
	Receipt uuid.UUID `path:"receipt_id" format:"uuid"`
	Body    CheckoutResolutionInput
}
type resolutionOutput struct {
	Body platformhttp.Envelope[ledger.ResolutionResult]
}

func registerResolution(api huma.API, client *ledger.AdminClient, op domain.Operation, id, path, summary string) {
	huma.Register(api, huma.Operation{OperationID: id, Method: "POST", Path: "/api/v1/payment-receipts/{receipt_id}/" + path, Summary: summary, Description: "Requires orders.write. Submit the full observed hold set and both original versions. Retry using the same command ID to retrieve its journal state.", Tags: []string{"orders"}, Errors: []int{401, 403, 409, 422, 503}, MaxBodyBytes: 8192}, func(ctx context.Context, in *resolutionInput) (*resolutionOutput, error) {
		if err := identity.Permit(ctx, "orders.write"); err != nil {
			return nil, err
		}
		actor, err := identity.Actor(ctx)
		if err != nil {
			return nil, err
		}
		b := in.Body
		out, err := client.Resolution(ctx, ledger.ResolutionRequest{Actor: actor.UserID, Store: actor.StoreID, Command: b.Command, Receipt: in.Receipt, Operation: op, ExpectedVersion: b.Version, NativeVersion: b.NativeVersion, Holds: b.Holds, Reason: b.Reason})
		if errors.Is(err, ledger.ErrCheckoutConflict) {
			return nil, huma.Error409Conflict("the capture, holds, command or expected versions changed")
		}
		if err != nil {
			return nil, huma.Error503ServiceUnavailable("checkout resolution unavailable")
		}
		return &resolutionOutput{Body: platformhttp.Data(out)}, nil
	})
}
func ResolutionIntent(db *pgxpool.Pool, key ed25519.PublicKey) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Signature ")
		sig, err := base64.RawURLEncoding.Strict().DecodeString(token)
		if !ok || err != nil || len(sig) != ed25519.SignatureSize {
			w.WriteHeader(403)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 8192))
		if err != nil || r.URL.RawQuery != "" {
			w.WriteHeader(400)
			return
		}
		out, err := ledger.ClaimSignedResolution(r.Context(), db, key, sig, body)
		switch {
		case errors.Is(err, ledger.ErrAdminDenied):
			w.WriteHeader(403)
		case errors.Is(err, ledger.ErrCheckoutConflict):
			w.WriteHeader(409)
		case err != nil:
			w.WriteHeader(503)
		default:
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(out)
		}
	}
}
