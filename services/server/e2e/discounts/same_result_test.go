package discounts

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"testing"

	"github.com/google/uuid"

	"tabcommerce.io/domain/commerce/pricing/proptest"
)

// Sight says which parts of a proptest.Result a quote path can observe. Two paths are compared on
// what both observe; the model's sequential rule bases and pre-discount tax are internal to the
// engine and never compared.
type Sight struct {
	Tax        bool // the quote's tax total
	LineTax    bool // each line's tax
	Allocation bool // each applied rule's per-line allocation
}

// Full is what an in-process engine sees.
var Full = Sight{Tax: true, LineTax: true, Allocation: true}

// Quote is one path's price of an input and what that path could see of it.
type Quote struct {
	proptest.Result
	Sight Sight
}

// QuoteDriver prices one generated input three ways through a running store. Seed writes the
// input's products, customer tags and rules; the three quotes then read only what Seed wrote.
type QuoteDriver interface {
	Seed(ctx context.Context, in proptest.Input) error
	// CartQuote is the storefront cart quote.
	CartQuote(ctx context.Context, in proptest.Input) (Quote, error)
	// OrderQuote is the quote the checkout command commits with the order (D2's allocations).
	OrderQuote(ctx context.Context, in proptest.Input) (Quote, error)
	// Simulate is the Admin / public API simulate endpoint (D4).
	Simulate(ctx context.Context, in proptest.Input) (Quote, error)
}

const agreeInputs = 60

// seen projects a result onto a sight: unseen parts are cleared, applied rules are ordered by ID
// and rules that took nothing are dropped (a path may or may not list them).
func seen(r proptest.Result, s Sight) proptest.Result {
	out := r
	out.Lines = slices.Clone(r.Lines)
	for i := range out.Lines {
		out.Lines[i].TaxBefore = 0
		if !s.LineTax {
			out.Lines[i].Tax = 0
		}
	}
	if !s.Tax {
		out.Tax, out.Total = 0, out.Subtotal-out.Discount
	}
	out.Applied = nil
	for _, a := range r.Applied {
		if a.Amount == 0 {
			continue
		}
		a.Bases = nil
		if !s.Allocation {
			a.Allocation = nil
		}
		out.Applied = append(out.Applied, a)
	}
	slices.SortFunc(out.Applied, func(x, y proptest.Applied) int { return cmp.Compare(x.RuleID, y.RuleID) })
	return out
}

func both(a, b Sight) Sight {
	return Sight{Tax: a.Tax && b.Tax, LineTax: a.LineTax && b.LineTax, Allocation: a.Allocation && b.Allocation}
}

// runAgreeScenario: property ⑨. For generated inputs, the cart quote, the order quote and
// simulate agree to the cent on everything both sides of each pair observe, including which rules
// applied and (where seen) their per-line allocation. A path that sees allocations and line tax
// must also be well formed on its own.
func runAgreeScenario(ctx context.Context, d QuoteDriver, seed int64) error {
	for i := range int64(agreeInputs) {
		in := proptest.GenInput(proptest.NewRand(seed + i))
		if err := d.Seed(ctx, in); err != nil {
			return fmt.Errorf("seed %d: write input: %w", seed+i, err)
		}
		paths := []struct {
			name  string
			quote func(context.Context, proptest.Input) (Quote, error)
		}{{"cart", d.CartQuote}, {"order", d.OrderQuote}, {"simulate", d.Simulate}}
		quotes := make([]Quote, len(paths))
		for j, p := range paths {
			q, err := p.quote(ctx, in)
			if err != nil {
				return fmt.Errorf("seed %d: %s quote: %w", seed+i, p.name, err)
			}
			if q.Sight.Allocation && q.Sight.LineTax {
				if err := proptest.WellFormed(in, q.Result); err != nil {
					return fmt.Errorf("seed %d: %s quote: %w", seed+i, p.name, err)
				}
			}
			quotes[j] = q
		}
		for x := range quotes {
			for y := x + 1; y < len(quotes); y++ {
				s := both(quotes[x].Sight, quotes[y].Sight)
				if diff := proptest.Diff(seen(quotes[x].Result, s), seen(quotes[y].Result, s)); diff != "" {
					return fmt.Errorf("seed %d: %s and %s disagree: %s", seed+i, paths[x].name, paths[y].name, diff)
				}
			}
		}
	}
	return nil
}

// CASE-D8-PROP-SAME-RESULT
func TestCartOrderSimulateAgree(t *testing.T) {
	cfg := proptest.FromEnv(t, agreeInputs)
	t.Run("payable", cartOrderSimulatePayable)
	t.Run("fake", func(t *testing.T) {
		if err := runAgreeScenario(t.Context(), fakeQuotes{}, cfg.Seed); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("rejects", func(t *testing.T) {
		for name, f := range map[string]fakeQuotes{
			"order path loses customer tags": {orderDropsTags: true},
			"simulate ignores currency":      {simulateIgnoresCurrency: true},
		} {
			if err := runAgreeScenario(t.Context(), f, proptest.DefaultSeed); err == nil {
				t.Errorf("%s: scenario passed a drifting store", name)
			} else {
				t.Logf("%s: %v", name, err)
			}
		}
	})
	t.Run("store", func(t *testing.T) {
		if err := runAgreeScenario(t.Context(), realQuoteDriver(t), cfg.Seed); err != nil {
			t.Fatal(err)
		}
	})
}

// fakeQuotes prices every path with the reference model; each fault models a snapshot one path
// reads differently.
type fakeQuotes struct{ orderDropsTags, simulateIgnoresCurrency bool }

func (fakeQuotes) Seed(context.Context, proptest.Input) error { return nil }

func full(r proptest.Result, err error) (Quote, error) { return Quote{r, Full}, err }

func (fakeQuotes) CartQuote(_ context.Context, in proptest.Input) (Quote, error) {
	return full(proptest.Reference().Quote(in))
}

func (f fakeQuotes) OrderQuote(_ context.Context, in proptest.Input) (Quote, error) {
	if f.orderDropsTags {
		in = in.Clone()
		in.Customer.Tags = nil
	}
	return full(proptest.Reference().Quote(in))
}

func (f fakeQuotes) Simulate(_ context.Context, in proptest.Input) (Quote, error) {
	if f.simulateIgnoresCurrency {
		in = in.Clone()
		for i := range in.Rules {
			in.Rules[i].Currency = ""
		}
	}
	return full(proptest.Reference().Quote(in))
}

func realQuoteDriver(t *testing.T) QuoteDriver {
	t.Helper()
	s := startStore(t)
	for _, bp := range []int64{500, 825, 1000, 2000} {
		s.exec(`INSERT INTO commerce.tax_rates(country_code, state_code, tax_class, name, rate, priority, compound, shipping, position)
		        VALUES ('US', '', $1, $1, $2::numeric, 1, false, false, 0)`, taxClass(bp), fmt.Sprintf("%d.%02d", bp/100, bp%100))
	}
	d := &storeQuotes{s: s}
	t.Cleanup(func() {
		t.Logf("inputs %d: discounted %d, two or more rules applied %d, an exclusive group in play %d", d.inputs, d.discounted, d.stacked, d.grouped)
	})
	return d
}

func taxClass(bp int64) string { return fmt.Sprintf("rate-%d", bp) }

// storeQuotes prices each input through a running store, in USD, as a guest:
//   - Seed writes one product per line (its vendor, tags, unit price and a tax class per rate),
//     archives the previous input's rules and creates this input's rules as automatic rules on the
//     Admin API, titled rule-<generated ID>;
//   - CartQuote is the shopper's storefront cart after the address step;
//   - OrderQuote places that cart (cash on delivery) and reads the order lines and
//     commerce.order_discount_allocations back;
//   - Simulate posts the same lines and rules to the Admin simulate endpoint.
//
// The store sells in one currency to guests, so every path quotes the input with currency USD and
// no customer tags; rules keep their currency and customer conditions and fire or not alike.
type storeQuotes struct {
	s        *store
	in       proptest.Input
	variants []int64          // real variant per input line
	rules    map[int64]stored // generated rule ID -> stored rule
	buyer    *shopper

	inputs, discounted, stacked, grouped int // coverage of the inputs the cart priced
}

type stored struct {
	ID         int64
	Revision   int32
	Definition map[string]any
}

func condition(kind, mode string, values ...string) map[string]any {
	return map[string]any{"kind": kind, "mode": mode, "values": values}
}

// definition maps a generated rule to a version-1 definition the way the D1 adapter does
// (packages/go/domain/commerce/pricing/proptest/d1_adapter_test.go): targets are eligibility conditions.
func (d *storeQuotes) definition(r proptest.Rule) map[string]any {
	var children []map[string]any
	if r.Customer.Mode != "" {
		children = append(children, condition("customer_tag", string(r.Customer.Mode), r.Customer.Tags...))
	}
	if r.Currency != "" {
		children = append(children, condition("currency", "any", r.Currency))
	}
	if r.Target.Vendor != "" {
		children = append(children, condition("vendor", "any", r.Target.Vendor))
	}
	if r.Target.ProductTag != "" {
		children = append(children, condition("product_tag", "any", r.Target.ProductTag))
	}
	if len(r.Target.VariantIDs) > 0 {
		var ids []string
		for _, generated := range r.Target.VariantIDs {
			for i, l := range d.in.Cart.Lines {
				if l.VariantID == generated {
					ids = append(ids, strconv.FormatInt(d.variants[i], 10))
				}
			}
		}
		children = append(children, condition("variant", "any", ids...))
	}
	action := map[string]any{"kind": string(r.Action.Kind)}
	switch r.Action.Kind {
	case proptest.PercentOff:
		action["basis_points"] = r.Action.PercentBP
	case proptest.FixedOff:
		action["amount_minor"] = r.Action.AmountMinor
	}
	def := map[string]any{"version": 1, "action": action}
	if len(children) > 0 {
		def["condition"] = map[string]any{"kind": "all", "children": children}
	}
	return def
}

func (d *storeQuotes) Seed(_ context.Context, in proptest.Input) error {
	for _, r := range d.rules {
		if err := d.s.adminCall("POST", fmt.Sprintf("discount-rules/%d/archive", r.ID), map[string]any{"revision": r.Revision}, nil); err != nil {
			return err
		}
	}
	d.in, d.variants, d.rules = in, nil, map[int64]stored{}
	for _, l := range in.Cart.Lines {
		class := ""
		if l.TaxRateBP > 0 {
			class = taxClass(l.TaxRateBP)
		}
		d.variants = append(d.variants, d.s.product("Line "+uuid.NewString()[:8], l.UnitMinor, l.Vendor, class, l.ProductTags))
	}
	for _, r := range in.Rules {
		def := d.definition(r)
		draft := map[string]any{"title": fmt.Sprintf("rule-%d", r.ID), "method": "automatic", "priority": r.Priority, "combinable": r.Combinable, "definition": def}
		if r.ExclusiveGroup != "" {
			draft["exclusive_group"] = r.ExclusiveGroup
		}
		if r.CapMinor > 0 {
			draft["cap_minor"] = r.CapMinor
		}
		id, revision, err := d.s.rule(draft)
		if err != nil {
			return fmt.Errorf("rule %d: %w", r.ID, err)
		}
		d.rules[r.ID] = stored{ID: id, Revision: revision, Definition: def}
	}
	d.buyer = d.s.shopper()
	for i, l := range in.Cart.Lines {
		if err := d.buyer.must("POST", "cart/items", map[string]any{"id": d.variants[i], "quantity": l.Quantity}, nil); err != nil {
			return err
		}
	}
	return nil
}

// generated maps a stored rule ID back to the input's rule ID.
func (d *storeQuotes) generated(id int64) (int64, bool) {
	for g, r := range d.rules {
		if r.ID == id {
			return g, true
		}
	}
	return 0, false
}

// result totals per-line amounts and per-rule allocations into a proptest.Result.
func (d *storeQuotes) result(base, discount, tax []int64, applied map[int64][]int64) proptest.Result {
	var res proptest.Result
	for i := range d.in.Cart.Lines {
		lr := proptest.LineResult{Base: base[i], Discount: discount[i], Net: base[i] - discount[i]}
		if tax != nil {
			lr.Tax = tax[i]
		}
		res.Lines = append(res.Lines, lr)
		res.Subtotal, res.Discount, res.Tax = res.Subtotal+lr.Base, res.Discount+lr.Discount, res.Tax+lr.Tax
	}
	res.Total = res.Subtotal - res.Discount + res.Tax
	for id, alloc := range applied {
		a := proptest.Applied{RuleID: id, Allocation: alloc, Bases: base}
		for _, x := range alloc {
			a.Amount += x
		}
		res.Applied = append(res.Applied, a)
	}
	return res
}

func (d *storeQuotes) CartQuote(context.Context, proptest.Input) (Quote, error) {
	cart, err := d.buyer.address("guest@example.test")
	if err != nil {
		return Quote{}, err
	}
	n := len(d.in.Cart.Lines)
	if len(cart.Items) != n {
		return Quote{}, fmt.Errorf("cart has %d items, input has %d lines", len(cart.Items), n)
	}
	base, discount := make([]int64, n), make([]int64, n)
	for i, item := range cart.Items {
		base[i], discount[i] = item.Subtotal, item.Subtotal-item.Total
	}
	res := d.result(base, discount, nil, nil)
	for _, c := range cart.Discounts {
		var id int64
		if _, err := fmt.Sscanf(c.Title, "rule-%d", &id); err != nil {
			return Quote{}, fmt.Errorf("cart discount %+v names no generated rule", c)
		}
		res.Applied = append(res.Applied, proptest.Applied{RuleID: id, Amount: c.Amount})
	}
	d.inputs++
	if len(res.Applied) > 0 {
		d.discounted++
	}
	if len(res.Applied) > 1 {
		d.stacked++
	}
	if slices.ContainsFunc(d.in.Rules, func(r proptest.Rule) bool { return r.ExclusiveGroup != "" }) {
		d.grouped++
	}
	res.Tax, res.Total = cart.TaxTotal, cart.Total
	if res.Total != res.Subtotal-res.Discount+res.Tax {
		return Quote{}, fmt.Errorf("cart total %d is not subtotal %d - discount %d + tax %d", cart.Total, res.Subtotal, res.Discount, res.Tax)
	}
	return Quote{res, Sight{Tax: true}}, nil
}

func (d *storeQuotes) OrderQuote(context.Context, proptest.Input) (Quote, error) {
	cart, err := d.buyer.address("guest@example.test")
	if err != nil {
		return Quote{}, err
	}
	order, refusal, err := d.buyer.submit("guest@example.test", cart.Total)
	if err != nil || refusal != "" {
		return Quote{}, fmt.Errorf("place order: %v %s", err, refusal)
	}
	n := len(d.in.Cart.Lines)
	index := map[int64]int{}
	for i, v := range d.variants {
		index[v] = i
	}
	base, discount, tax := make([]int64, n), make([]int64, n), make([]int64, n)
	lineOf := map[int64]int{}
	rows, err := d.s.db.Query(context.Background(), `SELECT id, variant_id, round(subtotal_net * 100)::bigint, round(total_net * 100)::bigint, round(total_tax * 100)::bigint
	        FROM commerce.order_lines WHERE order_id = $1::bigint`, order.ID)
	if err != nil {
		return Quote{}, err
	}
	for rows.Next() {
		var id, variant, subtotal, total, lineTax int64
		if err := rows.Scan(&id, &variant, &subtotal, &total, &lineTax); err != nil {
			return Quote{}, err
		}
		i, ok := index[variant]
		if !ok {
			return Quote{}, fmt.Errorf("order line %d sells variant %d, not in the input", id, variant)
		}
		lineOf[id], base[i], discount[i], tax[i] = i, subtotal, subtotal-total, lineTax
	}
	if err := rows.Err(); err != nil {
		return Quote{}, err
	}
	applied := map[int64][]int64{}
	rows, err = d.s.db.Query(context.Background(), `SELECT a.order_line_id, a.discount_id, a.amount_minor FROM commerce.order_discount_allocations a
	        JOIN commerce.order_lines l ON l.id = a.order_line_id WHERE l.order_id = $1::bigint`, order.ID)
	if err != nil {
		return Quote{}, err
	}
	for rows.Next() {
		var line, rule, amount int64
		if err := rows.Scan(&line, &rule, &amount); err != nil {
			return Quote{}, err
		}
		g, ok := d.generated(rule)
		if !ok {
			return Quote{}, fmt.Errorf("order allocates discount %d, not one of the input's rules", rule)
		}
		if applied[g] == nil {
			applied[g] = make([]int64, n)
		}
		applied[g][lineOf[line]] += amount
	}
	if err := rows.Err(); err != nil {
		return Quote{}, err
	}
	res := d.result(base, discount, tax, applied)
	if res.Total != order.Total {
		return Quote{}, fmt.Errorf("order total %d, its lines add up to %d", order.Total, res.Total)
	}
	return Quote{res, Full}, nil
}

func (d *storeQuotes) Simulate(context.Context, proptest.Input) (Quote, error) {
	n := len(d.in.Cart.Lines)
	var lines []map[string]any
	base := make([]int64, n)
	for i, l := range d.in.Cart.Lines {
		base[i] = l.Base()
		lines = append(lines, map[string]any{"base_minor": l.Base(), "quantity": l.Quantity, "variant": d.variants[i], "product_tags": append([]string{}, l.ProductTags...), "vendor": l.Vendor})
	}
	rules := []map[string]any{}
	for _, r := range d.in.Rules {
		st := d.rules[r.ID]
		rule := map[string]any{"id": st.ID, "revision": st.Revision, "method": "automatic", "priority": r.Priority, "exclusive_group": r.ExclusiveGroup,
			"combinable": r.Combinable, "cap_minor": r.CapMinor, "definition": st.Definition}
		rules = append(rules, rule)
	}
	var out struct {
		Allocations []struct {
			RuleID        int64   `json:"rule_id"`
			LineMinor     []int64 `json:"line_minor"`
			ShippingMinor int64   `json:"shipping_minor"`
		} `json:"allocations"`
	}
	body := map[string]any{"cart": map[string]any{"currency": "USD", "customer_tags": []string{}, "shipping_address": map[string]any{"country": home["country"], "state": home["state"], "postcode": home["postcode"], "city": home["city"]}, "lines": lines}, "rules": rules}
	if err := d.s.adminCall("POST", "discount-rules/simulate", body, &out); err != nil {
		return Quote{}, err
	}
	discount := make([]int64, n)
	applied := map[int64][]int64{}
	for _, a := range out.Allocations {
		g, ok := d.generated(a.RuleID)
		if !ok || len(a.LineMinor) != n || a.ShippingMinor != 0 {
			return Quote{}, fmt.Errorf("simulate answered %+v for %d lines", a, n)
		}
		applied[g] = a.LineMinor
		for i, x := range a.LineMinor {
			discount[i] += x
		}
	}
	return Quote{d.result(base, discount, nil, applied), Sight{Allocation: true}}, nil
}
