package discounts

import (
	"reflect"
	"testing"
	"time"

	"tabcommerce.io/domain/commerce/pricing"
	"tabcommerce.io/platform/pgtest"
)

func TestSimulateMatchesQuoteAndWritesNothing(t *testing.T) {
	definition := pricing.Definition{Version: 1, Action: pricing.Action{Kind: "percent", BasisPoints: 1250}}
	cart := SimulationCart{Currency: "EUR", Lines: []SimulationLine{{BaseMinor: 1200, Quantity: 1}}}
	got, err := simulationService(t).Simulate(t.Context(), "", cart, []SimulationRule{{ID: 7, Revision: 3, Definition: definition}})
	if err != nil {
		t.Fatal(err)
	}
	compiled, err := pricing.CompileDefinition([]byte(`{"version":1,"action":{"kind":"percent","basis_points":1250}}`))
	if err != nil {
		t.Fatal(err)
	}
	want, err := pricing.QuoteDiscounts(pricing.DiscountSnapshot{Currency: "EUR", Lines: []pricing.DiscountLine{{BaseMinor: 1200, Quantity: 1}}}, []pricing.DiscountRule{{ID: 7, Revision: 3, Definition: compiled}})
	if err != nil || len(got.Allocations) != 1 || want[0].RuleID != got.Allocations[0].RuleID || want[0].Revision != got.Allocations[0].Revision || !reflect.DeepEqual(want[0].LineMinor, got.Allocations[0].LineMinor) {
		t.Fatalf("quote %+v, simulate %+v: %v", want, got, err)
	}
}

func TestSimulationReturnsExpandedGiftAndRuleOutcomes(t *testing.T) {
	in := SimulationCart{Currency: "USD", Lines: []SimulationLine{{Variant: 1, Quantity: 3, BaseMinor: 300}}, ActionFacts: SimulationActionFacts{Gifts: []SimulationGift{{Variant: 9, UnitMinor: new(int64(70)), Available: new(int64(1))}}}}
	r := SimulationRule{ID: 1, Revision: 3, Combinable: true, Definition: pricing.Definition{Version: 2, Action: pricing.Action{Kind: "gift_loop", Buy: 2, Get: 2, GiftVariant: 9}}}
	missed := SimulationRule{ID: 2, Revision: 1, Combinable: true, Definition: pricing.Definition{Version: 1, Action: pricing.Action{Kind: "percent", BasisPoints: 50}, Condition: &pricing.Condition{Kind: "currency", Mode: "any", Values: []string{"EUR"}}}}
	db := pgtest.Pool(t)
	pgtest.Store(t, db)
	q, err := New(Deps{DB: db}).Simulate(t.Context(), "", in, []SimulationRule{r, missed})
	if err != nil {
		t.Fatal(err)
	}
	if len(q.Cart.Lines) != 2 || q.Cart.Lines[1].Variant != 9 || q.GiftLines[1] != 1 || q.Shortfalls[1] != 1 || q.Occupied[1][0] != 2 || q.TotalMinor != 70 || q.Outcomes[0].AffectedQuantity != 3 || q.Outcomes[1].Reason != "no_qualifying_benefit" {
		t.Fatalf("quote %+v", q)
	}
}

func TestSimulationReportsExclusiveAndShippingOutcomes(t *testing.T) {
	cart := SimulationCart{Currency: "EUR", Lines: []SimulationLine{{BaseMinor: 1200, Quantity: 4}}, ShippingMinor: new(int64(30))}
	candidates := []SimulationRule{
		{ID: 1, Combinable: true, ExclusiveGroup: "coupon", Definition: pricing.Definition{Version: 1, Action: pricing.Action{Kind: "fixed", AmountMinor: 50}}},
		{ID: 2, Combinable: true, ExclusiveGroup: "coupon", Definition: pricing.Definition{Version: 1, Action: pricing.Action{Kind: "fixed", AmountMinor: 100}}},
		{ID: 3, Combinable: true, Definition: pricing.Definition{Version: 1, Action: pricing.Action{Kind: "free_shipping"}}},
	}
	q, err := simulationService(t).Simulate(t.Context(), "", cart, candidates)
	want := []SimulationOutcome{
		{RuleID: 1, Reason: "exclusive_group"},
		{RuleID: 2, Applied: true, Reason: "applied", AffectedQuantity: 4},
		{RuleID: 3, Applied: true, Reason: "applied"},
	}
	if err != nil || q.TotalMinor != 130 || !reflect.DeepEqual(q.Outcomes, want) {
		t.Fatalf("got %+v (%v), want outcomes %+v", q, err, want)
	}
}

func TestSimulationExplainsDisplacedUnitsAndExclusiveRule(t *testing.T) {
	cart := SimulationCart{Currency: "EUR", Lines: []SimulationLine{{Variant: 1, BaseMinor: 120, Quantity: 2}}}
	bundle := SimulationRule{ID: 1, Combinable: true, Definition: pricing.Definition{Version: 2, Action: pricing.Action{Kind: "bundle", Components: []pricing.BundleComponent{{Variant: 1, Quantity: 2}}, AmountMinor: 20}}}
	other := bundle
	other.ID = 2
	single := SimulationRule{ID: 3, Definition: pricing.Definition{Version: 1, Action: pricing.Action{Kind: "fixed", AmountMinor: 10}}}
	q, err := simulationService(t).Simulate(t.Context(), "", cart, []SimulationRule{bundle, other, single})
	if err != nil || len(q.Outcomes) != 3 || q.Outcomes[1].Reason != "qualifying_units_occupied" || q.Outcomes[2].Reason != "non_combinable" {
		t.Fatalf("got %+v (%v)", q, err)
	}
}

func simulationService(t *testing.T) *Service {
	t.Helper()
	db := pgtest.Pool(t)
	pgtest.Store(t, db)
	return New(Deps{DB: db})
}

func TestSimulationSettlesSimpleProductsAtBillingAddress(t *testing.T) {
	s := simulationService(t)
	_, err := s.deps.DB.Exec(t.Context(), `
 INSERT INTO commerce.store_settings(currency,price_decimals,base_country,tax_based_on) VALUES('USD',2,'CA','billing');
 INSERT INTO commerce.products(id,title,slug,product_kind,status,online_store,vendor,tax_status,tax_class) VALUES
 (710,'Taxed','taxed','simple','active',true,'taxed','taxable','high'),
 (711,'Exempt','exempt','simple','active',true,'exempt','none','');
 INSERT INTO commerce.tax_rates(country_code,state_code,postcode_pattern,city_pattern,tax_class,name,rate,priority,compound,shipping,position)
 VALUES('US','TX','73301','Austin','high','city tax',20,1,false,false,0);`)
	if err != nil {
		t.Fatal(err)
	}
	in := SimulationCart{Currency: "USD", Lines: []SimulationLine{{ProductID: 710, Quantity: 1, BaseMinor: 1000}, {ProductID: 711, Quantity: 1, BaseMinor: 1000}}, ShippingAddress: &SimulationAddress{Country: "CA"}, BillingAddress: &SimulationAddress{Country: "us", State: "tx", City: "Austin", Postcode: "73301"}}
	snapshot := pricing.DiscountSnapshot{Currency: in.Currency, Lines: []pricing.DiscountLine{{ProductID: 710, Quantity: 1, BaseMinor: 1000}, {ProductID: 711, Quantity: 1, BaseMinor: 1000}}}
	quote := func() int64 {
		t.Helper()
		p, err := s.simulationPricing(t.Context(), "", in, &snapshot, nil)
		if err != nil {
			t.Fatal(err)
		}
		result, err := p.settle(pricing.ActionQuote{Cart: snapshot, Allocations: []pricing.DiscountAllocation{{RuleID: 1, LineMinor: []int64{100, 0}}}})
		if err != nil {
			t.Fatal(err)
		}
		return result.Total
	}
	if due := quote(); due != 2080 {
		t.Fatalf("billing tax due = %d, want 2080", due)
	}
	in.BillingAddress.Postcode = "10001"
	if due := quote(); due != 1900 {
		t.Fatalf("other postcode due = %d, want 1900", due)
	}
	result, err := s.Simulate(t.Context(), "", in, nil)
	if err != nil || len(result.Cart.Lines) != 2 || result.Cart.Lines[0].ProductID != 710 || result.Cart.Lines[0].VariantID != 0 || result.Cart.Lines[0].Vendor != "taxed" {
		t.Fatalf("simple product snapshot %+v: %v", result, err)
	}
}

func TestHypotheticalGiftSurplusCanShip(t *testing.T) {
	s := simulationService(t)
	_, err := s.deps.DB.Exec(t.Context(), `
 INSERT INTO commerce.store_settings(currency,price_decimals,manage_stock_enabled) VALUES ('USD',2,true);
 INSERT INTO store_markets(markets) VALUES ('[{"id":"us","primary":true,"active":true,"countries":["US"],"currency":"USD","currency_decimals":2,"rate":"1","rounding":"none"}]');
 INSERT INTO shipping_options(market_id,position,enabled,title,rates) VALUES ('us',0,true,'Flat','[{"id":"flat","type":"flat","cost":"3"}]');
 INSERT INTO commerce.products(id,title,slug,product_kind,status,online_store,manage_stock) VALUES (710,'Gift','gift','variable','active',true,true);
 INSERT INTO commerce.product_variants(id,product_id,title,regular_price,status) VALUES (711,710,'One',5,'publish');
 INSERT INTO commerce.stock_locations(location_id,rank,active,fulfills_online) VALUES (11,11,true,true);
 INSERT INTO commerce.stock_owners(owner_id) VALUES(710);
 INSERT INTO commerce.stock_balances(owner_id,location_id,quantity) VALUES(710,11,0);`)
	if err != nil {
		t.Fatal(err)
	}
	// Both alternatives have a delivery charge even though the gift is only
	// in stock in the hypothetical snapshot. Treating its failed physical route
	// as free delivery would incorrectly beat the one-cent merchandise discount.
	in := SimulationCart{Currency: "USD", Lines: []SimulationLine{{Quantity: 1, BaseMinor: 1000}}, ActionFacts: SimulationActionFacts{Zone: "US", Gifts: []SimulationGift{{Variant: 711, Available: new(int64(1))}}}}
	gift := SimulationRule{ID: 1, Revision: 1, ExclusiveGroup: "choice", Combinable: true, Definition: pricing.Definition{Version: 2, Action: pricing.Action{Kind: "gift_loop", Buy: 1, Get: 1, GiftVariant: 711}}}
	cent := SimulationRule{ID: 2, Revision: 1, ExclusiveGroup: "choice", Combinable: true, Definition: pricing.Definition{Version: 1, Action: pricing.Action{Kind: "fixed", AmountMinor: 1}}}
	result, err := s.Simulate(t.Context(), "", in, []SimulationRule{gift, cent})
	if err != nil || len(result.Allocations) != 1 || result.Allocations[0].RuleID != 2 || result.Cart.ShippingMinor != 300 {
		t.Fatalf("quote %+v, error %v", result, err)
	}
}

func TestSimulationChecksExpressionsAgainstExplicitFacts(t *testing.T) {
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	c := SimulationCart{Currency: "USD", At: &now, Customer: &SimulationCustomer{LoggedIn: true, OrderCount: 2, TotalSpentMinor: 600}, Lines: []SimulationLine{{ProductID: 2, Variant: 3, BaseMinor: 300, Quantity: 1, ProductTags: []string{}}}}
	definition := pricing.Definition{Version: 1, Action: pricing.Action{Kind: "fixed", AmountMinor: 50}}
	expr := "cart.lines[0].product_id == 2 && customer.order_count == 2 && customer.total_spent_minor == 600 && market == 'us' && now.getFullYear() == 2030"
	bad := "cart.lines[42].quantity > 0"
	rules := []SimulationRule{{ID: 1, Definition: definition, Combinable: true, Expression: &expr}, {ID: 2, Definition: definition, Combinable: true, Expression: &bad}}
	s := simulationService(t)
	if _, err := s.deps.DB.Exec(t.Context(), `INSERT INTO store_markets(markets) VALUES ('[{"id":"us","primary":true,"active":true,"countries":["US"],"currency":"USD","currency_decimals":2,"rate":"1","rounding":"none"}]')`); err != nil {
		t.Fatal(err)
	}
	q, err := s.Simulate(t.Context(), "", c, rules)
	if err != nil || len(q.Allocations) != 1 || q.Allocations[0].RuleID != 1 || q.Outcomes[1].Applied {
		t.Fatalf("quote %+v, %v", q, err)
	}
}

func TestVolumePricingCountsOnlySelectedItems(t *testing.T) {
	s := simulationService(t)
	_, err := s.deps.DB.Exec(t.Context(), `
 INSERT INTO commerce.store_settings(currency,price_decimals) VALUES('USD',2);
 INSERT INTO commerce.products(id,title,slug,product_kind,status,online_store,regular_price) VALUES
 (4,'Jar','jar','simple','active',true,95),(1,'Pot','pot','variable','active',true,95);
 INSERT INTO commerce.product_variants(id,product_id,title,regular_price,status) VALUES (2,1,'M',95,'publish'),(3,1,'L',95,'publish')`)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name               string
		ids                []int64
		qty, medium, units int64
	}{
		{"below", []int64{4}, 1, 1, 0},
		{"simple", []int64{4}, 2, 1, 2},
		{"sibling does not count", []int64{2}, 1, 1, 0},
		{"two of one variant", []int64{2}, 1, 2, 2},
		{"parent", []int64{1}, 2, 1, 2},
		{"overlap", []int64{1, 2}, 2, 1, 2},
		{"mixed", []int64{4, 2}, 2, 1, 3},
		{"all", nil, 2, 1, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cart := SimulationCart{Currency: "USD", Lines: []SimulationLine{
				{ProductID: 4, Quantity: tc.qty, BaseMinor: 9500 * tc.qty},
				{ProductID: 1, Variant: 2, Quantity: tc.medium, BaseMinor: 9500 * tc.medium},
				{ProductID: 1, Variant: 3, Quantity: 1, BaseMinor: 9500},
			}}
			rule := SimulationRule{ID: 1, Revision: 1, Definition: pricing.Definition{Version: 2, Action: pricing.Action{Kind: "tiered", Variants: tc.ids, Steps: []pricing.PromotionStep{{Minimum: 2, Amount: 8500}, {Minimum: 5, Amount: 7500}}}}}
			q, err := s.Simulate(t.Context(), "", cart, []SimulationRule{rule})
			if err != nil || q.TotalMinor != 1000*tc.units || len(q.Outcomes) != 1 || q.Outcomes[0].AffectedQuantity != tc.units || q.Outcomes[0].Applied != (tc.units > 0) {
				t.Fatalf("discount %d outcomes %+v: %v", q.TotalMinor, q.Outcomes, err)
			}
		})
	}
}

func TestSimulationPricesCompleteSimpleProductBundles(t *testing.T) {
	s := simulationService(t)
	_, err := s.deps.DB.Exec(t.Context(), `INSERT INTO commerce.products(id,title,slug,product_kind,status,online_store) VALUES
	(710,'Bottle','bottle','simple','active',true),(711,'Pebble','pebble','simple','active',true)`)
	if err != nil {
		t.Fatal(err)
	}
	rule := SimulationRule{ID: 1, Revision: 1, Method: "code", Definition: pricing.Definition{Version: 2, Action: pricing.Action{
		Kind: "bundle", AmountMinor: 6900, Components: []pricing.BundleComponent{{Variant: 710, Quantity: 1}, {Variant: 711, Quantity: 1}},
	}}}
	for _, tc := range []struct{ a, b, sets int64 }{{1, 1, 1}, {3, 2, 2}} {
		cart := SimulationCart{Currency: "USD", ShippingMinor: new(int64), Lines: []SimulationLine{
			{ProductID: 710, Quantity: tc.a, BaseMinor: 3800 * tc.a}, {ProductID: 711, Quantity: tc.b, BaseMinor: 4400 * tc.b},
		}}
		q, err := s.Simulate(t.Context(), "", cart, []SimulationRule{rule})
		if err != nil || q.TotalMinor != 1300*tc.sets || q.Outcomes[0].AffectedQuantity != 2*tc.sets {
			t.Fatalf("got %+v (%v), want %d sets", q, err, tc.sets)
		}
	}
}
