package payments

import (
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"testing"
)

// This flag is deliberately unavailable to the server, even in test mode.
var replenishmentSandbox = flag.Bool("replenishment-sandbox", false, "create synthetic Stripe test objects")

func TestStripeReplenishmentSandbox(t *testing.T) {
	if !*replenishmentSandbox {
		t.Skip("explicit sandbox run only")
	}
	err := probeReplenishment(t.Context(), os.Getenv("MERQA_STRIPE_TEST_ACCOUNT"), os.Getenv("MERQA_STRIPE_TEST_KEY"), rand.Text(), nil, t.Log)
	if err != nil {
		t.Fatal(err)
	}
}

type probeObject struct {
	ID, Object, Customer, Type, Usage, Status string
	Live                                      *bool  `json:"livemode"`
	Method                                    string `json:"payment_method"`
}

func (o probeObject) testObject(kind, prefix string) bool {
	return o.Live != nil && !*o.Live && o.Object == kind && reference(o.ID, prefix)
}

const probeAPI = "https://api.stripe.com/v1/"

func probeReplenishment(ctx context.Context, account, key, run string, transport http.RoundTripper, log func(...any)) error {
	m := Merchant{Store: "sandbox", Source: "native", Mode: "test", Provider: "stripe", Generation: 1, Account: account}
	s, err := NewStripeRestricted(ctx, m, key, transport)
	if err != nil {
		return fmt.Errorf("account read: %w", err)
	}
	log("restricted test account verified", stripeVersion)
	if err := probeReads(ctx, s, log); err != nil {
		return err
	}
	var customer probeObject
	if err := s.post(ctx, probeAPI+"customers", digest([2]string{run, "customer"}), url.Values{"description": {"Merqa sandbox"}}, &customer); err != nil {
		return fmt.Errorf("customer create: %w", err)
	}
	if !customer.testObject("customer", "cus_") {
		return ErrMismatch
	}
	a := Attempt{Merchant: m, Checkout: run, Revision: 1, Number: 1, Amount: Money{Minor: 3599, Currency: "USD"}}
	first, err := probePayment(ctx, s, a, customer.ID, "pm_card_visa", true, false)
	if err != nil {
		return fmt.Errorf("first purchase: %w", err)
	}
	if err := probeCard(ctx, s, customer.ID, first); err != nil {
		return fmt.Errorf("saved method read: %w", err)
	}
	log("first payment captured and card attached")
	var setup, read probeObject
	form := url.Values{"customer": {customer.ID}, "allowed_payment_method_types[]": {"card"}, "payment_method": {"pm_card_mastercard"}, "usage": {"off_session"}, "confirm": {"true"}}
	if err := s.post(ctx, probeAPI+"setup_intents", a.key("setup", run), form, &setup); err != nil {
		return fmt.Errorf("setup create: %w", err)
	}
	if !setup.testObject("setup_intent", "seti_") || setup.Customer != customer.ID {
		return ErrMismatch
	}
	if err := exchange(ctx, transport, "GET", probeAPI+"setup_intents/"+setup.ID, s.auth.Clone(), nil, &read); err != nil {
		return fmt.Errorf("setup read: %w", err)
	}
	if !read.testObject("setup_intent", "seti_") || read.ID != setup.ID || read.Customer != customer.ID || read.Status != "succeeded" || read.Usage != "off_session" || read.Method != setup.Method || read.Method == first {
		return ErrMismatch
	}
	if err := probeCard(ctx, s, customer.ID, read.Method); err != nil {
		return fmt.Errorf("replacement method read: %w", err)
	}
	log("replacement card attached to same customer")
	a.Checkout = run + "-renewal"
	if _, err := probePayment(ctx, s, a, customer.ID, read.Method, false, false); err != nil {
		return fmt.Errorf("off-session: %w", err)
	}
	log("off-session payment captured on replacement card")
	a.Checkout = run + "-challenge"
	if _, err := probePayment(ctx, s, a, customer.ID, "pm_card_authenticationRequired", false, true); err != nil {
		return fmt.Errorf("authentication: %w", err)
	}
	log("authentication required on original intent")
	return nil
}

func probeCard(ctx context.Context, s *Stripe, customer, method string) error {
	if !reference(method, "pm_") {
		return ErrMismatch
	}
	var card probeObject
	if err := exchange(ctx, s.transport, "GET", probeAPI+"payment_methods/"+method, s.auth.Clone(), nil, &card); err != nil {
		return err
	}
	if !card.testObject("payment_method", "pm_") || card.ID != method || card.Customer != customer || card.Type != "card" {
		return ErrMismatch
	}
	return nil
}

type probeIntent struct {
	stripeIntent
	Customer string
	Future   string `json:"setup_future_usage"`
}

func probePayment(ctx context.Context, s *Stripe, a Attempt, customer, method string, save, challenge bool) (string, error) {
	if a.Mode != "test" || !s.accepts(a) {
		return "", ErrInvalid
	}
	form := url.Values{"customer": {customer}, "amount": {fmt.Sprint(a.Amount.Minor)}, "currency": {"usd"}, "confirmation_method": {"manual"}, "capture_method": {"automatic"}, "allowed_payment_method_types[]": {"card"}, "metadata[merqa_attempt]": {a.binding()}}
	if save {
		form.Set("setup_future_usage", "off_session")
	}
	var created probeIntent
	if err := s.post(ctx, intents, a.key("create", a.Checkout), form, &created); err != nil {
		return "", fmt.Errorf("intent create: %w", err)
	}
	if created.validate(a) != nil || created.Customer != customer {
		return "", ErrMismatch
	}
	endpoint := intents + "/" + created.ID
	lookup := func() (probeIntent, error) {
		var pi probeIntent
		if err := exchange(ctx, s.transport, "GET", endpoint, s.auth.Clone(), nil, &pi); err != nil {
			return pi, fmt.Errorf("intent read: %w", err)
		}
		if pi.ID != created.ID || pi.validate(a) != nil || pi.Customer != customer || pi.Received == nil || pi.Future != form.Get("setup_future_usage") {
			return pi, ErrMismatch
		}
		return pi, nil
	}
	before, err := lookup()
	if err != nil {
		return "", err
	}
	if before.Status != "requires_payment_method" || before.PaymentMethod != "" || before.LastError != nil || *before.Received != 0 {
		return "", ErrMismatch
	}
	confirm := url.Values{"payment_method": {method}}
	if !save {
		confirm.Set("off_session", "true")
	}
	// A 402 or a lost response cannot resolve this attempt. Only read the
	// already known object, never send another confirmation.
	err = s.post(ctx, endpoint+"/confirm", a.key("confirm", a.Checkout), confirm, &stripeIntent{})
	if errors.Is(err, ErrUnauthorized) {
		return "", fmt.Errorf("intent confirm: %w", err)
	}
	after, err := lookup()
	if err != nil {
		return "", err
	}
	if challenge {
		if *after.Received == 0 && ((after.Status == "requires_action" && reference(after.PaymentMethod, "pm_")) || (after.Status == "requires_payment_method" && after.LastError != nil && after.LastError.Code == "authentication_required" && after.LastError.Method != nil && reference(after.LastError.Method.ID, "pm_"))) {
			return "", nil
		}
		return "", ErrMismatch
	}
	if after.Status != "succeeded" || *after.Received != a.Amount.Minor || !reference(after.PaymentMethod, "pm_") || (!save && after.PaymentMethod != method) {
		return "", ErrMismatch
	}
	return after.PaymentMethod, nil
}

// Read permission alone never implies that the corresponding write will work.
func probeReads(ctx context.Context, s *Stripe, log func(...any)) error {
	var failures []error
	for _, resource := range []string{"customers", "payment_intents", "setup_intents", "payment_methods"} {
		endpoint := resource + "?limit=1"
		kind := "list"
		if resource == "payment_methods" {
			endpoint = resource + "/pm_card_visa"
			kind = "payment_method"
		}
		var result struct{ Object string }
		if err := exchange(ctx, s.transport, "GET", probeAPI+endpoint, s.auth.Clone(), nil, &result); err != nil {
			failures = append(failures, fmt.Errorf("%s read: %w", resource, err))
		} else if result.Object != kind {
			return ErrMismatch
		} else {
			log(resource, "read verified")
		}
	}
	return errors.Join(failures...)
}
