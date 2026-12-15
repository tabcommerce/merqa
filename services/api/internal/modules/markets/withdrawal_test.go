package markets

import (
	"encoding/json"
	"testing"
)

func TestWithdrawalMarketSave(t *testing.T) {
	var stored []map[string]json.RawMessage
	json.Unmarshal([]byte(`[{"id":"de","primary":true,"withdrawal_enabled":false}]`), &stored)
	for _, tc := range []struct{ body, want string }{
		{`{"id":"de","name":"Germany"}`, "false"},
		{`{"id":"de","withdrawal_enabled":true}`, "true"},
	} {
		var in MarketInput
		json.Unmarshal([]byte(tc.body), &in)
		rows, _, err := merge(stored, []MarketInput{in}, []Market{{ID: "de", WithdrawalEnabled: false}})
		if err != nil {
			t.Fatal(err)
		}
		var got map[string]json.RawMessage
		json.Unmarshal(rows[0], &got)
		if string(got["withdrawal_enabled"]) != tc.want {
			t.Fatalf("lost market setting: %s", rows[0])
		}
		if paid, err := in.paidFields(); err != nil || len(paid) != 0 {
			t.Fatal("basic setting requires upgrade")
		}
	}
}

func TestWithdrawalPreferenceLifecycle(t *testing.T) {
	// Drive the same JSON document across saves; each effective value is supplied
	// by the current Bridge description, which owns the geographic calculation.
	var stored []map[string]json.RawMessage
	if err := json.Unmarshal([]byte(`[{"id":"m","countries":["CH"]}]`), &stored); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		read       bool
		body, want string
	}{
		{false, `{"id":"m","countries":["DE"],"withdrawal_enabled":false}`, ""},
		{true, `{"id":"m","countries":["DE"],"withdrawal_source":"inherit","withdrawal_enabled":true}`, ""},
		{true, `{"id":"m","withdrawal_source":"custom","withdrawal_enabled":true}`, "true"},
		{true, `{"id":"m","countries":["CH"]}`, "true"},
		{true, `{"id":"m","withdrawal_source":"custom"}`, "true"},
		{true, `{"id":"m","withdrawal_source":"inherit","withdrawal_enabled":true}`, ""},
		{false, `{"id":"m","withdrawal_enabled":true}`, "true"},
	} {
		var in MarketInput
		if err := json.Unmarshal([]byte(tc.body), &in); err != nil {
			t.Fatal(err)
		}
		raw, _, err := merge(stored, []MarketInput{in}, []Market{{ID: "m", WithdrawalEnabled: tc.read}})
		if err != nil {
			t.Fatal(err)
		}
		var row map[string]json.RawMessage
		if err := json.Unmarshal(raw[0], &row); err != nil {
			t.Fatal(err)
		}
		if string(row["withdrawal_enabled"]) != tc.want || row["withdrawal_source"] != nil {
			t.Fatalf("%s: stored %s", tc.body, raw)
		}
		stored = []map[string]json.RawMessage{row}
	}
}

func TestCheckoutLegalMarketMerge(t *testing.T) {
	var stored []map[string]json.RawMessage
	for _, tc := range []struct{ body, want string }{
		{`{"id":"de","effective_checkout_button":{"enabled":true}}`, ""},
		{`{"id":"de","checkout_button":{"enabled":false,"labels":{"de":"Kaufen"}}}`, `{"enabled":false,"labels":{"de":"Kaufen"}}`},
		{`{"id":"de","name":"Germany"}`, `{"enabled":false,"labels":{"de":"Kaufen"}}`},
		{`{"id":"de","checkout_button":{}}`, ""},
	} {
		var in MarketInput
		if err := json.Unmarshal([]byte(tc.body), &in); err != nil {
			t.Fatal(err)
		}
		raw, _, err := merge(stored, []MarketInput{in}, nil)
		if err != nil {
			t.Fatal(err)
		}
		stored = nil
		rows, err := json.Marshal(raw)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(rows, &stored); err != nil {
			t.Fatal(err)
		}
		if string(stored[0]["checkout_button"]) != tc.want || stored[0]["effective_checkout_button"] != nil {
			t.Fatalf("%s: got %s", tc.body, raw)
		}
		if paid, err := in.paidFields(); err != nil || len(paid) != 0 {
			t.Fatalf("paid fields %v, %v", paid, err)
		}
	}
}

func TestCheckoutPolicyPreferencesRoundTrip(t *testing.T) {
	var stored []map[string]json.RawMessage
	for _, tc := range []struct{ body, checkout, mail string }{
		{`{"id":"de","effective_checkout_policies":{"show_summary":true},"effective_confirmation_policies":{"default":{"terms":"text"}}}`, "", ""},
		{`{"id":"de","checkout_policies":{"show_summary":false,"links":[]},"confirmation_policies":{"locales":{"de":{"terms":"omit"}}}}`, `{"show_summary":false,"links":[]}`, `{"locales":{"de":{"terms":"omit"}}}`},
		{`{"id":"de","name":"Renamed"}`, `{"show_summary":false,"links":[]}`, `{"locales":{"de":{"terms":"omit"}}}`},
		{`{"id":"de","checkout_policies":{},"confirmation_policies":{}}`, "", ""},
	} {
		var in MarketInput
		if err := json.Unmarshal([]byte(tc.body), &in); err != nil {
			t.Fatal(err)
		}
		rows, _, err := merge(stored, []MarketInput{in}, nil)
		if err != nil {
			t.Fatal(err)
		}
		var row map[string]json.RawMessage
		if err := json.Unmarshal(rows[0], &row); err != nil {
			t.Fatal(err)
		}
		if string(row["checkout_policies"]) != tc.checkout || string(row["confirmation_policies"]) != tc.mail ||
			row["effective_checkout_policies"] != nil || row["effective_confirmation_policies"] != nil {
			t.Fatalf("%s stored as %s", tc.body, rows[0])
		}
		stored = []map[string]json.RawMessage{row}
	}
}
