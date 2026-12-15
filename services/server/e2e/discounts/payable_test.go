package discounts

import (
	"fmt"
	"maps"
	"slices"
	"testing"
)

// Each pair is mutually exclusive. The larger merchandise debit wins only
// when the selected delivery method and the items' tax treatment permit it.
func cartOrderSimulatePayable(t *testing.T) {
	for _, tc := range []struct {
		name                      string
		taxed, threshold, express bool
		winner                    int
		due                       int64
	}{
		{"exclusive tax", true, false, false, 0, 2080},
		{"free delivery threshold", false, true, false, 0, 1900},
		{"change to flat delivery", false, true, true, 1, 1990},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := startStore(t)
			if tc.taxed {
				s.exec(`INSERT INTO commerce.tax_rates(country_code,state_code,tax_class,name,rate,priority,compound,shipping,position) VALUES ('US','','high','high',20,1,false,false,0)`)
			}
			var express int64
			if tc.threshold {
				s.exec(`UPDATE shipping_options SET free_over='19', rates='[{"id":"flat","type":"flat","cost":"2"}]'`)
				if err := s.scalar(&express, `INSERT INTO shipping_options(market_id,position,enabled,title,rates) VALUES ('us',2,true,'Express','[{"id":"flat","type":"flat","cost":"1"}]') RETURNING id`); err != nil {
					t.Fatal(err)
				}
			}
			buyer := s.shopper()
			var lines, rules []map[string]any
			var ids, variants []int64
			for i, class := range []string{"high", "none"} {
				name := fmt.Sprintf("offer-%d", i)
				v := s.product(name, 1000, "studio", class, []string{"sale"})
				def := map[string]any{"version": 2, "action": map[string]any{"kind": "bundle", "amount_minor": 900 - i*10, "components": []map[string]any{{"variant": v, "quantity": 1}}}}
				def["condition"] = map[string]any{"kind": "all", "children": []map[string]any{condition("vendor", "any", "studio"), condition("product_tag", "any", "sale")}}
				rule := map[string]any{"method": "automatic", "combinable": true, "exclusive_group": "offers", "definition": def}
				draft := maps.Clone(rule)
				draft["title"] = name
				id, rev, err := s.rule(draft)
				if err != nil {
					t.Fatal(err)
				}
				rule["id"], rule["revision"] = id, rev
				ids = append(ids, id)
				variants = append(variants, v)
				rules = append(rules, rule)
				lines = append(lines, map[string]any{"quantity": 1, "base_minor": 1000, "variant": v})
				if err := buyer.must("POST", "cart/items", map[string]any{"id": v, "quantity": 1}, nil); err != nil {
					t.Fatal(err)
				}
			}
			email := "buyer@example.test"
			cart, err := buyer.address(email)
			if err != nil {
				t.Fatal(err)
			}
			facts := map[string]any{"zone": "US"}
			if tc.express {
				method := fmt.Sprintf("merqa_shipping:%d", express)
				var selected struct {
					Cart cartView `json:"cart"`
				}
				if err := buyer.must("PUT", "checkout/shipping", map[string]any{"package_id": "0", "rate_id": method}, &selected); err != nil {
					t.Fatal(err)
				}
				cart = selected.Cart
				facts["method"] = method
			}
			if len(cart.Discounts) != 1 || cart.Discounts[0].Title != fmt.Sprintf("offer-%d", tc.winner) || cart.Total != tc.due {
				t.Fatalf("cart %+v, want winner %d and payable %d", cart, tc.winner, tc.due)
			}
			order, refusal, err := buyer.submit(email, cart.Total)
			if err != nil || refusal != "" || order.Total != tc.due {
				t.Fatalf("order %+v, refusal %q, err %v", order, refusal, err)
			}
			var applied []int64
			if err := s.scalar(&applied, `SELECT array_agg(DISTINCT discount_id) FROM commerce.order_discount_allocations a JOIN commerce.order_lines l ON l.id=a.order_line_id WHERE l.order_id=$1::bigint`, order.ID); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(applied, []int64{ids[tc.winner]}) {
				t.Fatalf("order allocations %v", applied)
			}
			var out struct {
				Allocations []struct {
					RuleID int64 `json:"rule_id"`
				} `json:"allocations"`
				Cart struct {
					Market string `json:"market_id"`
					Lines  []struct {
						ProductID int64    `json:"product_id"`
						Variant   int64    `json:"variant_id"`
						Tags      []string `json:"product_tags"`
						Vendor    string   `json:"vendor"`
					} `json:"lines"`
				} `json:"cart"`
			}
			input := map[string]any{"currency": "USD", "action_facts": facts, "lines": lines}
			request := map[string]any{"cart": input, "rules": rules}
			if err := s.adminCall("POST", "discount-rules/simulate", request, &out); err != nil {
				t.Fatal(err)
			}
			if len(out.Allocations) != 1 || out.Allocations[0].RuleID != ids[tc.winner] {
				t.Fatalf("cart/order winner %d at %d, simulation %+v", ids[tc.winner], tc.due, out.Allocations)
			}
			if out.Cart.Market != "us" || len(out.Cart.Lines) != 2 {
				t.Fatalf("simulation snapshot %+v", out.Cart)
			}
			for i, l := range out.Cart.Lines {
				if l.ProductID <= 0 || l.Variant != variants[i] || l.Vendor != "studio" || !slices.Equal(l.Tags, []string{"sale"}) {
					t.Fatalf("catalog facts %+v", l)
				}
			}
			// Fix the shipping charge at zero. Tax still favors the smaller debit;
			// overriding the threshold rate removes its price cliff.
			input["shipping_minor"] = 0
			want := ids[1]
			if tc.taxed {
				want = ids[0]
			}
			if err := s.adminCall("POST", "discount-rules/simulate", request, &out); err != nil {
				t.Fatal(err)
			}
			if len(out.Allocations) != 1 || out.Allocations[0].RuleID != want {
				t.Fatalf("fixed shipping: %+v, want %d", out.Allocations, want)
			}
		})
	}
}
