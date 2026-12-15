package email

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"strconv"
	"testing"
	"time"
)

// SignResend signs body the way Resend (Svix) does, for tests and the local stand-in.
func signResend(secret, id string, at time.Time, body []byte) http.Header {
	key, _ := base64.StdEncoding.DecodeString(secret[len("whsec_"):])
	stamp := strconv.FormatInt(at.Unix(), 10)
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(id + "." + stamp + "." + string(body)))
	h := http.Header{}
	h.Set("svix-id", id)
	h.Set("svix-timestamp", stamp)
	h.Set("svix-signature", "v1,"+base64.StdEncoding.EncodeToString([]byte("other"))+" v1,"+base64.StdEncoding.EncodeToString(mac.Sum(nil)))
	return h
}

func TestResendWebhookSignature(t *testing.T) {
	secret := "whsec_" + base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))
	now := time.Unix(1_800_000_000, 0)
	body := []byte(`{"type":"email.bounced"}`)
	h := signResend(secret, "msg_1", now, body)
	if err := VerifyResendWebhook(secret, h, body, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	for name, check := range map[string]func() error{
		"tampered body": func() error { return VerifyResendWebhook(secret, h, []byte(`{"type":"email.complained"}`), now) },
		"other secret": func() error {
			return VerifyResendWebhook("whsec_"+base64.StdEncoding.EncodeToString([]byte("fedcba9876543210fedcba9876543210")), h, body, now)
		},
		"replayed late":   func() error { return VerifyResendWebhook(secret, h, body, now.Add(6*time.Minute)) },
		"from the future": func() error { return VerifyResendWebhook(secret, h, body, now.Add(-6*time.Minute)) },
		"no signature": func() error {
			c := h.Clone()
			c.Del("svix-signature")
			return VerifyResendWebhook(secret, c, body, now)
		},
		"other id": func() error {
			c := h.Clone()
			c.Set("svix-id", "msg_2")
			return VerifyResendWebhook(secret, c, body, now)
		},
	} {
		if err := check(); err != ErrWebhookSignature {
			t.Errorf("%s: %v", name, err)
		}
	}
	for _, bad := range []string{"", "secret", "whsec_", "whsec_!!!", "whsec_" + base64.StdEncoding.EncodeToString([]byte("short"))} {
		if ValidResendWebhookSecret(bad) == nil {
			t.Errorf("accepted secret %q", bad)
		}
	}
}

func TestParseResendFeedback(t *testing.T) {
	for _, tc := range []struct {
		body, kind, detail string
		to                 []string
	}{
		{`{"type":"email.bounced","data":{"email_id":"e1","to":["Bounced@Resend.dev"],"bounce":{"type":"Permanent","subType":"General"}}}`, "bounced", "Permanent/General", []string{"Bounced@Resend.dev"}},
		{`{"type":"email.bounced","data":{"email_id":"e1","to":["a@b.test"],"bounce":{"type":"Transient","subType":"MailboxFull"}}}`, "", "", nil},
		{`{"type":"email.complained","data":{"email_id":"e2","to":"complained@resend.dev"}}`, "complained", "", []string{"complained@resend.dev"}},
		{`{"type":"email.delivered","data":{"email_id":"e3","to":["a@b.test"]}}`, "", "", nil},
	} {
		got, err := ParseResendFeedback([]byte(tc.body))
		if err != nil || got.Kind != tc.kind || got.Detail != tc.detail || len(got.To) != len(tc.to) || len(tc.to) > 0 && got.To[0] != tc.to[0] {
			t.Errorf("%s: %+v %v", tc.body, got, err)
		}
	}
	for _, bad := range []string{`not json`, `{}`, `{"type":"email.complained","data":{"to":[]}}`} {
		if _, err := ParseResendFeedback([]byte(bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}
