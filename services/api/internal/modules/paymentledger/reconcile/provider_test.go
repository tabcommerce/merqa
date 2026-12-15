package reconcile

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"tabcommerce.io/platform/payments"
)

type reportingTransport func(*http.Request) (*http.Response, error)

func (f reportingTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestProviderStatementsPersistAllFiveFindings(t *testing.T) {
	for _, provider := range []string{"stripe", "paypal"} {
		t.Run(provider, func(t *testing.T) {
			r, admin, db := fixture(t)
			ctx := t.Context()
			if provider == "paypal" {
				if _, err := db.Exec(ctx, `INSERT INTO commerce.payment_grants(provider,mode,generation,source,merchant,sealed,enrollment_pending) VALUES ('paypal','test',1,'native','acct_fixture','x',false)`); err != nil {
					t.Fatal(err)
				}
				if _, err := db.Exec(ctx, `DELETE FROM commerce.payment_grants WHERE provider='stripe'`); err != nil {
					t.Fatal(err)
				}
			}
			at := time.Now().UTC().Truncate(time.Second).Add(-24 * time.Hour)
			for i, id := range []string{"pi_both", "pi_local"} {
				_, err := db.Exec(ctx, `INSERT INTO commerce.payment_captures(id,source,checkout_id,quote_revision,attempt_id,provider,mode,merchant,connection_generation,payment_reference,provider_order,currency,captured_minor,recorded_at)
 VALUES(gen_random_uuid(),'native',$1,1,1,$2,'test','acct_fixture',1,$1,CASE WHEN $2='paypal' THEN 'order'||$1 ELSE NULL END,'USD',100,$3)`, id, provider, at.Add(time.Duration(i)*time.Second))
				if err != nil {
					t.Fatal(err)
				}
			}
			peer := reportingTransport(func(req *http.Request) (*http.Response, error) {
				var response string
				switch req.URL.Path {
				case "/v1/account":
					response = `{"id":"acct_fixture","object":"account"}`
				case "/v1/oauth2/token":
					response = `{"access_token":"statement-token","expires_in":3600,"token_type":"Bearer"}`
				case "/v1/customer/disputes":
					response = `{"items":[],"links":[]}`
				case "/v1/balance_transactions":
					response = fmt.Sprintf(`{"object":"list","has_more":false,"data":[{"id":"txn_1","type":"charge","created":%d,"source":{"object":"charge","id":"ch_1","payment_intent":"pi_both","amount":101,"currency":"eur","status":"pending"}},{"id":"txn_2","type":"charge","created":%d,"source":{"object":"charge","id":"ch_2","payment_intent":"pi_foreign","amount":200,"currency":"usd","status":"succeeded"}}]}`, at.Unix(), at.Unix())
				case "/v1/reporting/transactions":
					response = fmt.Sprintf(`{"page":1,"total_pages":1,"transaction_details":[{"transaction_info":{"transaction_id":"pi_both","transaction_event_code":"T0006","transaction_status":"P","transaction_amount":{"currency_code":"EUR","value":"1.01"},"transaction_initiation_date":"%s"}},{"transaction_info":{"transaction_id":"pi_foreign","transaction_event_code":"T0006","transaction_status":"S","transaction_amount":{"currency_code":"USD","value":"2.00"},"transaction_initiation_date":"%s"}}]}`, at.Format(time.RFC3339), at.Format(time.RFC3339))
				default:
					return nil, fmt.Errorf("unexpected fixture path %s", req.URL.Path)
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(response)), Header: http.Header{}}, nil
			})
			r.Resolve = func(ctx context.Context, m payments.Merchant) (payments.StatementReader, error) {
				if provider == "stripe" {
					return payments.NewStripeRestricted(ctx, m, "rk_test_fixture", peer)
				}
				return payments.NewPayPalDirect(ctx, m, `{"client_id":"findings","client_secret":"fixture"}`, peer)
			}
			if _, err := r.Turn(ctx); err != nil {
				t.Fatal(err)
			}
			rows, err := admin.List(ctx, 0)
			if err != nil || len(rows) != 5 {
				t.Fatal(rows, err)
			}
			want := map[string]string{"amount": "pi_both", "status": "pi_both", "currency": "pi_both", "missing_at_provider": "pi_local", "missing_in_ledger": "pi_foreign"}
			for _, row := range rows {
				if row.Transaction != want[row.Kind] || row.Status != "open" {
					t.Fatal(row)
				}
				delete(want, row.Kind)
			}
			checkFindingSnapshot(t, r, 5)
		})
	}
}
