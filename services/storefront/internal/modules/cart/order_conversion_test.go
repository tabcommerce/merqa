package cart

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/storefront/internal/storeapi"
)

const (
	conversionReceipts = `SELECT count(*) FROM commerce.order_operation_receipts WHERE action = 'order.conversion'`
	conversionEvents   = `SELECT count(*) FROM watermill_platform_events WHERE payload->>'store_id' = $1::uuid::text AND payload->>'type' = 'order.conversion'`
)

// browser is the shopper's request as the cart API passes it on: their consent choice and Meta cookies.
func (s shop) browser(marketing bool) *http.Request {
	bits := "10"
	if marketing {
		bits = "11"
	}
	r, _ := http.NewRequest(http.MethodPost, "http://shop.test/api/storefront/v1/checkout", nil)
	r.AddCookie(&http.Cookie{Name: "merqa_consent", Value: "v1." + s.ID.String() + "." + bits + "." + strconv.FormatInt(time.Now().Unix(), 10)})
	r.AddCookie(&http.Cookie{Name: "_fbp", Value: "fb.1.1700000000000.1234567890"})
	r.AddCookie(&http.Cookie{Name: "_fbc", Value: "not-a-click-id"})
	return r
}

// converting is a shop whose merchant enabled conversions and takes the paid-at-once test payment.
func converting(t *testing.T) (shop, int64) {
	t.Helper()
	s := newShop(t)
	s.Gateways("cod")
	s.Exec("UPDATE stores SET samples_installed=true, password_enabled=true, sample_payment=true")
	s.Exec(`INSERT INTO meta_conversion_settings(pixel_id, sealed_token, enabled, state) VALUES ('456', '\x00', true, 'active')`)
	return s, s.Product("Tee", "tee", "10")
}

// buy places one tee as the visit's shopper and returns the order's id.
func (s shop) buy(t *testing.T, v Visit, tee int64, method string) int64 {
	t.Helper()
	_, token := s.add(t, "", tee, 1)
	v.Token = token
	total := s.addressed(t, token).Cart.Total
	in := storeapi.SubmitInput{BillingAddress: home, ShippingAddress: home, PaymentMethod: method, ExpectedTotal: total}
	if method == "merqa_test" {
		in.PaymentData = []storeapi.KeyValue{{Key: "merqa_test_result", Value: "1"}}
	}
	out, _, err := s.svc.Submit(t.Context(), v, in)
	if err != nil {
		t.Fatal(err)
	}
	// A repeated submit answers the same order and records nothing more.
	again, _, err := s.svc.Submit(t.Context(), v, in)
	if err != nil || again.Order.ID != out.Order.ID {
		t.Fatalf("repeated submit: %+v %v", again, err)
	}
	id, _ := strconv.ParseInt(out.Order.ID, 10, 64)
	return id
}

func (s shop) shopper(marketing bool) Visit {
	v := s.visit("")
	v.Shopper = storeapi.Shopper{IP: "198.51.100.22", UserAgent: "Mozilla/5.0 (shopper)"}
	v.Tracking = s.browser(marketing)
	return v
}

// CASE-CONV-WRITTEN: a paid order of a consenting shopper keeps its context and announces itself once.
func TestOrderWritesItsConversionReceipt(t *testing.T) {
	s, tee := converting(t)
	order := s.buy(t, s.shopper(true), tee, "merqa_test")

	var intent uuid.UUID
	var status string
	var raw []byte
	if err := s.DB.QueryRow(t.Context(), `SELECT intent_key, status, response FROM commerce.order_operation_receipts WHERE order_id = $1 AND action = 'order.conversion'`, order).Scan(&intent, &status, &raw); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Consent  bool              `json:"marketing_consent"`
		URL      string            `json:"event_source_url"`
		UserData map[string]string `json:"user_data"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	email := sha256.Sum256([]byte("ada@example.test"))
	want := map[string]string{"client_user_agent": "Mozilla/5.0 (shopper)", "client_ip_address": "198.51.100.22", "fbp": "fb.1.1700000000000.1234567890", "em": hex.EncodeToString(email[:])}
	for k, v := range want {
		if got.UserData[k] != v {
			t.Fatalf("user_data.%s = %q, want %q", k, got.UserData[k], v)
		}
	}
	if status != "completed" || !got.Consent || got.URL != "http://shop.test/checkout" || got.UserData["fbc"] != "" {
		t.Fatalf("receipt %s: %s", status, raw)
	}
	for k, v := range got.UserData {
		if k != "client_user_agent" && k != "client_ip_address" && k != "fbp" && len(v) != 64 {
			t.Fatalf("user_data.%s is not a digest: %q", k, v)
		}
	}

	// The bus carries the reference only: one event, named by the receipt's key.
	rows, err := s.DB.Query(t.Context(), `SELECT uuid, payload FROM watermill_platform_events WHERE payload->>'store_id' = $1::uuid::text AND payload->>'type' = 'order.conversion'`, s.ID)
	if err != nil {
		t.Fatal(err)
	}
	type message struct {
		ID      string
		Payload map[string]any
	}
	events, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (m message, err error) {
		var payload []byte
		if err = row.Scan(&m.ID, &payload); err == nil {
			err = json.Unmarshal(payload, &m.Payload)
		}
		return m, err
	})
	if err != nil || len(events) != 1 {
		t.Fatalf("%d conversion events: %v", len(events), err)
	}
	e := events[0]
	resource, _ := e.Payload["resource"].(map[string]any)
	if e.ID != intent.String() || e.Payload["id"] != intent.String() || e.Payload["version"] != float64(1) || e.Payload["origin"] != "platform" ||
		len(e.Payload) != 7 || len(resource) != 2 || resource["kind"] != "order" || resource["id"] != strconv.FormatInt(order, 10) {
		t.Fatalf("event %s: %v", e.ID, e.Payload)
	}
	if at, err := time.Parse(time.RFC3339, e.Payload["time"].(string)); err != nil || at.IsZero() {
		t.Fatalf("event time %v: %v", e.Payload["time"], err)
	}
	if n := s.Count(conversionReceipts); n != 1 {
		t.Fatalf("%d conversion receipts", n)
	}
}

// CASE-CONSENT-DEFAULT: the market decides what an unanswered shopper means. A market that does not ask
// allows marketing until the shopper opts out (or their browser sends Global Privacy Control); a market
// that asks allows nothing before an explicit grant (storefront-consent.md "Two kinds of market").
func TestConversionFollowsTheMarketsConsentDefault(t *testing.T) {
	const asking = `[{"id":"us","name":"United States","primary":true,"active":true,"countries":["US"],"currency":"USD","currency_decimals":2,"rate":"1","rounding":"none","languages":["en_US"],"consent_mode":"required"}]`
	for _, c := range []struct {
		name, markets, bits, gpc string
		want                     int64
		age                      time.Duration
	}{
		{name: "no-ask market, no choice", want: 1},
		{name: "no-ask market, opted out", bits: "00"},
		{name: "no-ask market, marketing opted out", bits: "10"},
		{name: "no-ask market, global privacy control", gpc: "1"},
		{name: "no-ask market, own choice over global privacy control", bits: "11", gpc: "1", want: 1},
		{name: "asking market, no choice", markets: asking},
		{name: "asking market, granted", markets: asking, bits: "11", want: 1},
		{name: "asking market, analytics only", markets: asking, bits: "10"},
		// An opt-out where the market does not ask has no end date; an old allowance there is still one, and
		// the follow-up window then runs from the order. Where the market asks, a grant ends after 180 days.
		{name: "no-ask market, opted out two years ago", bits: "00", age: 2 * 365 * 24 * time.Hour},
		{name: "no-ask market, marketing opted out two years ago", bits: "10", age: 2 * 365 * 24 * time.Hour},
		{name: "no-ask market, allowed two years ago", bits: "11", want: 1, age: 2 * 365 * 24 * time.Hour},
		{name: "asking market, granted 181 days ago", markets: asking, bits: "11", age: 181 * 24 * time.Hour},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, tee := converting(t)
			if c.markets != "" {
				s.Markets(c.markets)
			}
			v := s.shopper(true)
			v.Tracking, _ = http.NewRequest(http.MethodPost, "http://shop.test/api/storefront/v1/checkout", nil)
			if c.bits != "" {
				v.Tracking.AddCookie(&http.Cookie{Name: "merqa_consent", Value: "v1." + s.ID.String() + "." + c.bits + "." + strconv.FormatInt(time.Now().Add(-c.age).Unix(), 10)})
			}
			v.Tracking.AddCookie(&http.Cookie{Name: "_fbp", Value: "fb.1.1700000000000.1234567890"})
			if c.gpc != "" {
				v.Tracking.Header.Set("Sec-GPC", c.gpc)
			}
			order := s.buy(t, v, tee, "merqa_test")
			var followUp bool
			if err := s.DB.QueryRow(t.Context(), `SELECT coalesce(checkout_marketing_until > now(), false) FROM commerce.orders WHERE id = $1`, order).Scan(&followUp); err != nil {
				t.Fatal(err)
			}
			if receipts, events := s.Count(conversionReceipts), s.Count(conversionEvents, s.ID); receipts != c.want || events != c.want || followUp != (c.want == 1) {
				t.Fatalf("%d receipts, %d events, marketing follow-up %v; want %d", receipts, events, followUp, c.want)
			}
		})
	}
}

// CASE-CONV-MISSING-FIELDS: nothing is kept or announced unless the shopper agreed to marketing, the
// browser sent a user agent, the merchant enabled conversions and the order has something to match on.
func TestNoConversionWithoutConsentAgentOrMatch(t *testing.T) {
	nothing := func(t *testing.T, s shop) {
		t.Helper()
		if receipts, events := s.Count(conversionReceipts), s.Count(conversionEvents, s.ID); receipts != 0 || events != 0 {
			t.Fatalf("%d receipts, %d events", receipts, events)
		}
	}
	for name, change := range map[string]func(shop, *Visit){
		"no marketing consent": func(s shop, v *Visit) { v.Tracking = s.browser(false) },
		"no consent cookie":    func(_ shop, v *Visit) { v.Tracking = nil },
		"global privacy control": func(s shop, v *Visit) {
			s.Markets(`[{"id":"us","name":"United States","primary":true,"active":true,"countries":["US"],"currency":"USD","currency_decimals":2,"rate":"1","rounding":"none","languages":["en_US"],"consent_mode":"required"}]`)
			v.Tracking.Header.Set("Sec-GPC", "1")
		},
		"no user agent":        func(_ shop, v *Visit) { v.Shopper.UserAgent = "" },
		"oversized user agent": func(_ shop, v *Visit) { v.Shopper.UserAgent = strings.Repeat("a", 513) },
		"conversions disabled": func(s shop, _ *Visit) {
			s.Exec(`UPDATE meta_conversion_settings SET enabled = false`)
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, tee := converting(t)
			v := s.shopper(true)
			change(s, &v)
			s.buy(t, v, tee, "merqa_test")
			nothing(t, s)
		})
	}
	// An order always has a billing email, so only the context itself can lack every matching field.
	t.Run("no valid matching field", func(t *testing.T) {
		s, tee := converting(t)
		order := s.buy(t, s.shopper(false), tee, "merqa_test")
		v := s.shopper(true)
		v.Tracking.Header.Del("Cookie")
		v.Tracking.AddCookie(s.browser(true).Cookies()[0])
		v.Shopper.IP = "10.0.0.7" // the proxy's own address
		resolved, err := s.svc.resolve(t.Context(), v)
		if err != nil {
			t.Fatal(err)
		}
		record := func(billing map[string]any) {
			t.Helper()
			if err := pgx.BeginFunc(t.Context(), s.DB, func(tx pgx.Tx) error {
				return s.svc.recordConversion(t.Context(), tx, resolved, order, true, billing)
			}); err != nil {
				t.Fatal(err)
			}
		}
		record(map[string]any{"email": "not an email", "phone": "555 0100", "country": "USA"})
		nothing(t, s)
		// The same call with one valid field is recorded: the refusal above was the missing field.
		record(map[string]any{"email": " Ada@Example.test "})
		if receipts, events := s.Count(conversionReceipts), s.Count(conversionEvents, s.ID); receipts != 1 || events != 1 {
			t.Fatalf("with an email: %d receipts, %d events", receipts, events)
		}
	})
}

// CASE-CONV-DUPLICATE: the receipt and its event belong to the order's transaction.
func TestConversionReceiptIsWrittenOnceWithTheOrder(t *testing.T) {
	s, tee := converting(t)
	v := s.shopper(true)
	// buy submits the same cart twice.
	order := s.buy(t, v, tee, "merqa_test")
	if receipts, events := s.Count(conversionReceipts), s.Count(conversionEvents, s.ID); receipts != 1 || events != 1 {
		t.Fatalf("after a repeated submit: %d receipts, %d events", receipts, events)
	}
	// A refused submit rolls its order back, and nothing of it reaches the receipts or the bus.
	_, token := s.add(t, "", tee, 1)
	v.Token = token
	total := s.addressed(t, token).Cart.Total
	if _, _, err := s.svc.Submit(t.Context(), v, storeapi.SubmitInput{BillingAddress: home, ShippingAddress: home, PaymentMethod: "merqa_test", ExpectedTotal: total + 1}); refused(err) != "total_changed" {
		t.Fatalf("stale total: %v", err)
	}
	resolved, err := s.svc.resolve(t.Context(), v)
	if err != nil {
		t.Fatal(err)
	}
	undone := errors.New("the order's transaction rolls back")
	if err := pgx.BeginFunc(t.Context(), s.DB, func(tx pgx.Tx) error {
		if err := s.svc.recordConversion(t.Context(), tx, resolved, order, true, home); err != nil {
			return err
		}
		return undone
	}); !errors.Is(err, undone) {
		t.Fatal(err)
	}
	if receipts, events := s.Count(conversionReceipts), s.Count(conversionEvents, s.ID); receipts != 1 || events != 1 {
		t.Fatalf("after a rollback: %d receipts, %d events", receipts, events)
	}
}

// Consent is taken at placement; an order paid later keeps its context but announces nothing yet.
func TestUnpaidOrderKeepsItsConversionContextWithoutAnEvent(t *testing.T) {
	s, tee := converting(t)
	order := s.buy(t, s.shopper(true), tee, "cod")
	if pending := s.Count(conversionReceipts+` AND order_id = $1 AND status = 'pending'`, order); pending != 1 {
		t.Fatalf("%d pending conversion receipts", pending)
	}
	if receipts, events := s.Count(conversionReceipts), s.Count(conversionEvents, s.ID); receipts != 1 || events != 0 {
		t.Fatalf("%d receipts, %d events", receipts, events)
	}
}

func TestMatchingFieldsAreNormalizedDigests(t *testing.T) {
	digest := func(s string) string {
		sum := sha256.Sum256([]byte(s))
		return hex.EncodeToString(sum[:])
	}
	got := matchingFields(map[string]any{"email": " Ada@Example.TEST ", "phone": "+1 (512) 555-0100", "first_name": " Ada ", "last_name": "Lovelace", "city": "New York", "state": "tx",
		"postcode": "73301-1234", "country": "us"}, 7)
	want := map[string]string{"em": digest("ada@example.test"), "ph": digest("15125550100"), "fn": digest("ada"), "ln": digest("lovelace"), "ct": digest("newyork"), "st": digest("tx"),
		"zp": digest("73301"), "country": digest("us"), "external_id": digest("7")}
	if len(got) != len(want) {
		t.Fatalf("fields: %v", got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("%s = %q, want %q", k, got[k], v)
		}
	}
	// A national phone number, a long region name and a guest give no field rather than a wrong one.
	if got := matchingFields(map[string]any{"phone": "0512 555 0100", "state": "Texas", "country": "USA", "email": "x"}, 0); len(got) != 0 {
		t.Fatalf("unusable fields: %v", got)
	}
}

func TestCheckoutStoresMarketingPermissionSeparatelyFromMailConsent(t *testing.T) {
	s, tee := converting(t)
	s.Exec(`UPDATE commerce.customers SET accepts_marketing=true;
		INSERT INTO public.klaviyo_settings(sealed_api_key,sealing_key_id,enabled,verified_at) VALUES('fixture','key',true,now())`)
	for _, consent := range []bool{false, true} {
		v := s.shopper(consent)
		v.Customer = "ada"
		id := s.buy(t, v, tee, "merqa_test")
		var granted bool
		var deliveries int
		if err := s.DB.QueryRow(t.Context(), `SELECT coalesce(o.checkout_marketing_until>now(),false),
			(SELECT count(*) FROM klaviyo_deliveries WHERE payload->>'order_id'=o.id::text)
			FROM commerce.orders o WHERE o.id=$1`, id).Scan(&granted, &deliveries); err != nil {
			t.Fatal(err)
		}
		want := 0
		if consent {
			want = 2
		}
		if granted != consent || deliveries != want {
			t.Fatalf("consent %v, saved %v, deliveries %d", consent, granted, deliveries)
		}
	}
}

func TestCheckoutAnalyticsConsentAndDeduplication(t *testing.T) {
	s, tee := converting(t)
	visit := func(granted bool) Visit {
		v := s.shopper(false)
		if !granted {
			v.Tracking.Header.Set("Cookie", "merqa_tracking=denied")
		}
		visit := `{"v":1,"cur":{"s":` + strconv.FormatInt(time.Now().Add(-time.Minute).UnixMilli(), 10) + `,"n":"caac3a884d4a48e492eea8632a6bde30","d":{"p":"/products/tee"}}}`
		v.Tracking.AddCookie(&http.Cookie{Name: "merqa_attribution", Value: url.PathEscape(visit)})
		return v
	}
	count := func(want int) {
		var got int
		if err := s.DB.QueryRow(t.Context(), `SELECT coalesce(sum(converted_sessions),0) FROM commerce.analytics_session_buckets WHERE landing='/products/tee'`).Scan(&got); err != nil || got != want {
			t.Fatalf("got %d sessions, want %d: %v", got, want, err)
		}
	}
	s.buy(t, visit(false), tee, "cod")
	count(0)
	s.buy(t, visit(true), tee, "merqa_test")
	count(1)
	s.buy(t, visit(true), tee, "cod")
	s.buy(t, visit(true), tee, "cod")
	count(1)
}
