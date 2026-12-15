package markets

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPriceInformationMarketMerge(t *testing.T) {
	var old []map[string]json.RawMessage
	if err := json.Unmarshal([]byte(`[{"id":"de","countries":["DE"],"show_lowest_prior_price":false}]`), &old); err != nil {
		t.Fatal(err)
	}
	changes := []MarketInput{{ID: "de", Name: "Deutschland", Countries: []string{"DE"}}}
	_, proposed, err := merge(old, changes, nil)
	if err != nil {
		t.Fatal(err)
	}
	if proposed[0].ShowLowestPriorPrice == nil || *proposed[0].ShowLowestPriorPrice {
		t.Fatal("unrelated edit lost explicit false")
	}
	yes := true
	changes[0].ShowLowestPriorPrice = &yes
	paid, err := changes[0].paidFields()
	if err != nil || len(paid) != 0 {
		t.Fatalf("price disclosure must be editable in core: %v %v", paid, err)
	}
	_, proposed, err = merge(old, changes, nil)
	if err != nil || proposed[0].ShowLowestPriorPrice == nil || !*proposed[0].ShowLowestPriorPrice {
		t.Fatalf("explicit true was lost: %+v, %v", proposed, err)
	}
}

func TestDisclosureSwitches(t *testing.T) {
	for _, key := range []string{"show_lowest_prior_price", "show_unit_price", "show_tax_shipping_notice", "show_delivery_time"} {
		t.Run(key, func(t *testing.T) {
			var stored []map[string]json.RawMessage
			if err := json.Unmarshal([]byte(`[{"id":"de","countries":["DE"],"`+key+`":false}]`), &stored); err != nil {
				t.Fatal(err)
			}
			var input MarketInput
			json.Unmarshal([]byte(`{"id":"de","countries":["CH"]}`), &input)
			rows, _, err := merge(stored, []MarketInput{input}, nil)
			if err != nil || !strings.Contains(string(rows[0]), `"`+key+`":false`) {
				t.Fatalf("lost false override: %v %s", err, rows)
			}
			json.Unmarshal([]byte(`{"id":"de","countries":["DE"],"`+key+`":true}`), &input)
			paid, err := input.paidFields()
			if err != nil || len(paid) > 0 {
				t.Fatal("not editable in core", err, paid)
			}
			rows, _, err = merge(stored, []MarketInput{input}, nil)
			if err != nil || !strings.Contains(string(rows[0]), `"`+key+`":true`) {
				t.Fatalf("lost true override: %v %s", err, rows)
			}
		})
	}
}

func TestClearPriceDisclosureOverrides(t *testing.T) {
	for _, name := range []string{"lowest_prior_price", "unit_price", "tax_shipping_notice", "delivery_time"} {
		t.Run(name, func(t *testing.T) {
			key := "show_" + name
			old := []map[string]json.RawMessage{{"id": json.RawMessage(`"de"`), key: json.RawMessage("false")}}
			before := []Market{{ID: "de", EffectiveLowestPriorPrice: true, EffectiveUnitPrice: true, EffectiveTaxShippingNotice: true, EffectiveDeliveryTime: true}}
			run := func(existing []map[string]json.RawMessage, fields map[string]any) map[string]json.RawMessage {
				t.Helper()
				fields["id"] = "de"
				fields["countries"] = []string{"DE"}
				raw, _ := json.Marshal(fields)
				var in MarketInput
				if err := json.Unmarshal(raw, &in); err != nil {
					t.Fatal(err)
				}
				rows, _, err := merge(existing, []MarketInput{in}, before)
				if err != nil {
					t.Fatal(err)
				}
				var row map[string]json.RawMessage
				if err := json.Unmarshal(rows[0], &row); err != nil {
					t.Fatal(err)
				}
				if _, ok := row[name+"_source"]; ok {
					t.Fatal("source instruction was stored")
				}
				return row
			}
			if _, ok := run(old, map[string]any{name + "_source": "inherit", key: false})[key]; ok {
				t.Fatal("clear failed")
			}
			if got := string(run(old, map[string]any{})[key]); got != "false" {
				t.Fatalf("omission lost choice: %s", got)
			}
			if _, ok := run(nil, map[string]any{key: true})[key]; ok {
				t.Fatal("echo pinned regional default")
			}
			if got := string(run(nil, map[string]any{name + "_source": "custom", key: true})[key]); got != "true" {
				t.Fatalf("did not pin explicit choice: %s", got)
			}
		})
	}
}

func TestConsentMarketMerge(t *testing.T) {
	var stored []map[string]json.RawMessage
	if err := json.Unmarshal([]byte(`[{"id":"de","consent_mode":"legacy"}]`), &stored); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ mode, want string }{{"", "legacy"}, {"required", "required"}, {"auto", ""}} {
		in := MarketInput{ID: "de", Countries: []string{"CH"}, ConsentMode: tc.mode}
		fields, err := in.paidFields()
		if err != nil || len(fields) != 0 {
			t.Fatalf("core field: %v %v", fields, err)
		}
		_, out, err := merge(stored, []MarketInput{in}, nil)
		if err != nil || out[0].ConsentMode != tc.want {
			t.Fatalf("%q: %+v %v", tc.mode, out, err)
		}
	}
}
