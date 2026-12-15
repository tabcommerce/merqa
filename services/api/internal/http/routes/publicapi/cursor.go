package publicapi

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"time"

	platformhttp "tabcommerce.io/platform/http"
)

// Page cursors live for one server lifetime. Durable order checkpoints are
// timestamps and never depend on this key. Bind positions to the authorized
// principal and the full query without putting any customer data in a URL.
type position struct {
	ID               int64
	Updated, Through time.Time
}

func (h *Handler) cursorMAC(ctx context.Context, query string, body []byte) []byte {
	mac := hmac.New(sha256.New, h.cursorKey[:])
	a := admission(ctx)
	mac.Write(a.StoreID[:])
	mac.Write(a.ID[:])
	mac.Write([]byte(query))
	mac.Write([]byte{0})
	mac.Write(body)
	return mac.Sum(nil)
}
func (h *Handler) encodePosition(ctx context.Context, query string, p position) string {
	body, _ := json.Marshal(p)
	return base64.RawURLEncoding.EncodeToString(append(body, h.cursorMAC(ctx, query, body)...))
}

func (h *Handler) decodePosition(ctx context.Context, query, cursor string) (position, error) {
	var p position
	if cursor == "" {
		return p, nil
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(cursor)
	if err == nil && len(raw) > sha256.Size && base64.RawURLEncoding.EncodeToString(raw) == cursor {
		n := len(raw) - sha256.Size
		if hmac.Equal(raw[n:], h.cursorMAC(ctx, query, raw[:n])) && json.Unmarshal(raw[:n], &p) == nil {
			return p, nil
		}
	}
	return p, platformhttp.NewHumaError(422, "invalid_request", "Invalid cursor for this query.")
}
