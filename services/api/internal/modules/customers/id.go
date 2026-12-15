package customers

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strings"
)

// idPrefix marks the id format. It stays within the public API's path pattern (^[A-Za-z0-9_-]+$); a legacy
// base64 id that happens to start with it still fails decryption and authentication and is refused.
const idPrefix = "c1_"

var idAAD = []byte("customer-id-v1")

// IDs turns a customer's email into the id the Admin and the public API put in URLs, and back
// (audit R8 API3-05). Guests have no Woo id, so the id must lead back to the email; it is a
// deterministic AES-GCM encryption of the lower-cased email whose nonce is an HMAC of it. The
// same email always gives the same id (stable links, audit filters), and only the API, which
// holds the key, can open it.
type IDs struct {
	aead  cipher.AEAD
	nonce []byte
}

// NewIDs takes a 32-byte key.
func NewIDs(key []byte) (*IDs, error) {
	if len(key) != 32 {
		return nil, errors.New("customer id key must be 32 bytes")
	}
	block, err := aes.NewCipher(derive(key, "customer-id-encryption-v1"))
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &IDs{aead: aead, nonce: derive(key, "customer-id-nonce-v1")}, nil
}

// IDKey derives the customer id key from the API's sealing key (its encoded form).
func IDKey(sealingKey string) []byte {
	sum := sha256.Sum256([]byte("customer-ids-v1\x00" + sealingKey))
	return sum[:]
}

func derive(key []byte, label string) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(label))
	return mac.Sum(nil)
}

func (c *IDs) nonceFor(email []byte) []byte {
	mac := hmac.New(sha256.New, c.nonce)
	mac.Write(email)
	return mac.Sum(nil)[:c.aead.NonceSize()]
}

// ID is the customer's id: "c1_" and the base64url of nonce and ciphertext.
func (c *IDs) ID(email string) string {
	plain := []byte(strings.ToLower(email))
	nonce := c.nonceFor(plain)
	return idPrefix + base64.RawURLEncoding.EncodeToString(c.aead.Seal(nonce, nonce, plain, idAAD))
}

// Email opens an id. Legacy base64 ids, ids under another key and altered ids are refused.
func (c *IDs) Email(id string) (string, bool) {
	encoded, ok := strings.CutPrefix(id, idPrefix)
	if !ok {
		return "", false
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
	size := c.aead.NonceSize()
	if err != nil || len(raw) <= size+c.aead.Overhead() {
		return "", false
	}
	plain, err := c.aead.Open(nil, raw[:size], raw[size:], idAAD)
	if err != nil || !hmac.Equal(raw[:size], c.nonceFor(plain)) || !strings.Contains(string(plain), "@") {
		return "", false
	}
	return string(plain), true
}
