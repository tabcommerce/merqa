// Package challenge binds the shared challenge protocol to Storefront actions.
package challenge

import (
	"time"

	"github.com/google/uuid"

	pow "tabcommerce.io/platform/challenge"
)

const (
	TTL         = pow.TTL
	MinBits     = pow.MinBits
	AccountCode = "account_code"
	SignIn      = "sign_in"
	EmailCode   = "email_code"
	EmailChange = "email_change"
	Form        = "form"
	Payment     = "payment"
)

type Scope = pow.Scope
type Challenge = pow.Challenge
type Proof = pow.Proof
type Service = pow.Service
type Consume = pow.Consume

var ErrInvalid = pow.ErrInvalid

func New(secret []byte, now func() time.Time, consume Consume) (*Service, error) {
	return pow.New(secret, "merqa-storefront-challenge/v1", validScope, now, consume)
}

func validScope(s Scope) bool {
	if s.Store == uuid.Nil || s.Host == "" || len(s.Host) > 253 {
		return false
	}
	switch s.Action {
	case AccountCode, SignIn, EmailCode, EmailChange, Form, Payment:
		return true
	}
	return false
}
