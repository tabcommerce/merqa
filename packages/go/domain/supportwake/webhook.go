package supportwake

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"tabcommerce.io/platform/publichttp"
)

type target struct {
	Kind, URL, Secret string
}

func (d target) signingKey() []byte {
	encoded, ok := strings.CutPrefix(d.Secret, "whsec_")
	if !ok || strings.ContainsAny(encoded, "\r\n") {
		return nil
	}
	key, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil || len(key) < 24 || len(key) > 64 {
		return nil
	}
	return key
}

func (d target) valid() bool {
	if !utf8.ValidString(d.URL) || publichttp.ValidateURL(d.URL) != nil || len(d.Secret) == 0 || len(d.Secret) > 2048 {
		return false
	}
	switch d.Kind {
	case Grok:
		for _, c := range d.Secret {
			if c < 33 || c > 126 {
				return false
			}
		}
		return true
	case Dot:
		return d.signingKey() != nil
	default:
		return false
	}
}

func accepted(kind string, status int) bool {
	return kind == Grok && status == http.StatusOK || kind == Dot && status >= 200 && status < 300
}

func (s *Service) verify(ctx context.Context, id uuid.UUID, dst target) bool {
	challenge := uuid.NewString()
	body, _ := json.Marshal(map[string]string{"type": "verification", "challenge": challenge})
	resp := s.post(ctx, id, dst, uuid.New(), body)
	if resp == nil {
		return false
	}
	defer resp.Body.Close()
	if !accepted(Dot, resp.StatusCode) {
		return false
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4097))
	var echo struct {
		Challenge string `json:"challenge"`
	}
	return err == nil && len(raw) <= 4096 && json.Unmarshal(raw, &echo) == nil && subtle.ConstantTimeCompare([]byte(echo.Challenge), []byte(challenge)) == 1
}

func (s *Service) deliver(ctx context.Context, id uuid.UUID, dst target, eventID uuid.UUID, at time.Time) int {
	body, _ := json.Marshal(map[string]any{
		"eventId": eventID, "name": EventName, "timestamp": at.UTC().Format(time.RFC3339Nano),
		"data": map[string]string{"queue": EventName}, "cursor": nil,
	})
	resp := s.post(ctx, id, dst, eventID, body)
	if resp == nil {
		return 0
	}
	resp.Body.Close()
	return resp.StatusCode
}

// Return only a status or a bounded challenge echo to the caller. Transport
// errors can include the private callback URL, so never log or propagate them.
func (s *Service) post(ctx context.Context, id uuid.UUID, dst target, eventID uuid.UUID, body []byte) *http.Response {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, dst.URL, bytes.NewReader(body))
	if err != nil {
		return nil
	}
	req.Header.Set("Content-Type", "application/json")
	switch dst.Kind {
	case Grok:
		req.Header.Set("Authorization", "Bearer "+dst.Secret)
	case Dot:
		stamp := strconv.FormatInt(time.Now().Unix(), 10)
		mac := hmac.New(sha256.New, dst.signingKey())
		mac.Write([]byte(eventID.String() + "." + stamp + "."))
		mac.Write(body)
		req.Header.Set("X-MCP-Subscription-Id", id.String())
		req.Header.Set("webhook-id", eventID.String())
		req.Header.Set("webhook-timestamp", stamp)
		req.Header.Set("webhook-signature", "v1,"+base64.StdEncoding.EncodeToString(mac.Sum(nil)))
	default:
		return nil
	}
	resp, err := s.http.Do(req)
	if err != nil {
		return nil
	}
	return resp
}
