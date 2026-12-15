package payments

import (
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"
)

func TestProviderStatementAdapters(t *testing.T) {
	start := time.Unix(100, 0).UTC()
	end := start.Add(time.Hour)
	stripe := testStripe(stripeAttempt().Merchant, fixtureAt(t, "api.stripe.com", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/balance_transactions" {
			t.Error("unexpected path")
			return
		}
		if r.URL.Query().Get("starting_after") == "" {
			fmt.Fprint(w, `{"object":"list","has_more":true,"data":[{"id":"txn_1","type":"charge","created":101,"source":{"object":"charge","id":"ch_1","payment_intent":"pi_1","amount":110,"currency":"usd","status":"succeeded"}}]}`)
		} else {
			if r.URL.Query().Get("starting_after") != "txn_1" {
				t.Error("wrong cursor")
			}
			fmt.Fprint(w, `{"object":"list","has_more":false,"data":[{"id":"txn_2","type":"refund","created":102,"source":{"object":"refund","id":"re_1","amount":55,"currency":"usd","status":"succeeded"}}]}`)
		}
	}))
	rows, err := stripe.Statement(t.Context(), start, end)
	if err != nil || len(rows) != 2 || rows[0].ID != "pi_1" || rows[1].Amount != 55 || rows[0].Status != "completed" {
		t.Fatal(rows, err)
	}
	m := stripeAttempt().Merchant
	m.Provider = "paypal"
	p, err := NewPayPalDirect(t.Context(), m, `{"client_id":"statement","client_secret":"fixture"}`, fixtureAt(t, "api-m.sandbox.paypal.com", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/oauth2/token" {
			fmt.Fprint(w, `{"access_token":"token","expires_in":3600,"token_type":"Bearer"}`)
			return
		}
		if r.URL.Path == "/v1/customer/disputes" {
			fmt.Fprint(w, `{"items":[{"dispute_id":"PP-D-42","dispute_amount":{"currency_code":"USD","value":"1.00"},"status":"UNDER_REVIEW","update_time":"1970-01-01T00:02:00Z"}],"links":[]}`)
			return
		}
		page := r.URL.Query().Get("page")
		if page != "1" && page != "2" {
			t.Error("wrong page")
		}
		fmt.Fprintf(w, `{"page":%s,"total_pages":2,"total_items":2,"transaction_details":[{"transaction_info":{"transaction_id":"CAP%s","transaction_event_code":"T0006","transaction_status":"S","transaction_amount":{"currency_code":"USD","value":"1.10"},"transaction_initiation_date":"1970-01-01T00:02:00Z"}}]}`, page, page)
	}))
	if err != nil {
		t.Fatal(err)
	}
	rows, err = p.Statement(t.Context(), start, end)
	if err != nil || len(rows) != 3 || rows[2].ID != "PP-D-42" || rows[2].Status != "open" || rows[1].ID != "CAP2" || rows[0].Amount != 110 || rows[0].Currency != "USD" {
		t.Fatal(rows, err)
	}
}

func TestPayPalStatementEmptyTransactions(t *testing.T) {
	start := time.Unix(100, 0).UTC()
	m := stripeAttempt().Merchant
	m.Provider = "paypal"
	for _, tc := range []struct {
		name     string
		response string
		valid    bool
	}{
		{"omitted details", `{"page":1,"total_pages":0,"total_items":0}`, true},
		{"empty array", `{"page":1,"total_pages":0,"transaction_details":[]}`, true},
		{"missing count and details", `{"page":1,"total_pages":0}`, false},
		{"missing page count", `{"page":1,"total_items":0}`, false},
		{"wrong page", `{"page":2,"total_pages":0,"total_items":0}`, false},
		{"missing nonempty page", `{"page":1,"total_pages":1,"total_items":1}`, false},
		{"empty details for a reported transaction", `{"page":1,"total_pages":1,"total_items":1,"transaction_details":[]}`, false},
		{"zero items with multiple pages", `{"page":1,"total_pages":2,"total_items":0}`, false},
		{"nonzero item count", `{"page":1,"total_pages":0,"total_items":1,"transaction_details":[]}`, false},
		{"partial final page", `{"page":1,"total_pages":1,"total_items":2,"transaction_details":[{}]}`, false},
		{"contradictory details", `{"page":1,"total_pages":0,"total_items":0,"transaction_details":[{}]}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			peer := fixtureAt(t, "api-m.sandbox.paypal.com", func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v1/oauth2/token":
					fmt.Fprint(w, `{"access_token":"token","expires_in":3600,"token_type":"Bearer"}`)
				case "/v1/reporting/transactions":
					fmt.Fprint(w, tc.response)
				case "/v1/customer/disputes":
					if !tc.valid {
						t.Error("read disputes after an incomplete transaction report")
					}
					fmt.Fprint(w, `{"items":[{"dispute_id":"PP-D-42","dispute_amount":{"currency_code":"USD","value":"1.00"},"status":"UNDER_REVIEW","update_time":"1970-01-01T00:02:00Z"}]}`)
				default:
					t.Errorf("unexpected path %s", r.URL.Path)
				}
			})
			p, err := NewPayPalDirect(t.Context(), m, `{"client_id":"empty-statement","client_secret":"fixture"}`, peer)
			if err != nil {
				t.Fatal(err)
			}
			rows, err := p.Statement(t.Context(), start, start.Add(time.Hour))
			if !tc.valid {
				if !errors.Is(err, ErrUnknown) || len(rows) != 0 {
					t.Fatalf("invalid report returned %v, %v", rows, err)
				}
				return
			}
			if err != nil || len(rows) != 1 || rows[0].ID != "PP-D-42" || rows[0].Status != "open" {
				t.Fatalf("missing dispute on an empty transaction report: %v, %v", rows, err)
			}
		})
	}
}
