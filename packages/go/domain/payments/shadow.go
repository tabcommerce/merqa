package payments

import (
	"crypto/ed25519"
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

// ShadowTicket identifies one simulated renewal. It cannot be converted
// to a CheckoutSubmission or used to initiate a provider operation.
type ShadowTicket struct {
	Store, Contract                                   uuid.UUID
	Cycle                                             int
	Version, Authorization, MerchantGeneration, Order int64
	Inventory                                         uuid.UUID
	Quote                                             [32]byte
	Expires                                           int64
}

type SignedShadowTicket struct {
	Ticket    ShadowTicket
	Signature []byte
}

func (t ShadowTicket) message() ([]byte, error) {
	if t.Store == uuid.Nil || t.Contract == uuid.Nil || t.Cycle < 2 || t.Version < 1 || t.Authorization < 1 || t.MerchantGeneration < 1 || t.Order < 1 || t.Inventory == uuid.Nil || t.Quote == ([32]byte{}) || t.Expires <= 0 {
		return nil, ErrConflict
	}
	return json.Marshal(struct {
		Audience string
		Ticket   ShadowTicket
	}{"merqa-payments:shadow:replenishment:v1", t})
}

func (t ShadowTicket) Sign(key ed25519.PrivateKey) (SignedShadowTicket, error) {
	body, err := t.message()
	if err != nil || len(key) != ed25519.PrivateKeySize {
		return SignedShadowTicket{}, ErrConflict
	}
	return SignedShadowTicket{t, ed25519.Sign(key, body)}, nil
}

// Matches checks a worker projection against independently supplied facts.
// It does not grant authority or consume a cycle.
func (s SignedShadowTicket) Matches(key ed25519.PublicKey, current ShadowTicket, now time.Time) bool {
	if s.Ticket != current || now.IsZero() || now.Unix() >= current.Expires || len(key) != ed25519.PublicKeySize {
		return false
	}
	body, err := current.message()
	return err == nil && ed25519.Verify(key, body, s.Signature)
}
