// Package reviewtoken implements scoped, expiring purchase capabilities. It stores no data.
//
// A token is base64url(nonce ‖ AES-256-GCM(claims JSON)) under subkeys derived from the store's
// 32-byte review key. It is opaque: whoever holds the emailed link learns nothing about the store,
// the Woo order id or the purchase binding (product-reviews.md). The nonce is derived from the
// claims (a synthetic IV), so the same claims always give the same token: invitation retries send
// a byte-identical link, which the Bridge mail receipt deduplicates. GCM nonce reuse then only ever
// happens for identical plaintexts and reveals nothing but their equality.
package reviewtoken

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"time"
)

var ErrInvalid = errors.New("review authorization expired or invalid")

type Claims struct {
	Store   string `json:"store"`
	Order   int64  `json:"order"`
	Binding string `json:"binding"`
	Expires int64  `json:"expires"`
}

const (
	maxToken = 2048
	label    = "merqa-review-v2"
	// unsubscribeLabel seals unsubscribe-only tokens: other subkeys and other associated data, so
	// Verify cannot open one and OpenUnsubscribe cannot open a purchase token (product-reviews.md
	// "Unsubscribe").
	unsubscribeLabel = "merqa-review-unsubscribe-v1"
	// unsubscribeExpires is the fixed expiry of every unsubscribe-only token: an unsubscribe never
	// expires, and the same purchase always gives the same token (invitation, resend and reminder),
	// which the one-click intake deduplicates and Jobs matches against queued mail.
	unsubscribeExpires = 1
)

func Issue(key []byte, c Claims) (string, error) {
	if c.Expires < 1 {
		return "", ErrInvalid
	}
	return seal(key, c, label)
}

// IssueUnsubscribe is the purchase's unsubscribe-only token: it names the same purchase but opens
// nothing except an unsubscribe (no review form, no order, no review submission).
func IssueUnsubscribe(key []byte, store string, order int64, binding string) (string, error) {
	return seal(key, Claims{Store: store, Order: order, Binding: binding, Expires: unsubscribeExpires}, unsubscribeLabel)
}

// OpenUnsubscribe opens an unsubscribe-only token sealed for store.
func OpenUnsubscribe(key []byte, token, store string) (Claims, error) {
	return open(key, token, store, unsubscribeLabel)
}

func seal(key []byte, c Claims, use string) (string, error) {
	if len(key) != 32 || c.Store == "" || c.Order < 1 || len(c.Binding) != 64 {
		return "", ErrInvalid
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	aead, err := cipherFor(key, use)
	if err != nil {
		return "", err
	}
	nonce := nonceFor(key, use, raw, aead.NonceSize())
	return base64.RawURLEncoding.EncodeToString(aead.Seal(nonce, nonce, raw, []byte(use))), nil
}

func Verify(key []byte, token, store string, now time.Time) (Claims, error) {
	c, err := open(key, token, store, label)
	if err != nil || c.Expires <= now.Unix() {
		return Claims{}, ErrInvalid
	}
	return c, nil
}

// VerifyUnsubscribe opens a token for unsubscribing only: sealed with the store's key for that
// store, at any age. An unsubscribe link keeps working after the review link it came with expired
// (product-reviews.md "Unsubscribe"); it never authorizes anything else.
func VerifyUnsubscribe(key []byte, token, store string) (Claims, error) {
	return open(key, token, store, label)
}

func open(key []byte, token, store, use string) (Claims, error) {
	var c Claims
	if len(key) != 32 || token == "" || len(token) > maxToken {
		return c, ErrInvalid
	}
	sealed, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || base64.RawURLEncoding.EncodeToString(sealed) != token {
		return c, ErrInvalid
	}
	aead, err := cipherFor(key, use)
	if err != nil || len(sealed) < aead.NonceSize()+aead.Overhead() {
		return c, ErrInvalid
	}
	nonce := sealed[:aead.NonceSize()]
	raw, err := aead.Open(nil, nonce, sealed[aead.NonceSize():], []byte(use))
	// Only the canonical token of these claims is valid.
	if err != nil || !hmac.Equal(nonce, nonceFor(key, use, raw, aead.NonceSize())) {
		return c, ErrInvalid
	}
	if json.Unmarshal(raw, &c) != nil || c.Store != store || c.Order < 1 || len(c.Binding) != 64 || c.Expires < 1 {
		return Claims{}, ErrInvalid
	}
	return c, nil
}

func subkey(key []byte, label, use string) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(label + "/" + use))
	return mac.Sum(nil)
}

func cipherFor(key []byte, label string) (cipher.AEAD, error) {
	block, err := aes.NewCipher(subkey(key, label, "encrypt"))
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func nonceFor(key []byte, label string, raw []byte, size int) []byte {
	mac := hmac.New(sha256.New, subkey(key, label, "nonce"))
	mac.Write(raw)
	return mac.Sum(nil)[:size]
}
