package cart

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"testing"
	"time"
)

// A browser that agreed to marketing places a paid order over the cart API: its own user agent and
// address reach the order's private context, and the bus gets exactly one order.conversion.
func TestConsentingCheckoutOverHTTPRecordsOneConversion(t *testing.T) {
	const receipts = `SELECT count(*) FROM commerce.order_operation_receipts WHERE action = 'order.conversion' AND status = 'completed'
	  AND response->>'marketing_consent' = 'true' AND response->>'event_source_url' = 'https://shop.test/checkout'
	  AND response->'user_data'->>'client_user_agent' = 'Mozilla/5.0 (X11; Linux x86_64) Shopper/1.0'
	  AND response->'user_data'->>'client_ip_address' = '192.0.2.1' AND response->'user_data'->>'fbp' = 'fb.1.1700000000000.42'`
	const events = `SELECT count(*) FROM watermill_platform_events e WHERE e.payload->>'store_id' = $1::uuid::text AND e.payload->>'type' = 'order.conversion'
	  AND EXISTS (SELECT FROM commerce.order_operation_receipts r WHERE r.intent_key::text = e.uuid AND r.order_id::text = e.payload->'resource'->>'id')`
	for name, consent := range map[string]string{"marketing granted": "11", "marketing refused": "10"} {
		t.Run(name, func(t *testing.T) {
			a := newAPI(t)
			a.Exec("UPDATE stores SET samples_installed=true, password_enabled=true, sample_payment=true")
			a.Exec(`INSERT INTO meta_conversion_settings(pixel_id, sealed_token, enabled, state) VALUES ('456', '\x00', true, 'active')`)
			tee := a.Product("Tee", "tee", "10")
			b := &browser{api: a, agent: "Mozilla/5.0 (X11; Linux x86_64) Shopper/1.0", cookies: []*http.Cookie{
				{Name: "__Host-merqa_consent", Value: "v1." + a.ID.String() + "." + consent + "." + strconv.FormatInt(time.Now().Unix(), 10)},
				{Name: "_fbp", Value: "fb.1.1700000000000.42"}}}
			b.cart(t, "POST", "/api/storefront/v1/cart/items", fmt.Sprintf(`{"id":%d,"quantity":1}`, tee))
			addresses, _ := json.Marshal(map[string]any{"billing_address": home, "shipping_address": home})
			if got := b.do(t, "PUT", "/api/storefront/v1/checkout/customer", string(addresses)); got.Code != 200 {
				t.Fatalf("customer: %d %s", got.Code, got.Raw)
			}
			body, _ := json.Marshal(map[string]any{"billing_address": home, "shipping_address": home, "payment_method": "merqa_test", "expected_total": 1500, "payment_data": []map[string]string{{"key": "merqa_test_result", "value": "1"}}})
			if got := b.do(t, "POST", "/api/storefront/v1/checkout", string(body)); got.Code != 200 {
				t.Fatalf("submit: %d %s", got.Code, got.Raw)
			}
			want := int64(1)
			if consent != "11" {
				want = 0
			}
			if r, e := a.Count(receipts), a.Count(events, a.ID); r != want || e != want {
				t.Fatalf("%d receipts and %d events, want %d of each", r, e, want)
			}
			if all := a.Count(`SELECT count(*) FROM watermill_platform_events WHERE payload->>'store_id' = $1::uuid::text AND payload->>'type' = 'order.conversion'`, a.ID); all != want {
				t.Fatalf("%d conversion events on the bus, want %d", all, want)
			}
		})
	}
}
