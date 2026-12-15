package paymentledger

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	ledger "tabcommerce.io/api/internal/modules/paymentledger"
	"tabcommerce.io/platform/payments"
)

// Jobs learns a provider's wait from the reply, and nothing else about the outcome.
func TestRecheckReplyRelaysOnlyTheProvidersWait(t *testing.T) {
	for _, c := range []struct {
		err    error
		status int
		wait   string
	}{
		{nil, http.StatusNoContent, ""},
		{ledger.ErrWakeDenied, http.StatusForbidden, ""},
		{payments.ErrUnknown, http.StatusServiceUnavailable, ""},
		{payments.ErrRefused, http.StatusServiceUnavailable, ""},
		{payments.Deferred{}, http.StatusServiceUnavailable, ""},
		{payments.Deferred{After: 90 * time.Second}, http.StatusServiceUnavailable, "90"},
		{fmt.Errorf("dispatch: %w", payments.Deferred{After: 1500 * time.Millisecond}), http.StatusServiceUnavailable, "2"},
	} {
		w := httptest.NewRecorder()
		writeRecheckResult(w, c.err)
		if w.Code != c.status || w.Header().Get("Retry-After") != c.wait || w.Body.Len() != 0 {
			t.Fatalf("%v: %d Retry-After=%q body=%q, want %d %q", c.err, w.Code, w.Header().Get("Retry-After"), w.Body, c.status, c.wait)
		}
	}
}
