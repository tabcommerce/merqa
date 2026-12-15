package paymentledger

import (
	"context"
	"net/http"
	"strings"
)

// AdminWakePath tells the payment process that the Admin committed work for
// it. The request carries no command and no data: the payment process reads
// what to do from PostgreSQL, exactly as it would on its next safety probe.
// It is therefore unsigned; the listener is loopback only.
const AdminWakePath = "/internal/admin/wake"

// Wake is best effort. The work is already durable: a payment process that is
// restarting finds it on start.
func (c *AdminClient) Wake(ctx context.Context) error {
	if c == nil {
		return errAdminUnavailable
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(c.endpoint, AdminRefundPath)+AdminWakePath, nil)
	if err != nil {
		return errAdminUnavailable
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return errAdminUnavailable
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		return errAdminUnavailable
	}
	return nil
}

// WakeHandler runs notify once per request and never reads the body.
func WakeHandler(notify func()) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		notify()
		w.WriteHeader(http.StatusNoContent)
	})
}
