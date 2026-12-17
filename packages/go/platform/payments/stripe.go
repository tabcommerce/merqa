package payments

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

type Stripe struct {
	merchant  Merchant
	auth      http.Header
	transport http.RoundTripper
}

const intents = "https://api.stripe.com/v1/payment_intents"
const stripeVersion = "2026-09-30.endive"

// SupportedCurrencies lists the currencies the engine can actually charge through an adapter.
func SupportedCurrencies(provider string) []string {
	switch provider {
	case "stripe":
		return []string{"USD", "EUR", "GBP", "CAD", "AUD", "CHF", "JPY"}
	case "paypal":
		return []string{"USD", "EUR"}
	default:
		return []string{}
	}
}

func (s *Stripe) accepts(a Attempt) bool {
	return a.bound(s.merchant) && slices.Contains(SupportedCurrencies("stripe"), a.Amount.Currency)
}

type stripeIntent struct {
	ID, Object, Status, Currency string
	Customer                     string `json:"customer"`
	Future                       string `json:"setup_future_usage"`
	Live                         *bool  `json:"livemode"`
	Amount                       int64
	Received                     *int64 `json:"amount_received"`
	Metadata                     map[string]string
	ConfirmMethod                string    `json:"confirmation_method"`
	CaptureMethod                string    `json:"capture_method"`
	MethodTypes                  []string  `json:"payment_method_types"`
	Fee                          int64     `json:"application_fee_amount"`
	Transfer                     *struct{} `json:"transfer_data"`
	OnBehalf                     string    `json:"on_behalf_of"`
	PaymentMethod                string    `json:"payment_method"`
	LastError                    *struct {
		Code   string
		Method *struct{ ID string } `json:"payment_method"`
	} `json:"last_payment_error"`
	NextAction   struct{ Type string } `json:"next_action"`
	ClientSecret string                `json:"client_secret"`
	LatestCharge json.RawMessage       `json:"latest_charge"`
}

func (s *Stripe) Create(ctx context.Context, a Attempt, command string) (string, error) {
	return s.createIntent(ctx, a, command, "", false)
}

func (s *Stripe) createIntent(ctx context.Context, a Attempt, command, customer string, save bool) (string, error) {
	if !s.accepts(a) || !token.MatchString(command) {
		return "", ErrInvalid
	}
	form := url.Values{
		"amount":                         {strconv.FormatInt(a.Amount.Minor, 10)},
		"currency":                       {strings.ToLower(a.Amount.Currency)},
		"confirmation_method":            {"manual"},
		"capture_method":                 {"automatic"},
		"allowed_payment_method_types[]": {"card"},
		"metadata[merqa_attempt]":        {a.binding()},
	}
	if customer != "" {
		form.Set("customer", customer)
	}
	if save {
		form.Set("setup_future_usage", "off_session")
	}
	var intent stripeIntent
	if err := s.post(ctx, intents, a.key("create", command), form, &intent); err != nil {
		return "", err
	}
	if err := intent.validate(a); err != nil {
		return "", err
	}
	if customer != "" && (intent.Customer != customer || intent.Future != form.Get("setup_future_usage")) {
		return "", ErrMismatch
	}
	return intent.ID, nil
}

func (s *Stripe) post(ctx context.Context, endpoint, key string, form url.Values, out any) error {
	h := s.auth.Clone()
	h.Set("Content-Type", "application/x-www-form-urlencoded")
	h.Set("Idempotency-Key", key)
	return exchange(ctx, s.transport, http.MethodPost, endpoint, h, strings.NewReader(form.Encode()), out)
}

func (intent stripeIntent) validate(a Attempt) error {
	if !reference(intent.ID, "pi_") || intent.Object != "payment_intent" || intent.Metadata["merqa_attempt"] != a.binding() || intent.Live == nil || *intent.Live != (a.Mode == "live") || intent.Amount != a.Amount.Minor || intent.Currency != strings.ToLower(a.Amount.Currency) {
		return ErrMismatch
	}
	if intent.ConfirmMethod != "manual" || intent.CaptureMethod != "automatic" || len(intent.MethodTypes) != 1 || intent.MethodTypes[0] != "card" || intent.Fee != 0 || intent.Transfer != nil || intent.OnBehalf != "" {
		return ErrMismatch
	}
	return nil
}

func (s *Stripe) readIntent(ctx context.Context, a Attempt, ref string, charge bool) (stripeIntent, State, error) {
	if !s.accepts(a) || !reference(ref, "pi_") {
		return stripeIntent{}, "", ErrInvalid
	}
	var intent stripeIntent
	endpoint := intents + "/" + ref
	if charge {
		endpoint += "?expand%5B%5D=latest_charge"
	}
	if err := exchange(ctx, s.transport, "GET", endpoint, s.auth.Clone(), nil, &intent); err != nil {
		return stripeIntent{}, "", err
	}
	if intent.ID != ref || intent.validate(a) != nil {
		return stripeIntent{}, "", ErrMismatch
	}
	var state State
	switch intent.Status {
	case "requires_payment_method":
		state = AwaitingMethod
	case "requires_confirmation":
		state = AwaitingConfirmation
	case "requires_action":
		state = RequiresAction
	case "processing":
		state = Processing
	case "canceled":
		state = Canceled
	case "succeeded":
		state = Captured
	default:
		return stripeIntent{}, "", ErrUnknown
	}
	expected := int64(0)
	if state == Captured {
		expected = a.Amount.Minor
	}
	if intent.Received == nil || *intent.Received != expected {
		return stripeIntent{}, "", ErrMismatch
	}
	return intent, state, nil
}

// DeclinedMethod recognizes a definitive card refusal on the authenticated
// original intent. The caller compares this method with the frozen tender.
func (s *Stripe) DeclinedMethod(ctx context.Context, a Attempt, ref string) (string, error) {
	pi, state, err := s.readIntent(ctx, a, ref, false)
	if err != nil {
		return "", err
	}
	if state != AwaitingMethod || pi.LastError == nil {
		return "", nil
	}
	switch pi.LastError.Code {
	case "card_declined", "incorrect_cvc", "invalid_cvc", "expired_card", "invalid_expiry_month", "invalid_expiry_year", "incorrect_number", "invalid_number", "incorrect_zip":
		if pi.LastError.Method == nil || !reference(pi.LastError.Method.ID, "pm_") {
			return "", ErrMismatch
		}
		return pi.LastError.Method.ID, nil
	}
	return "", nil
}

func (s *Stripe) Lookup(ctx context.Context, a Attempt, ref string) (Observation, error) {
	_, state, err := s.readIntent(ctx, a, ref, false)
	if err != nil {
		return Observation{}, err
	}
	return Observation{ref, state, a.Amount}, nil
}

// Confirm starts a fresh, admitted card attempt. An action return cannot start another one.
func (s *Stripe) Confirm(ctx context.Context, a Attempt, ref, command, method string) error {
	if !token.MatchString(command) || !reference(method, "pm_") {
		return ErrInvalid
	}
	pi, state, err := s.readIntent(ctx, a, ref, false)
	if err != nil {
		return err
	}
	if state != AwaitingMethod || pi.PaymentMethod != "" || pi.LastError != nil {
		return ErrInvalid
	}
	return s.updateIntent(ctx, a, ref, "confirm", command, url.Values{"use_stripe_sdk": {"true"}, "payment_method": {method}})
}

// Reconfirm pins the method T6 stored at initial admission in the write as
// well as the preflight: the attached method can change between GET and POST.
func (s *Stripe) Reconfirm(ctx context.Context, a Attempt, ref, command, originalMethod string) error {
	if !token.MatchString(command) || !reference(originalMethod, "pm_") {
		return ErrInvalid
	}
	pi, state, err := s.readIntent(ctx, a, ref, false)
	if err != nil {
		return err
	}
	if state != AwaitingConfirmation {
		return ErrInvalid
	}
	if pi.PaymentMethod != originalMethod {
		return ErrMismatch
	}
	return s.updateIntent(ctx, a, ref, "confirm", command, url.Values{"use_stripe_sdk": {"true"}, "payment_method": {originalMethod}})
}

// AttachedMethod returns the method only on the already bound manual card intent.
func (s *Stripe) AttachedMethod(ctx context.Context, a Attempt, ref string) (string, State, error) {
	pi, state, err := s.readIntent(ctx, a, ref, false)
	if err != nil {
		return "", "", err
	}
	if state != RequiresAction && state != AwaitingConfirmation || !reference(pi.PaymentMethod, "pm_") || pi.LastError != nil {
		return "", "", ErrInvalid
	}
	return pi.PaymentMethod, state, nil
}

func (s *Stripe) Challenge(ctx context.Context, a Attempt, ref, originalMethod string) (string, error) {
	if !reference(originalMethod, "pm_") {
		return "", ErrInvalid
	}
	pi, state, err := s.readIntent(ctx, a, ref, false)
	if err != nil {
		return "", err
	}
	if state != RequiresAction || pi.NextAction.Type != "use_stripe_sdk" || !reference(pi.ClientSecret, ref+"_secret_") {
		return "", ErrInvalid
	}
	if pi.PaymentMethod != originalMethod {
		return "", ErrMismatch
	}
	return pi.ClientSecret, nil
}

func (s *Stripe) Cancel(ctx context.Context, a Attempt, ref, command string) error {
	if !token.MatchString(command) {
		return ErrInvalid
	}
	_, state, err := s.readIntent(ctx, a, ref, false)
	if err != nil {
		return err
	}
	switch state {
	case AwaitingMethod, AwaitingConfirmation, RequiresAction:
		return s.updateIntent(ctx, a, ref, "cancel", command, url.Values{"cancellation_reason": {"abandoned"}})
	default:
		return ErrInvalid
	}
}

func (s *Stripe) updateIntent(ctx context.Context, a Attempt, ref, operation, command string, form url.Values) error {
	var pi stripeIntent
	if err := s.post(ctx, intents+"/"+ref+"/"+operation, a.key(operation, command), form, &pi); err != nil {
		return err
	}
	if pi.ID != ref {
		return ErrMismatch
	}
	return pi.validate(a)
}

// Recover locates a lost create receipt. An empty (possibly stale) search result
// is never authority to create again, and search data itself never settles funds.
func (s *Stripe) Recover(ctx context.Context, a Attempt) (Observation, error) {
	if !s.accepts(a) {
		return Observation{}, ErrInvalid
	}
	var result struct {
		Data []struct{ ID string }
		More *bool `json:"has_more"`
	}
	q := url.Values{"query": {"metadata['merqa_attempt']:'" + a.binding() + "'"}, "limit": {"2"}}
	if err := exchange(ctx, s.transport, "GET", intents+"/search?"+q.Encode(), s.auth.Clone(), nil, &result); err != nil {
		return Observation{}, err
	}
	if len(result.Data) != 1 || result.More == nil || *result.More || !reference(result.Data[0].ID, "pi_") {
		return Observation{}, ErrUnknown
	}
	return s.Lookup(ctx, a, result.Data[0].ID)
}
