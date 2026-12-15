package payments

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"net/netip"

	"github.com/google/uuid"
)

var ErrCheckoutPolicyChanged = errors.New("review the current checkout acknowledgements")
var ErrPaymentChallenge = errors.New("payment challenge required")
var ErrPaymentRate = errors.New("payment rate limited")

type PaymentCooldown struct{ Seconds int }

func (e *PaymentCooldown) Error() string { return ErrPaymentRate.Error() }
func (e *PaymentCooldown) Unwrap() error { return ErrPaymentRate }

// CheckoutAdmission is signed by Storefront along with the specific intent and
// operation. A visitor cannot supply the source or a challenge verdict.
type CheckoutAdmission struct {
	Source  [32]byte
	Verdict string
	Request uuid.UUID
}
type checkoutAdmissionKey struct{}

// WithCheckoutShopper binds the trusted ingress address and verifier result.
// Only the store-keyed pseudonym crosses the dedicated process boundary.
func WithCheckoutShopper(ctx context.Context, secret []byte, store uuid.UUID, address, verdict string) (context.Context, error) {
	ip, err := netip.ParseAddr(address)
	if err != nil || store == uuid.Nil || len(secret) == 0 || ip.Zone() != "" || (verdict != "" && verdict != "none" && verdict != "verified") {
		return ctx, ErrConflict
	}
	ip = ip.Unmap()
	if ip.Is6() {
		ip = netip.PrefixFrom(ip, 64).Masked().Addr()
	}
	h := hmac.New(sha256.New, secret)
	h.Write([]byte("checkout-admission/v1"))
	h.Write(store[:])
	h.Write(ip.AsSlice())
	return context.WithValue(ctx, checkoutAdmissionKey{}, CheckoutAdmission{Source: [32]byte(h.Sum(nil)), Verdict: verdict}), nil
}
