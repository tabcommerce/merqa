package payments

import (
	"context"
	"net/url"
)

const stripeAPI = "https://api.stripe.com/v1/"

type cardObject struct {
	ID, Object, Customer, Type, Usage, Status string
	Live                                      *bool  `json:"livemode"`
	Method                                    string `json:"payment_method"`
}

func (o cardObject) testObject(kind, prefix string) bool {
	return o.Live != nil && !*o.Live && o.Object == kind && reference(o.ID, prefix)
}

// Replenishment is restricted to test accounts, independently of shop settings.
func (s *Stripe) CreateRecurring(ctx context.Context, a Attempt, cmd, customer string, first bool) (string, error) {
	if a.Mode != "test" || !reference(customer, "cus_") {
		return "", ErrInvalid
	}
	return s.createIntent(ctx, a, cmd, customer, first)
}

func (s *Stripe) CreateTestCustomer(ctx context.Context, contract string) (string, error) {
	if s.merchant.Mode != "test" || !token.MatchString(contract) {
		return "", ErrInvalid
	}
	var o cardObject
	key := digest([]string{"replenishment-customer", digest(s.merchant), contract})
	if err := s.post(ctx, stripeAPI+"customers", key, url.Values{"description": {"Merqa sandbox"}}, &o); err != nil {
		return "", err
	}
	if !o.testObject("customer", "cus_") {
		return "", ErrMismatch
	}
	return o.ID, nil
}

func (s *Stripe) VerifyTestCard(ctx context.Context, customer, method string) error {
	if s.merchant.Mode != "test" || !reference(customer, "cus_") || !reference(method, "pm_") {
		return ErrInvalid
	}
	var card cardObject
	if err := exchange(ctx, s.transport, "GET", stripeAPI+"payment_methods/"+method, s.auth.Clone(), nil, &card); err != nil {
		return err
	}
	if !card.testObject("payment_method", "pm_") || card.ID != method || card.Customer != customer || card.Type != "card" {
		return ErrMismatch
	}
	return nil
}

// ReplaceTestCard returns only a successful, server-read SetupIntent and
// its attached card. A challenge or lost receipt keeps the old binding.
func (s *Stripe) ReplaceTestCard(ctx context.Context, cmd, customer, method string) (string, string, error) {
	if s.merchant.Mode != "test" || !token.MatchString(cmd) || !reference(customer, "cus_") || !reference(method, "pm_") {
		return "", "", ErrInvalid
	}
	var setup, read cardObject
	form := url.Values{"customer": {customer}, "allowed_payment_method_types[]": {"card"}, "payment_method": {method}, "usage": {"off_session"}, "confirm": {"true"}}
	if err := s.post(ctx, stripeAPI+"setup_intents", digest([]string{"replenishment-setup", digest(s.merchant), cmd, customer, method}), form, &setup); err != nil {
		return "", "", err
	}
	if !setup.testObject("setup_intent", "seti_") || setup.Customer != customer {
		return "", "", ErrMismatch
	}
	if err := exchange(ctx, s.transport, "GET", stripeAPI+"setup_intents/"+setup.ID, s.auth.Clone(), nil, &read); err != nil {
		return "", "", err
	}
	if !read.testObject("setup_intent", "seti_") || read.ID != setup.ID || read.Customer != customer || read.Status != "succeeded" || read.Usage != "off_session" || read.Method != setup.Method {
		return "", "", ErrMismatch
	}
	if err := s.VerifyTestCard(ctx, customer, read.Method); err != nil {
		return "", "", err
	}
	return read.ID, read.Method, nil
}

// ConfirmRecurring runs the caller's durable admission after provider
// preflight. The callback must commit and release locks before it returns.
func (s *Stripe) ConfirmRecurring(ctx context.Context, a Attempt, ref, cmd, customer, method string, offSession bool, admit func() error) error {
	if a.Mode != "test" || !s.accepts(a) || !token.MatchString(cmd) || !reference(customer, "cus_") || !reference(method, "pm_") || admit == nil {
		return ErrInvalid
	}
	pi, state, err := s.readIntent(ctx, a, ref, false)
	if err != nil {
		return err
	}
	if state != AwaitingMethod || pi.LastError != nil || pi.PaymentMethod != "" || pi.Customer != customer || !validFuture(pi.Future, offSession) {
		return ErrMismatch
	}
	form := url.Values{"payment_method": {method}}
	if offSession {
		if err := s.VerifyTestCard(ctx, customer, method); err != nil {
			return err
		}
		form.Set("off_session", "true")
	} else {
		form.Set("use_stripe_sdk", "true")
	}
	if err := admit(); err != nil {
		return err
	}
	return s.updateIntent(ctx, a, ref, "confirm", cmd, form)
}

func validFuture(future string, offSession bool) bool {
	if offSession {
		return future == ""
	}
	return future == "off_session"
}

// LookupRecurring verifies the original account, attempt, amount, customer
// and tender on every poll. Never trust a confirmation response for capture.
func (s *Stripe) LookupRecurring(ctx context.Context, a Attempt, ref, customer, method string, offSession bool) (Observation, string, error) {
	if a.Mode != "test" || !reference(customer, "cus_") || offSession && !reference(method, "pm_") {
		return Observation{}, "", ErrInvalid
	}
	pi, state, err := s.readIntent(ctx, a, ref, false)
	if err != nil {
		return Observation{}, "", err
	}
	if pi.Customer != customer || !validFuture(pi.Future, offSession) {
		return Observation{}, "", ErrMismatch
	}
	observed := pi.PaymentMethod
	if state == AwaitingMethod && pi.LastError != nil && pi.LastError.Method != nil {
		observed = pi.LastError.Method.ID
		if pi.LastError.Code == "authentication_required" && offSession {
			state = AuthenticationRefused
		}
	}
	if (state != AwaitingMethod && state != Canceled || observed != "") && (!reference(observed, "pm_") || method != "" && observed != method) {
		return Observation{}, "", ErrMismatch
	}
	return Observation{ref, state, a.Amount}, observed, nil
}

// AuthenticationRefused distinguishes a card requiring on-session
// verification from a PaymentIntent already carrying a client challenge.
const AuthenticationRefused State = "authentication_required"

func authenticationRefusal(pi stripeIntent, method string) bool {
	return pi.LastError != nil && pi.LastError.Code == "authentication_required" && pi.LastError.Method != nil && pi.LastError.Method.ID == method
}

func (s *Stripe) ContinueRecurring(ctx context.Context, a Attempt, ref, cmd, customer, method string, offSession bool, admit func() error) error {
	if a.Mode != "test" || !token.MatchString(cmd) || !reference(customer, "cus_") || !reference(method, "pm_") || admit == nil {
		return ErrInvalid
	}
	pi, state, err := s.readIntent(ctx, a, ref, false)
	if err != nil {
		return err
	}
	if pi.Customer != customer || !validFuture(pi.Future, offSession) || !(state == AwaitingConfirmation && pi.PaymentMethod == method || offSession && state == AwaitingMethod && authenticationRefusal(pi, method)) {
		return ErrMismatch
	}
	if err := admit(); err != nil {
		return err
	}
	return s.updateIntent(ctx, a, ref, "confirm", cmd, url.Values{"use_stripe_sdk": {"true"}, "payment_method": {method}})
}

// MissingRecurringReads is a non-mutating preflight. The sandbox test
// separately verifies creation and confirmation with the restricted key.
func (s *Stripe) MissingRecurringReads(ctx context.Context) ([]string, error) {
	if s.merchant.Mode != "test" {
		return nil, ErrInvalid
	}
	var missing []string
	for _, resource := range []string{"customers", "payment_intents", "setup_intents", "payment_methods"} {
		endpoint, kind := resource+"?limit=1", "list"
		if resource == "payment_methods" {
			endpoint, kind = resource+"/pm_card_visa", "payment_method"
		}
		var obj struct{ Object string }
		err := exchange(ctx, s.transport, "GET", stripeAPI+endpoint, s.auth.Clone(), nil, &obj)
		if err == ErrUnauthorized {
			missing = append(missing, resource)
			continue
		}
		if err != nil {
			return nil, err
		}
		if obj.Object != kind {
			return nil, ErrMismatch
		}
	}
	return missing, nil
}
