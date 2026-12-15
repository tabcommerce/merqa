// Package paymentledger serves internal commands on the payments listener, never the public Admin API.
package paymentledger

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	ledger "tabcommerce.io/api/internal/modules/paymentledger"
	checkoutwire "tabcommerce.io/domain/commerce/pricing/checkout"
	"tabcommerce.io/platform/payments"
)

func RefundRecheck(db *pgxpool.Pool, resolve func(context.Context, payments.Merchant) (ledger.RefundProvider, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		wake, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || len(wake) != 36 || uuid.Validate(wake) != nil {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		var ref struct {
			Store         uuid.UUID                   `json:"store_id"`
			Event         uuid.UUID                   `json:"event_id"`
			Digest        string                      `json:"digest"`
			Projection    *checkoutwire.RefundWitness `json:"projection"`
			Hold          *checkoutwire.HoldWitness   `json:"hold"`
			AuthorizeHold bool                        `json:"authorize_hold_write"`
		}
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512))
		d.DisallowUnknownFields()
		if r.URL.RawQuery != "" || d.Decode(&ref) != nil || d.Decode(&struct{}{}) != io.EOF || ref.Store == uuid.Nil || ref.Event == uuid.Nil || len(ref.Digest) != 64 || (ref.Hold != nil && ref.Projection != nil) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var err error
		if ref.AuthorizeHold {
			if ref.Hold != nil || ref.Projection != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			var permit checkoutwire.HoldPermit
			permit, err = ledger.AuthorizeHoldWrite(r.Context(), db, ref.Store, ref.Event, ref.Digest, wake)
			if err == nil {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(permit)
				return
			}
		} else if ref.Hold == nil {
			err = ledger.RecheckRefund(r.Context(), db, ref.Store, ref.Event, ref.Digest, wake, ref.Projection, resolve)
		}
		if !ref.AuthorizeHold && (ref.Hold != nil || (ref.Projection == nil && errors.Is(err, ledger.ErrWakeDenied))) {
			err = ledger.RecheckHold(r.Context(), db, ref.Store, ref.Event, ref.Digest, wake, ref.Hold)
		}
		writeRecheckResult(w, err)
	}
}

// writeRecheckResult answers Jobs: done, not this wake, or not yet. A provider's
// rate limit names the earliest next send, and Jobs waits at least that long.
func writeRecheckResult(w http.ResponseWriter, err error) {
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, ledger.ErrWakeDenied):
		w.WriteHeader(http.StatusForbidden)
	default:
		if wait := (payments.Deferred{}); errors.As(err, &wait) && wait.After > 0 {
			w.Header().Set("Retry-After", strconv.FormatInt(int64((wait.After+time.Second-1)/time.Second), 10))
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}
}
