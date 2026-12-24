// Package identity signs and verifies short-lived embedded app logins.
package identity

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

const IDTokenType = "merqa-id+jwt"

var ErrIDToken = errors.New("invalid app ID token")

type IDTokenClaims struct {
	jwt.RegisteredClaims
	StoreID        uuid.UUID `json:"store_id"`
	InstallationID uuid.UUID `json:"installation_id"`
	Revision       int64     `json:"installation_revision"`
	Role           string    `json:"role"`
	MemberRevision int64     `json:"member_revision"`
	RoleRevision   int64     `json:"role_revision"`
	SessionID      string    `json:"sid"`
	Nonce          string    `json:"nonce"`
}

type VerificationKey struct {
	Type      string `json:"kty"`
	Curve     string `json:"crv"`
	Algorithm string `json:"alg"`
	Use       string `json:"use"`
	ID        string `json:"kid"`
	X         string `json:"x"`
}
type KeySet struct {
	Keys []VerificationKey `json:"keys"`
}

func PublicKeys(keys []ed25519.PublicKey) KeySet {
	var set KeySet
	for _, key := range keys {
		id := sha256.Sum256(key)
		set.Keys = append(set.Keys, VerificationKey{Type: "OKP", Curve: "Ed25519", Algorithm: "EdDSA", Use: "sig", ID: base64.RawURLEncoding.EncodeToString(id[:]), X: base64.RawURLEncoding.EncodeToString(key)})
	}
	return set
}

func NewIDToken(key ed25519.PrivateKey, claims IDTokenClaims) (string, error) {
	if len(key) != ed25519.PrivateKeySize {
		return "", ErrIDToken
	}
	t := jwt.NewWithClaims(jwt.SigningMethodEdDSA, claims)
	t.Header["typ"] = IDTokenType
	t.Header["kid"] = PublicKeys([]ed25519.PublicKey{key.Public().(ed25519.PublicKey)}).Keys[0].ID
	return t.SignedString(key)
}

// VerifyIDToken uses only keys obtained from the known installation issuer.
// Callers must also match the returned store, installation and launch nonce
// to their own trusted context. No URL from the JWT is ever fetched.
func VerifyIDToken(set KeySet, raw, issuer, client string, now time.Time) (IDTokenClaims, error) {
	var c IDTokenClaims
	if issuer == "" || client == "" || len(raw) > 8192 {
		return c, ErrIDToken
	}
	t, err := jwt.ParseWithClaims(raw, &c, func(t *jwt.Token) (any, error) {
		if t.Header["typ"] != IDTokenType || len(t.Header) != 3 {
			return nil, ErrIDToken
		}
		for _, k := range set.Keys {
			if k.ID == "" || k.ID != t.Header["kid"] || k.Use != "sig" || k.Type != "OKP" || k.Curve != "Ed25519" || k.Algorithm != "EdDSA" {
				continue
			}
			b, e := base64.RawURLEncoding.Strict().DecodeString(k.X)
			if e == nil && len(b) == ed25519.PublicKeySize {
				return ed25519.PublicKey(b), nil
			}
		}
		return nil, ErrIDToken
	}, jwt.WithValidMethods([]string{"EdDSA"}), jwt.WithStrictDecoding(), jwt.WithIssuer(issuer), jwt.WithAudience(client), jwt.WithExpirationRequired(), jwt.WithIssuedAt(), jwt.WithTimeFunc(func() time.Time { return now }))
	if err != nil || !t.Valid || len(c.Audience) != 1 || c.IssuedAt == nil || c.NotBefore == nil || c.ExpiresAt == nil {
		return IDTokenClaims{}, ErrIDToken
	}
	lifetime := c.ExpiresAt.Time.Sub(c.IssuedAt.Time)
	if c.NotBefore.Unix() != c.IssuedAt.Unix() || lifetime <= 0 || lifetime > time.Minute ||
		c.StoreID == uuid.Nil || c.InstallationID == uuid.Nil || c.Revision <= 0 || c.MemberRevision <= 0 || c.RoleRevision < 0 || c.Role != "owner" && c.Role != "custom" {
		return IDTokenClaims{}, ErrIDToken
	}
	for _, s := range []string{c.Subject, c.ID} {
		u, e := uuid.Parse(s)
		if e != nil || u == uuid.Nil || u.String() != s {
			return IDTokenClaims{}, ErrIDToken
		}
	}
	for _, s := range []string{c.SessionID, c.Nonce} {
		b, e := base64.RawURLEncoding.Strict().DecodeString(s)
		if e != nil || len(b) != 32 || len(s) != 43 {
			return IDTokenClaims{}, ErrIDToken
		}
	}
	return c, nil
}
