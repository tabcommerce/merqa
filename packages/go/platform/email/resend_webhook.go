package email

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Resend signs its webhooks the Svix way: the secret is "whsec_" and base64 key bytes, and
// svix-signature lists "v1,<base64 HMAC-SHA256>" values over "<svix-id>.<svix-timestamp>.<body>".
const resendSecretPrefix = "whsec_"

// ResendWebhookTolerance bounds the clock difference a signed delivery may carry, so a captured one
// cannot be replayed later.
const ResendWebhookTolerance = 5 * time.Minute

var (
	// ErrWebhookSecret: the signing secret is not a Resend (Svix) secret.
	ErrWebhookSecret = errors.New("enter the signing secret Resend shows for the webhook (it starts with whsec_)")
	// ErrWebhookSignature: the delivery is not signed with the store's secret, or not recently.
	ErrWebhookSignature = errors.New("webhook signature is invalid or expired")
)

// ValidResendWebhookSecret reports whether secret has the form Resend gives a webhook's signing secret.
func ValidResendWebhookSecret(secret string) error {
	_, err := resendWebhookKey(secret)
	return err
}

func resendWebhookKey(secret string) ([]byte, error) {
	encoded, ok := strings.CutPrefix(strings.TrimSpace(secret), resendSecretPrefix)
	if !ok {
		return nil, ErrWebhookSecret
	}
	key, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(key) < 16 || len(key) > 64 {
		return nil, ErrWebhookSecret
	}
	return key, nil
}

// VerifyResendWebhook checks a delivery's svix-id, svix-timestamp and svix-signature headers against the
// signing secret, within ResendWebhookTolerance of now.
func VerifyResendWebhook(secret string, h http.Header, body []byte, now time.Time) error {
	key, err := resendWebhookKey(secret)
	if err != nil {
		return err
	}
	id, stamp, signatures := h.Get("svix-id"), h.Get("svix-timestamp"), h.Get("svix-signature")
	if id == "" || len(id) > 200 || stamp == "" || signatures == "" || len(signatures) > 4096 {
		return ErrWebhookSignature
	}
	seconds, err := strconv.ParseInt(stamp, 10, 64)
	if err != nil {
		return ErrWebhookSignature
	}
	if skew := now.Sub(time.Unix(seconds, 0)); skew > ResendWebhookTolerance || skew < -ResendWebhookTolerance {
		return ErrWebhookSignature
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(id + "." + stamp + "."))
	mac.Write(body)
	want := mac.Sum(nil)
	for _, candidate := range strings.Fields(signatures) {
		version, value, ok := strings.Cut(candidate, ",")
		if !ok || version != "v1" {
			continue
		}
		got, err := base64.StdEncoding.DecodeString(value)
		if err == nil && hmac.Equal(got, want) {
			return nil
		}
	}
	return ErrWebhookSignature
}

// ResendFeedback is what a verified email.bounced or email.complained event reports.
type ResendFeedback struct {
	// Kind is "bounced" for a permanent (hard) bounce and "complained" for a spam complaint; empty
	// for every other event, including temporary bounces, which the provider retries on its own.
	Kind    string
	EmailID string
	To      []string
	// Detail is the provider's bounce classification, such as "Permanent/General".
	Detail string
}

// ParseResendFeedback reads a Resend webhook body. Events other than permanent bounces and complaints
// give an empty Kind and no error.
func ParseResendFeedback(body []byte) (ResendFeedback, error) {
	var event struct {
		Type string `json:"type"`
		Data struct {
			EmailID string          `json:"email_id"`
			To      json.RawMessage `json:"to"`
			Bounce  *struct {
				Type    string `json:"type"`
				SubType string `json:"subType"`
			} `json:"bounce"`
		} `json:"data"`
	}
	d := json.NewDecoder(bytes.NewReader(body))
	if err := d.Decode(&event); err != nil || event.Type == "" {
		return ResendFeedback{}, errors.New("not a Resend event")
	}
	out := ResendFeedback{EmailID: event.Data.EmailID}
	switch event.Type {
	case "email.complained":
		out.Kind = "complained"
	case "email.bounced":
		if b := event.Data.Bounce; b != nil && strings.EqualFold(b.Type, "Permanent") {
			out.Kind, out.Detail = "bounced", "Permanent"
			if b.SubType != "" {
				out.Detail += "/" + b.SubType
			}
		}
	}
	if out.Kind == "" {
		return ResendFeedback{}, nil
	}
	// "to" is a list of addresses; older payloads carry a single string.
	var one string
	if json.Unmarshal(event.Data.To, &out.To) != nil {
		if json.Unmarshal(event.Data.To, &one) != nil || one == "" {
			return ResendFeedback{}, errors.New("Resend event without recipients")
		}
		out.To = []string{one}
	}
	if len(out.To) == 0 || len(out.To) > 50 {
		return ResendFeedback{}, errors.New("Resend event without recipients")
	}
	if len(out.Detail) > 200 {
		out.Detail = out.Detail[:200]
	}
	if len(out.EmailID) > 200 {
		out.EmailID = ""
	}
	return out, nil
}
