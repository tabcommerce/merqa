package shipping

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"

	labels "tabcommerce.io/platform/shippinglabels"
)

// pickupState models a stale carrier connection.
type pickupState struct{ state Pickup }

func (p *pickupState) read(context.Context, uuid.UUID) (Pickup, error) { return p.state, nil }

func readyPickup() Pickup {
	return Pickup{State: PickupReady, ProviderName: "Sendcloud", Carriers: []PickupCarrier{
		{Code: "dhl", Name: "DHL", Countries: []string{"AT", "DE"}},
		{Code: "dpd", Name: "DPD", Countries: []string{"DE"}},
	}}
}

// withPickup supplies a previously active carrier configuration.
func withPickup(t *testing.T, state Pickup) (*harness, *pickupState) {
	h := newHarness(t)
	reader := &pickupState{state: state}
	h.svc.deps.Pickup = reader.read
	return h, reader
}

func pickupOption(version string, n int, carriers ...string) Mutation {
	delivery := DeliveryPickupPoint
	return Mutation{Version: version, Key: key(n), MarketID: "us", Enabled: flag(true), Title: "Pickup point", Delivery: &delivery, Carriers: carriers,
		Rates: []Rate{{ID: "base", Type: "flat", Cost: "3.90"}}}
}

// taxRate adds a tax rate of the store for a country and a state ("" for either: every one).
func (h *harness) taxRate(country, state string) {
	h.t.Helper()
	h.exec(`INSERT INTO commerce.tax_rates ( country_code, state_code, tax_class, name, rate, priority, compound, shipping, position)
		VALUES ( $1, $2, '', 'Tax', 5, 1, false, true, 1)`, country, state)
}

func TestPickupOptionsRemainUnavailable(t *testing.T) {
	h, _ := withPickup(t, readyPickup())
	_, err := h.svc.Change(h.ctx, h.actor, ActionSaveOption, pickupOption("0", 1, "dpd", "dhl"))
	var refused *PickupUnavailableError
	if !errors.As(err, &refused) || h.get().Version != "0" {
		t.Fatalf("accepted a pickup option: %v", err)
	}
	h = newHarness(t)
	if p := h.get().Pickup; p.State != PickupNotInstalled || p.Carriers == nil || p.StateTaxCountries == nil || p.ProviderName != "" {
		t.Fatalf("pickup state: %+v", p)
	}
	s := h.change(ActionSaveOption, express("0", 2))
	if o := s.Options[0]; o.Delivery != DeliveryAddress || o.Carriers == nil || len(o.Carriers) > 0 || o.PickupStatus != "" {
		t.Fatalf("address option: %+v", o)
	}
}

func TestAddressValidation(t *testing.T) {
	refusals := map[string]struct {
		in    func(version string) Mutation
		field string
	}{
		"carriers on an address option": {func(v string) Mutation {
			m := express(v, 14)
			address := DeliveryAddress
			m.Delivery, m.Carriers = &address, []string{"dhl"}
			return m
		}, "carriers"},
		"carriers without delivery": {func(v string) Mutation { m := express(v, 15); m.Carriers = []string{"dhl"}; return m }, "carriers"},
		"unknown delivery": {func(v string) Mutation {
			m := express(v, 16)
			kind := "locker"
			m.Delivery = &kind
			return m
		}, "delivery"},
	}
	for name, tc := range refusals {
		t.Run(name, func(t *testing.T) {
			_, err := clean(ActionSaveOption, tc.in("0"))
			var bad *InvalidError
			if !errors.As(err, &bad) || bad.Field != tc.field {
				t.Fatalf("err = %v, want invalid %s", err, tc.field)
			}
		})
	}
}

// Countries where the store's tax depends on a state no pickup point's postcode tells come from the store's own
// tax rates (pickup-points.md "Tax"): sorted, an empty list (never null) without such rates, whatever the app reports.
func TestPickupStateTaxCountriesFromTaxRates(t *testing.T) {
	h, reader := withPickup(t, readyPickup())
	// A rate for a whole country says nothing about states.
	h.taxRate("FR", "")
	if got := h.get().Pickup; got.StateTaxCountries == nil || len(got.StateTaxCountries) != 0 || got.StateTaxAnywhere {
		t.Fatalf("without tax by state: %+v", got)
	}
	// Spain, the United States and Canada tell the state by the postcode: they are never listed.
	for _, rate := range [][2]string{{"IT", "MI"}, {"DE", "BY"}, {"DE", "BE"}, {"US", "CA"}, {"ES", "M"}, {"CA", "ON"}} {
		h.taxRate(rate[0], rate[1])
	}
	if got := h.get().Pickup; !slices.Equal(got.StateTaxCountries, []string{"DE", "IT"}) || got.StateTaxAnywhere {
		t.Fatalf("state_tax_countries = %v (anywhere %v), want [DE IT]", got.StateTaxCountries, got.StateTaxAnywhere)
	}
	// The app's own state does not hide it: the editor shows it with the carriers whenever there are some.
	reader.state = Pickup{State: PickupNotInstalled, Carriers: []PickupCarrier{}}
	if got := h.get().Pickup.StateTaxCountries; !slices.Equal(got, []string{"DE", "IT"}) {
		t.Fatalf("not installed: state_tax_countries = %v", got)
	}
	// A rate with a region and no country applies wherever the store ships (the United States and Canada, which
	// tell the state): the editor says so.
	h.taxRate("", "XX")
	if got := h.get().Pickup; !got.StateTaxAnywhere || !slices.Equal(got.StateTaxCountries, []string{"DE", "IT"}) {
		t.Fatalf("a rate without a country: %+v", got)
	}
	h.exec(`UPDATE commerce.store_settings SET checkout_settings = '{"general":{"ship_to":"specific","ship_countries":"[\"US\",\"FR\"]"}}' WHERE true`)
	if got := h.get().Pickup; !got.StateTaxAnywhere || !slices.Equal(got.StateTaxCountries, []string{"DE", "FR", "IT"}) {
		t.Fatalf("a rate without a country, shipping to France: %+v", got)
	}
	// Tax by state matters only while tax follows the shipping address.
	h.exec(`UPDATE commerce.store_settings SET tax_based_on = 'base' WHERE true`)
	if got := h.get().Pickup; len(got.StateTaxCountries) != 0 || got.StateTaxAnywhere {
		t.Fatalf("tax based on the store address: %+v", got)
	}
}

func historicalConnection(t *testing.T, h *harness, s *LabelService) labels.Credential {
	t.Helper()
	c := labels.Credential{Provider: "sendcloud", Mode: "test", Key: "public\nsecret"}
	raw, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	box, err := s.keys.Public().Seal(raw)
	if err != nil {
		t.Fatal(err)
	}
	h.exec(`INSERT INTO shipping_provider_connections(provider, sealed_credentials, sealing_key_id, verified_at, settings)
		VALUES ('sendcloud', $1, 'test', now(), '{"mode":"test"}')`, box)
	return c
}

func TestSendcloudCannotBeConfiguredOrQuoted(t *testing.T) {
	h, s, f := labelHarness(t)
	historicalConnection(t, h, s)
	if rows, err := s.Connections(h.ctx); err != nil || len(rows) != 1 || rows[0].Provider != "shippo" {
		t.Errorf("connections %+v %v", rows, err)
	}
	var problem *labels.Problem
	if _, err := s.Configure(h.ctx, "sendcloud", &ProviderCredentials{}); !errors.As(err, &problem) || problem.Code != "invalid_provider" {
		t.Errorf("configure: %v", err)
	}
	if _, err := s.Rates(h.ctx, 10, RatesInput{Provider: "sendcloud"}); !errors.As(err, &problem) || problem.Code != "invalid_provider" || f.shipment.To.Country != "" {
		t.Errorf("quote: %v", err)
	}
}

func TestOldSendcloudQuoteCannotBuyLabel(t *testing.T) {
	h, s, f := labelHarness(t)
	c := historicalConnection(t, h, s)
	in := quoteForTest(t, s)
	q, err := s.readQuote(h.ctx, in.RateID)
	if err != nil {
		t.Fatal(err)
	}
	in.Provider = "sendcloud"
	body, _ := json.Marshal(in.RatesInput)
	q.Provider, q.InputDigest, q.Receipt.CredentialID = in.Provider, sha256.Sum256(body), c.ID()
	_, q.Verified, err = s.credential(h.ctx, in.Provider)
	if err != nil {
		t.Fatal(err)
	}
	in.RateID = s.sign(q)
	var problem *labels.Problem
	if _, err = s.Purchase(h.ctx, 10, in); !errors.As(err, &problem) || problem.Code != "invalid_provider" || f.buys.Load() != 0 {
		t.Fatalf("purchase: %v, carrier calls: %d", err, f.buys.Load())
	}
	if rows, err := s.ListLabels(h.ctx, 10); err != nil || len(rows) != 0 {
		t.Fatalf("purchase created a claim: %+v %v", rows, err)
	}
}

func (*fakeCarrier) Document(_ context.Context, key string, r labels.Receipt) ([]byte, error) {
	if key != "public\nsecret" || r.ServicePoint == nil || r.ServicePoint.ID != "42" || r.TransactionID != "saved" {
		return nil, errors.New("incorrect historical receipt")
	}
	return []byte("%PDF-document"), nil
}

func TestPickupOrderLabelDestination(t *testing.T) {
	h, s, f := labelHarness(t)
	c := historicalConnection(t, h, s)
	h.exec(`UPDATE commerce.orders SET shipping_address='{"company":"Station","country":"US","address_1":"Station street"}',
 pickup_point='{"provider":"sendcloud","id":"42","carrier":"dhl","type":"shop","recipient":{"country":"US","address_1":"Home street"}}' WHERE id=10`)
	var problem *labels.Problem
	if _, err := s.Rates(h.ctx, 10, RatesInput{Provider: "shippo"}); !errors.As(err, &problem) || problem.Code != "provider_without_points" || f.shipment.To.Country != "" {
		t.Fatalf("Shippo must not quote a historical pickup destination: %v", err)
	}
	r := labels.Receipt{OrderID: 10, CredentialID: c.ID(), State: "purchased", TransactionID: "saved", ServicePoint: &labels.ServicePoint{ID: "42", Carrier: "dhl"}}
	raw, err := r.Stored()
	if err != nil {
		t.Fatal(err)
	}
	h.exec(`INSERT INTO commerce.shipping_labels(id,order_id,provider,idempotency_key,attempt,status,carrier,service,receipt)
		VALUES (50,10,'sendcloud','saved',1,'purchased','dhl','shop',$1)`, raw)
	if rows, err := s.ListLabels(h.ctx, 10); err != nil || len(rows) != 1 || rows[0].Provider != "sendcloud" {
		t.Fatalf("historical labels %+v %v", rows, err)
	}
	if pdf, err := s.Document(h.ctx, 50); err != nil || string(pdf) != "%PDF-document" {
		t.Fatalf("historical document: %v", err)
	}
	if out, err := s.Void(h.ctx, 50); err != nil || out.Status != "voided" || f.voids.Load() != 1 {
		t.Fatalf("historical void %+v %v", out, err)
	}
	if out, err := s.Configure(h.ctx, "sendcloud", nil); err != nil || out.Connected || out.Provider != "sendcloud" {
		t.Fatalf("historical disconnect %+v %v", out, err)
	}
}
