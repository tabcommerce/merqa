package identity_test

import (
	"encoding/base64"
	"errors"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"

	"tabcommerce.io/platform/externalapp/identity"
	"tabcommerce.io/platform/sealedbox"
)

func TestIDTokenVerification(t *testing.T) {
	const issuer = "https://admin.example.org"
	const client = "https://app.example.org/metadata"
	now := time.Unix(1800000000, 0)
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	store := uuid.New()
	signing, public, err := key.AppIdentityKeys(store, issuer)
	if err != nil {
		t.Fatal(err)
	}
	keys := identity.PublicKeys(public)
	nonce := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	claims := identity.IDTokenClaims{
		RegisteredClaims: jwt.RegisteredClaims{
			ID: uuid.NewString(), Subject: uuid.NewString(), Audience: jwt.ClaimStrings{client}, Issuer: issuer,
			IssuedAt: jwt.NewNumericDate(now), NotBefore: jwt.NewNumericDate(now), ExpiresAt: jwt.NewNumericDate(now.Add(time.Minute)),
		},
		StoreID: store, InstallationID: uuid.New(), Revision: 1, Role: "owner", MemberRevision: 1, SessionID: nonce, Nonce: nonce,
	}
	valid, err := identity.NewIDToken(signing, claims)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := identity.VerifyIDToken(keys, valid, issuer, client, now); err != nil {
		t.Fatal(err)
	}
	for _, other := range []struct {
		store  uuid.UUID
		issuer string
	}{{uuid.New(), issuer}, {store, "https://another.example.org"}} {
		_, pub, err := key.AppIdentityKeys(other.store, other.issuer)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := identity.VerifyIDToken(identity.PublicKeys(pub), valid, issuer, client, now); !errors.Is(err, identity.ErrIDToken) {
			t.Fatal("key shared across shops or issuers")
		}
	}
	for name, change := range map[string]func(*identity.IDTokenClaims){
		"missing start":        func(c *identity.IDTokenClaims) { c.NotBefore = nil },
		"missing expiry":       func(c *identity.IDTokenClaims) { c.ExpiresAt = nil },
		"long lifetime":        func(c *identity.IDTokenClaims) { c.ExpiresAt = jwt.NewNumericDate(now.Add(61 * time.Second)) },
		"ambiguous audience":   func(c *identity.IDTokenClaims) { c.Audience = jwt.ClaimStrings{client, issuer} },
		"invalid role":         func(c *identity.IDTokenClaims) { c.Role = "bot" },
		"missing installation": func(c *identity.IDTokenClaims) { c.InstallationID = uuid.Nil },
		"missing login":        func(c *identity.IDTokenClaims) { c.SessionID = "" },
		"missing challenge":    func(c *identity.IDTokenClaims) { c.Nonce = "" },
		"missing assertion":    func(c *identity.IDTokenClaims) { c.ID = "" },
	} {
		t.Run(name, func(t *testing.T) {
			bad := claims
			change(&bad)
			raw, err := identity.NewIDToken(signing, bad)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := identity.VerifyIDToken(keys, raw, issuer, client, now); !errors.Is(err, identity.ErrIDToken) {
				t.Fatal("invalid claims accepted")
			}
		})
	}
}
