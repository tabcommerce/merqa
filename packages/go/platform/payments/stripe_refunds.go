package payments

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

const stripeRefunds = "https://api.stripe.com/v1/refunds"

// RefundClaim is an immutable ledger claim, including the already refunded
// portion at claim time. The adapter never allocates available refund balance.
type RefundClaim struct {
	Order            string // PayPal order containing the captured Payment
	Payment, Command string
	Amount           Money
	PriorRefunded    int64
	// Resend says the provider answered an earlier send of this claim with a
	// rate limit. It is not part of the claim's identity or its key.
	Resend bool
}

func (c RefundClaim) valid(a Attempt, prefix string) bool {
	return token.MatchString(c.Command) && reference(c.Payment, prefix) && c.Amount.Currency == a.Amount.Currency && c.Amount.Minor > 0 && c.PriorRefunded >= 0 && c.Amount.Minor <= a.Amount.Minor-c.PriorRefunded
}

// StartRefund fences a validated intent immediately before its one allowed POST.
type StartRefund func() error

func (start StartRefund) claim() error {
	if start == nil {
		return ErrUnauthorized
	}
	return start()
}

type RefundState string

const (
	RefundPending   RefundState = "pending"
	RefundAction    RefundState = "requires_action"
	RefundSucceeded RefundState = "succeeded"
	RefundFailed    RefundState = "failed"
	RefundCanceled  RefundState = "canceled"
)

type RefundObservation struct {
	Reference string
	State     RefundState
	Amount    Money
}

type stripeCharge struct {
	ID, Object, Status, Currency string
	Intent                       string `json:"payment_intent"`
	Live                         *bool  `json:"livemode"`
	Captured                     bool
	Amount                       int64  `json:"amount_captured"`
	Refunded                     *int64 `json:"amount_refunded"`
	Disputed                     *bool
}

type stripeRefund struct {
	ID, Object, Charge, Currency, Status string
	Intent                               string `json:"payment_intent"`
	Amount                               int64
	Metadata                             map[string]string
}

// stripeRefundWrite is the answer to POST /v1/refunds only. Stripe's own error
// document for a rejected request means no refund exists and none will come of
// it. Its rate limit (named by the Stripe-Rate-Limited-Reason header or the
// error code) and its lock timeout are requests Stripe did not process: they
// may be sent again. A reused or busy key, a fault and an undecodable answer
// stay unknown.
type stripeRefundWrite struct{ stripeRefund }

func (*stripeRefundWrite) rejected(status int, h http.Header, body []byte) error {
	var e struct{ Error *struct{ Type, Code string } }
	if json.Unmarshal(body, &e) != nil || e.Error == nil {
		return nil
	}
	switch status {
	case 400, 402, 404:
		if e.Error.Type == "invalid_request_error" || e.Error.Type == "card_error" {
			return ErrRefused
		}
	case 429:
		if h.Get("Stripe-Rate-Limited-Reason") != "" || e.Error.Code == "rate_limit" || e.Error.Code == "lock_timeout" {
			return Deferred{retryAfter(h)}
		}
	}
	return nil
}

func (r stripeRefund) matches(c RefundClaim, key string) bool {
	return r.Object == "refund" && reference(r.ID, "re_") && reference(r.Charge, "ch_") && r.Intent == c.Payment && r.Amount == c.Amount.Minor && r.Currency == strings.ToLower(c.Amount.Currency) && r.Metadata["merqa_refund"] == key
}

func (s *Stripe) capturedCharge(ctx context.Context, a Attempt, payment string) (stripeCharge, error) {
	pi, state, err := s.readIntent(ctx, a, payment, true)
	if err != nil {
		return stripeCharge{}, err
	}
	if state != Captured {
		return stripeCharge{}, ErrInvalid
	}
	var ch stripeCharge
	if json.Unmarshal(pi.LatestCharge, &ch) != nil || ch.Object != "charge" || !reference(ch.ID, "ch_") || ch.Intent != payment || ch.Live == nil || *ch.Live != (a.Mode == "live") || ch.Status != "succeeded" || !ch.Captured || ch.Amount != a.Amount.Minor || ch.Currency != pi.Currency || ch.Disputed == nil {
		return stripeCharge{}, ErrMismatch
	}
	return ch, nil
}

func (s *Stripe) Refund(ctx context.Context, a Attempt, c RefundClaim, start StartRefund) (string, error) {
	if !s.accepts(a) || !c.valid(a, "pi_") {
		return "", ErrInvalid
	}
	ch, err := s.capturedCharge(ctx, a, c.Payment)
	if err != nil {
		return "", err
	}
	if ch.Refunded == nil || *ch.Refunded != c.PriorRefunded {
		return "", ErrMismatch
	}
	if *ch.Disputed {
		return "", ErrInvalid
	}
	key := a.key("refund", c.Command)
	form := url.Values{"amount": {strconv.FormatInt(c.Amount.Minor, 10)}, "payment_intent": {c.Payment}, "metadata[merqa_refund]": {key}}
	var re stripeRefundWrite
	if err := start.claim(); err != nil {
		return "", err
	}
	if err := s.post(ctx, stripeRefunds, key, form, &re); err != nil {
		return "", err
	}
	if !re.matches(c, key) || re.Charge != ch.ID {
		return "", ErrMismatch
	}
	return re.ID, nil
}

func (s *Stripe) LookupRefund(ctx context.Context, a Attempt, c RefundClaim, ref string) (RefundObservation, error) {
	if !s.accepts(a) || !c.valid(a, "pi_") || !reference(ref, "re_") {
		return RefundObservation{}, ErrInvalid
	}
	var re stripeRefund
	if err := exchange(ctx, s.transport, "GET", stripeRefunds+"/"+ref, s.auth.Clone(), nil, &re); err != nil {
		return RefundObservation{}, err
	}
	if re.ID != ref || !re.matches(c, a.key("refund", c.Command)) {
		return RefundObservation{}, ErrMismatch
	}
	state := RefundState(re.Status)
	switch state {
	case RefundPending, RefundAction, RefundSucceeded, RefundFailed, RefundCanceled:
		return RefundObservation{ref, state, c.Amount}, nil
	default:
		return RefundObservation{}, ErrUnknown
	}
}

func (s *Stripe) RecoverRefund(ctx context.Context, a Attempt, c RefundClaim) (RefundObservation, error) {
	if !s.accepts(a) || !c.valid(a, "pi_") {
		return RefundObservation{}, ErrInvalid
	}
	key := a.key("refund", c.Command)
	var list struct {
		Object string
		More   *bool `json:"has_more"`
		Data   []stripeRefund
	}
	q := url.Values{"payment_intent": {c.Payment}, "limit": {"100"}}
	if err := exchange(ctx, s.transport, "GET", stripeRefunds+"?"+q.Encode(), s.auth.Clone(), nil, &list); err != nil {
		return RefundObservation{}, err
	}
	if list.Object != "list" || list.More == nil || *list.More {
		return RefundObservation{}, ErrUnknown
	}
	ref := ""
	for _, r := range list.Data {
		if r.Metadata["merqa_refund"] != key {
			continue
		}
		if !r.matches(c, key) {
			return RefundObservation{}, ErrMismatch
		}
		if ref != "" {
			return RefundObservation{}, ErrUnknown
		}
		ref = r.ID
	}
	if ref == "" {
		return RefundObservation{}, ErrUnknown
	}
	return s.LookupRefund(ctx, a, c, ref)
}
