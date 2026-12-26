package sessions

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
)

var visitNonce = regexp.MustCompile(`^([0-9a-f]{32}|[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})$`)

// CheckoutVisit resolves the current visit using the same rules as its start
// beacon. Only the digest and sanitized dimensions leave this function.
func CheckoutVisit(r *http.Request, agent, country string, now time.Time) (sqlc.SaveCheckoutVisitParams, bool) {
	var empty sqlc.SaveCheckoutVisitParams
	cookies := r.CookiesNamed("merqa_attribution")
	if len(cookies) != 1 || len(cookies[0].Value) > 3800 || isBot(agent) {
		return empty, false
	}
	raw, err := url.PathUnescape(cookies[0].Value)
	var envelope struct {
		Version int             `json:"v"`
		Current json.RawMessage `json:"cur"`
	}
	if err != nil || json.Unmarshal([]byte(raw), &envelope) != nil || envelope.Version != 1 {
		return empty, false
	}
	var cur struct {
		Start int64  `json:"s"`
		Nonce string `json:"n"`
		Visit Visit  `json:"d"`
	}
	dec := json.NewDecoder(bytes.NewReader(envelope.Current))
	dec.DisallowUnknownFields()
	if dec.Decode(&cur) != nil || cur.Start <= 0 || cur.Start > now.UnixMilli() || cur.Start < now.Add(-30*24*time.Hour).UnixMilli() {
		return empty, false
	}
	d, ok := cur.Visit.Dimensions(agent, country)
	if !ok {
		return empty, false
	}
	var identity string
	if cur.Nonce == "" {
		// Older browsers stored a visit without a nonce.
		key, _ := json.Marshal([]any{cur.Start, d})
		identity = string(key)
	} else if visitNonce.MatchString(cur.Nonce) {
		identity = strings.ReplaceAll(cur.Nonce, "-", "")
	} else {
		return empty, false
	}
	digest := sha256.Sum256([]byte(identity))
	return sqlc.SaveCheckoutVisitParams{SessionHash: digest[:], StartedAt: time.UnixMilli(cur.Start), Channel: d.Channel, Source: d.Source, Landing: d.Landing, Device: d.Device, Country: d.Country}, true
}
