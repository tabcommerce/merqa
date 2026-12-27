package reviewtoken

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestTokenScopeExpiryAndTampering(t *testing.T) {
	key := bytes.Repeat([]byte{23}, 32)
	now := time.Unix(1000, 0)
	c := Claims{Store: "store-a", Order: 42, Binding: strings.Repeat("a", 64), Expires: now.Add(time.Hour).Unix()}
	token, err := Issue(key, c)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Verify(key, token, "store-a", now)
	if err != nil || got != c {
		t.Fatalf("roundtrip: %+v %v", got, err)
	}
	raw, _ := base64.RawURLEncoding.DecodeString(token)
	flipped := append([]byte(nil), raw...)
	flipped[0] ^= 1 // another nonce: GCM fails, and a valid one would not match the claims
	for _, tc := range []struct {
		name, token, store string
		key                []byte
		now                time.Time
	}{
		{"other store", token, "store-b", key, now}, {"expired", token, "store-a", key, now.Add(time.Hour)},
		{"tampered", token[:len(token)-5] + "abcde", "store-a", key, now}, {"other key", token, "store-a", bytes.Repeat([]byte{24}, 32), now},
		{"oversized", strings.Repeat("x", 8193), "store-a", key, now}, {"other nonce", base64.RawURLEncoding.EncodeToString(flipped), "store-a", key, now},
		{"noncanonical", token[:4] + "\n" + token[4:], "store-a", key, now},
		{"truncated", token[:10], "store-a", key, now}, {"empty", "", "store-a", key, now},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Verify(tc.key, tc.token, tc.store, tc.now); err == nil {
				t.Fatal("accepted unauthorized capability")
			}
		})
	}
	// The same claims sealed correctly under the right key but another nonce: GCM opens it, only the
	// canonical-nonce check refuses it, so a link has exactly one valid spelling.
	aead, err := cipherFor(key, label)
	if err != nil {
		t.Fatal(err)
	}
	plain, _ := json.Marshal(c)
	other := bytes.Repeat([]byte{7}, aead.NonceSize())
	if _, err := Verify(key, base64.RawURLEncoding.EncodeToString(aead.Seal(other, other, plain, []byte(label))), "store-a", now); err == nil {
		t.Fatal("accepted a token sealed under a non-canonical nonce")
	}
	if _, err := Issue([]byte("short"), c); err == nil {
		t.Fatal("accepted weak key")
	}
}

// A review link is shown to whoever holds the email: it must not reveal the Woo order id,
// the purchase binding or the store (order-numbers.md, product-reviews.md).
func TestTokenHidesItsClaims(t *testing.T) {
	key := bytes.Repeat([]byte{7}, 32)
	c := Claims{Store: "5b0e2a52-store", Order: 987654, Binding: strings.Repeat("f", 64), Expires: 1_900_000_000}
	token, err := Issue(key, c)
	if err != nil {
		t.Fatal(err)
	}
	if strings.ContainsAny(token, ".=+/") {
		t.Fatalf("token is not one URL-safe opaque part: %q", token)
	}
	views := []string{token}
	if raw, err := base64.RawURLEncoding.DecodeString(token); err == nil {
		views = append(views, string(raw))
	}
	for _, part := range strings.Split(token, ".") {
		if raw, err := base64.RawURLEncoding.DecodeString(part); err == nil {
			views = append(views, string(raw))
		}
	}
	for _, view := range views {
		for _, secret := range []string{strconv.FormatInt(c.Order, 10), c.Binding[:16], c.Store, `"order"`, `"binding"`} {
			if strings.Contains(view, secret) {
				t.Fatalf("token reveals %q", secret)
			}
		}
	}
}

// Jobs and the API retry an invitation with the same operation key; the Bridge mail receipt
// fingerprints the URL, so the same claims must give the same link.
func TestTokenIsStableForTheSameClaims(t *testing.T) {
	key := bytes.Repeat([]byte{9}, 32)
	c := Claims{Store: "store-a", Order: 42, Binding: strings.Repeat("a", 64), Expires: 1_900_000_000}
	a, err := Issue(key, c)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := Issue(key, c)
	if a != b {
		t.Fatal("same claims gave different tokens")
	}
	c.Order = 43
	other, _ := Issue(key, c)
	if other == a || other[:16] == a[:16] {
		t.Fatal("different claims share a token or nonce")
	}
}

// The signed-JSON format before 2026-11-28 carried the claims in clear; such links are refused.
func TestRetiredSignedTokensAreRefused(t *testing.T) {
	key := bytes.Repeat([]byte{23}, 32)
	now := time.Unix(1000, 0)
	raw, _ := json.Marshal(Claims{Store: "store-a", Order: 42, Binding: strings.Repeat("a", 64), Expires: now.Add(time.Hour).Unix()})
	payload := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("merqa-review-v1\n" + payload))
	legacy := payload + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if _, err := Verify(key, legacy, "store-a", now); err == nil {
		t.Fatal("accepted a retired signed-JSON token")
	}
}

// product-reviews.md "Unsubscribe": an unsubscribe outlives the review link; the seal and the store
// still decide.
func TestVerifyUnsubscribeIgnoresExpiry(t *testing.T) {
	key := bytes.Repeat([]byte{23}, 32)
	now := time.Unix(1_800_000_000, 0)
	c := Claims{Store: "store-a", Order: 42, Binding: strings.Repeat("b", 64), Expires: now.Add(-400 * 24 * time.Hour).Unix()}
	token, err := Issue(key, c)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Verify(key, token, "store-a", now); err == nil {
		t.Fatal("an expired token opened the review link")
	}
	got, err := VerifyUnsubscribe(key, token, "store-a")
	if err != nil || got != c {
		t.Fatalf("expired token: %+v %v", got, err)
	}
	raw, _ := base64.RawURLEncoding.DecodeString(token)
	tampered := append([]byte(nil), raw...)
	tampered[len(tampered)-1] ^= 1
	other := bytes.Repeat([]byte{24}, 32)
	for name, tc := range map[string]struct {
		key          []byte
		token, store string
	}{
		"other store": {key, token, "store-b"},
		"other key":   {other, token, "store-a"},
		"tampered":    {key, base64.RawURLEncoding.EncodeToString(tampered), "store-a"},
		"empty":       {key, "", "store-a"},
		"oversize":    {key, strings.Repeat("A", 2049), "store-a"},
		"not base64":  {key, "!!!!", "store-a"},
	} {
		if got, err := VerifyUnsubscribe(tc.key, tc.token, tc.store); err == nil || got != (Claims{}) {
			t.Fatalf("%s: %+v %v", name, got, err)
		}
	}
}

// product-reviews.md "Unsubscribe": the unsubscribe-only token names the purchase but opens nothing
// else, and a purchase token is not an unsubscribe-only token. The same purchase always gives the
// same unsubscribe token (invitation, resend, reminder).
func TestUnsubscribeTokenIsSeparate(t *testing.T) {
	key := bytes.Repeat([]byte{31}, 32)
	now := time.Unix(1_800_000_000, 0)
	binding := strings.Repeat("d", 64)
	unsubscribe, err := IssueUnsubscribe(key, "store-a", 77, binding)
	if err != nil {
		t.Fatal(err)
	}
	again, _ := IssueUnsubscribe(key, "store-a", 77, binding)
	if again != unsubscribe {
		t.Fatal("the same purchase gave two unsubscribe tokens")
	}
	if c, err := OpenUnsubscribe(key, unsubscribe, "store-a"); err != nil || c.Order != 77 || c.Binding != binding {
		t.Fatalf("open: %+v %v", c, err)
	}
	if _, err := Verify(key, unsubscribe, "store-a", time.Unix(0, 0)); err == nil {
		t.Fatal("an unsubscribe token opened the review link")
	}
	if _, err := VerifyUnsubscribe(key, unsubscribe, "store-a"); err == nil {
		t.Fatal("an unsubscribe token passed as a purchase token")
	}
	if _, err := OpenUnsubscribe(key, unsubscribe, "store-b"); err == nil {
		t.Fatal("another store opened it")
	}
	purchase, _ := Issue(key, Claims{Store: "store-a", Order: 77, Binding: binding, Expires: now.Add(time.Hour).Unix()})
	if _, err := OpenUnsubscribe(key, purchase, "store-a"); err == nil {
		t.Fatal("a purchase token passed as an unsubscribe token")
	}
	if purchase == unsubscribe {
		t.Fatal("the two tokens are the same")
	}
}
