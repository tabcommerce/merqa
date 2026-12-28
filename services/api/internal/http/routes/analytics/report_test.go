package analytics

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/accounts"
	module "tabcommerce.io/api/internal/modules/analytics"
	"tabcommerce.io/platform/pgtest"
)

// reportRouter serves the analytics routes for one signed-in owner of store, on 2026-10-22.
func reportRouter(db *pgxpool.Pool, store uuid.UUID) http.Handler {
	r := chi.NewRouter()
	r.Use(identity.Middleware(func(_ context.Context, token string, id uuid.UUID) (accounts.Access, error) {
		access := accounts.Access{UserID: uuid.New()}
		if token == "valid" {
			access.StoreID = store
			access.Role = "owner"
		}
		return access, nil
	}, false))
	now := func() time.Time { return time.Date(2026, 10, 22, 0, 0, 0, 0, time.UTC) }
	NewHandler(module.New(module.Deps{DB: db, Now: now})).Register(humachi.New(r, huma.DefaultConfig("test", "1")))
	return r
}

func reportRequest(r http.Handler, path, token, store string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if token != "" {
		req.AddCookie(&http.Cookie{Name: identity.CookieName, Value: token})
	}
	if store != "" {
		req.Header.Set(identity.StoreHeader, store)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

// The report is the signed-in store's own orders: no other store's, and an error is never a zero.
func TestCommerceReportRoutes(t *testing.T) {
	db := pgtest.Pool(t)
	peer := pgtest.IsolatedPool(t)
	store, other := pgtest.Store(t, db), pgtest.Store(t, peer)
	stores := map[uuid.UUID]*pgxpool.Pool{store: db, other: peer}
	order := func(store uuid.UUID, id int64, currency, total string) {
		t.Helper()
		if _, err := stores[store].Exec(t.Context(), `INSERT INTO commerce.orders( id, number, order_key, source, order_state, funds_state, currency, price_decimals, shop_currency, shop_price_decimals, exchange_rate,
    payment_method, billing_address, subtotal_amount, discount_total, shipping_total, shipping_tax, tax_total, total_amount, refunded_total, created_at)
 VALUES ( $1, $1::bigint::text, 'key-' || $1::bigint::text, 'storefront', 'processing', 'captured', $2, 2, CASE WHEN $2::text='USD' THEN 'USD' END, CASE WHEN $2::text='USD' THEN 2 END, CASE WHEN $2::text='USD' THEN '1' END, 'stripe', '{"email":"buyer@example.test"}',
    $3::numeric, 0, 0, 0, 0, $3::numeric, 0, '2026-10-01T03:00:00Z')`, id, currency, total); err != nil {
			t.Fatal(err)
		}
	}
	order(store, 1, "USD", "12")
	order(other, 1, "USD", "999")
	r := reportRouter(db, store)
	path := "/api/v1/analytics/commerce?start=2026-10-01&end=2026-10-07"
	for _, tc := range []struct {
		token, header string
		status        int
	}{{"", "", 401}, {"valid", "", 200}, {"stranger", store.String(), 403}, {"valid", other.String(), 200}, {"valid", store.String(), 200}} {
		rec := reportRequest(r, path, tc.token, tc.header)
		if rec.Code != tc.status {
			t.Fatalf("expected %d got %d: %s", tc.status, rec.Code, rec.Body)
		}
		if rec.Code != 200 {
			continue
		}
		var out struct {
			Data CommerceReport `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		d := out.Data
		if d.Currency != "USD" || d.Decimals != 2 || d.Timezone != "UTC" || d.Today != "2026-10-22" || d.GeneratedAt != "2026-10-22T00:00:00Z" ||
			d.Current.Start != "2026-10-01" || d.Current.End != "2026-10-07" || d.Previous.Start != "2026-09-24" || d.Previous.End != "2026-09-30" ||
			d.Current.Totals.Sales != 1200 || d.Current.Totals.Orders != 1 || d.Current.Totals.AverageOrderValue == nil || *d.Current.Totals.AverageOrderValue != 1200 ||
			len(d.Current.Daily) != 7 || d.Current.Daily[0].Sales != 1200 || d.Current.Daily[1].Sales != 0 || d.Current.Customers.New != 1 ||
			d.Previous.Totals.Orders != 0 || d.Previous.Totals.AverageOrderValue != nil ||
			d.Current.Attribution == nil || d.Current.Attribution.UnknownOrders != 1 || d.Products == nil || d.LowStock == nil {
			t.Fatal(rec.Body.String())
		}
		// A period without orders has no average, and says so.
		if !strings.Contains(rec.Body.String(), `"average_order_value":null`) {
			t.Fatal(rec.Body.String())
		}
	}
	// A date that is not one, an inverted range, half a range, today with dates, and a day not reached yet.
	for _, query := range []string{"start=bad&end=2026-10-07", "start=2026-02-30&end=2026-03-01", "start=2026-10-08&end=2026-10-07", "start=2026-10-01",
		"today=true&start=2026-10-01&end=2026-10-07", "start=2026-10-20&end=2026-10-23"} {
		if got := reportRequest(r, "/api/v1/analytics/commerce?"+query, "valid", store.String()); got.Code != 422 {
			t.Fatalf("invalid query accepted: %s (%d)", query, got.Code)
		}
	}
	// An order in another currency with no recorded rate cannot be added up.
	order(store, 2, "EUR", "5")
	rec := reportRequest(r, path, "valid", store.String())
	var result struct {
		Data CommerceReport `json:"data"`
	}
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &result) != nil || result.Data.Current.Totals.Sales != 1200 || len(result.Data.Current.CurrencyGroups) != 1 {
		t.Fatalf("order without accounting evidence: %d %s", rec.Code, rec.Body)
	}
	extra := result.Data.Current.CurrencyGroups[0]
	if extra.Currency != "EUR" || !extra.Unknown || extra.Sales != 500 || extra.Orders != 1 {
		t.Fatal(extra)
	}
	// The unknown EUR order counts, but only the USD sale contributes to AOV.
	current := result.Data.Current
	if current.Totals.Orders != 2 || current.Daily[0].Orders != 2 || current.Attribution.Sources[0].Orders != 2 {
		t.Fatalf("missing order in mixed units: %s", rec.Body)
	}
	rec = reportRequest(r, "/api/v1/analytics/commerce?start=2026-10-01&end=2026-10-01", "valid", store.String())
	var single struct{ Data CommerceReport }
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &single) != nil || len(single.Data.Current.Hourly) != 24 {
		t.Fatalf("hourly report: %d %s", rec.Code, rec.Body)
	}
	for _, avg := range []*int64{current.Totals.AverageOrderValue, current.Daily[0].AverageOrderValue,
		current.Attribution.Sources[0].AverageOrderValue, single.Data.Current.Hourly[3].AverageOrderValue} {
		if avg == nil || *avg != 1200 {
			t.Fatalf("unexpected mixed currency average: %v", avg)
		}
	}
	// A later posting appears in the next period, leaving net sales on Oct 1.
	if _, err := db.Exec(t.Context(), `UPDATE commerce.orders SET refunded_total=1 WHERE id=1;
 INSERT INTO commerce.order_refunds(order_id,ledger_refund_id,amount,created_at) VALUES (1,gen_random_uuid(),1,'2026-10-08T00:00Z')`); err != nil {
		t.Fatal(err)
	}
	rec = reportRequest(r, "/api/v1/analytics/commerce?start=2026-10-08&end=2026-10-14", "valid", store.String())
	var posted struct{ Data CommerceReport }
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &posted) != nil {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	want := []CommerceRefundDay{{Date: "2026-10-08", Currency: "USD", Decimals: 2, Amount: 100, Count: 1}}
	if !reflect.DeepEqual(posted.Data.Current.RefundsByDate, want) || posted.Data.Current.Totals.Sales != 0 ||
		posted.Data.Previous.Totals.Sales != 1100 || len(posted.Data.Previous.RefundsByDate) != 0 {
		t.Fatal(rec.Body.String())
	}
}

func TestReportRefundsByDate(t *testing.T) {
	in := module.CommercePeriod{RefundsByDate: []module.CommerceRefundDay{
		{Date: "2026-10-01", Currency: "GBP", Decimals: 3, Unknown: true, Amount: 1250, Count: 2},
	}}
	body, err := json.Marshal(periodDTO(in))
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Rows []map[string]any `json:"refunds_by_date"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatal(err)
	}
	want := []map[string]any{{"date": "2026-10-01", "currency": "GBP", "decimals": 3.0, "unknown_basis": true, "amount": 1250.0, "count": 2.0}}
	if !reflect.DeepEqual(out.Rows, want) {
		t.Fatalf("posted refund groups = %v, want %v", out.Rows, want)
	}
}

func TestCommerceReportCarriesSessions(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	peer := pgtest.IsolatedPool(t)
	other := pgtest.Store(t, peer)
	stores := map[uuid.UUID]*pgxpool.Pool{store: db, other: peer}
	for _, row := range []struct {
		store uuid.UUID
		day   string
		n     int
	}{{store, "2026-10-02", 4}, {store, "2026-09-30", 50}, {other, "2026-10-03", 70}} {
		if _, err := stores[row.store].Exec(context.Background(), `INSERT INTO session_drops(day,sessions) VALUES($1,$2)`, row.day, row.n); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(t.Context(), `INSERT INTO commerce.analytics_session_buckets(bucket_start,channel,sessions,cart_sessions,checkout_sessions) VALUES('2026-10-02 00:00Z','organic_search',30,7,3), ('2026-10-02 01:00Z','direct',10,2,1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := peer.Exec(t.Context(), `INSERT INTO commerce.analytics_session_buckets(bucket_start,channel,sessions,cart_sessions,checkout_sessions) VALUES('2026-09-01 02:00Z','direct',99,2,1)`); err != nil {
		t.Fatal(err)
	}
	rec := reportRequest(reportRouter(db, store), "/api/v1/analytics/commerce?start=2026-10-01&end=2026-10-02", "valid", store.String())
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	var out struct {
		Data struct {
			SessionsSince   *string `json:"sessions_since"`
			SessionsDropped int64   `json:"sessions_dropped"`
			Current         struct {
				Sessions *struct {
					Totals   struct{ Sessions, CartSessions, CheckoutSessions int64 } `json:"totals"`
					Complete bool                                                     `json:"complete"`
					Daily    []struct {
						Date     string `json:"date"`
						Sessions *int64 `json:"sessions"`
					} `json:"daily"`
					Channels []struct {
						Key      string `json:"key"`
						Sessions int64  `json:"sessions"`
					} `json:"channels"`
				} `json:"sessions"`
			} `json:"current"`
			Previous struct {
				Sessions *json.RawMessage `json:"sessions"`
			} `json:"previous"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	d := out.Data
	s := d.Current.Sessions
	if d.SessionsSince == nil || *d.SessionsSince != "2026-10-02" || s == nil || s.Complete || s.Totals.Sessions != 40 {
		t.Fatalf("sessions block: %s", rec.Body)
	}
	if len(s.Daily) != 2 || s.Daily[0].Sessions != nil || s.Daily[1].Sessions == nil || *s.Daily[1].Sessions != 40 {
		t.Fatalf("days before tracking must stay null, not 0: %s", rec.Body)
	}
	if len(s.Channels) != 2 || s.Channels[0].Key != "organic_search" || s.Channels[0].Sessions != 30 {
		t.Fatalf("breakdown: %s", rec.Body)
	}
	if d.Previous.Sessions != nil && string(*d.Previous.Sessions) != "null" {
		t.Fatalf("a period without counts must be null: %s", rec.Body)
	}
	// Only this store's drops inside the current period.
	if d.SessionsDropped != 4 {
		t.Fatalf("dropped %d, want 4", d.SessionsDropped)
	}
}

// Converted sessions reach the Admin API with their nulls preserved; a report
// that does not count them reads as null, never 0 (commerce-analytics.md "Sessions").
func TestCommerceReportCarriesConvertedSessions(t *testing.T) {
	serve := func(body string) map[string]any {
		t.Helper()
		var report module.CommerceReport
		if err := json.Unmarshal([]byte(body), &report); err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(reportDTO(report))
		if err != nil {
			t.Fatal(err)
		}
		var out map[string]any
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	at := func(v any, path ...any) any {
		for _, p := range path {
			switch k := p.(type) {
			case string:
				m, _ := v.(map[string]any)
				if _, ok := m[k]; !ok {
					return "absent"
				}
				v = m[k]
			case int:
				a, _ := v.([]any)
				if k >= len(a) {
					return "absent"
				}
				v = a[k]
			}
		}
		return v
	}
	hours := func(first string) string {
		out := []string{first}
		for h := 1; h < 24; h++ {
			out = append(out, fmt.Sprintf(`{"hour":%d,"sessions":0,"cart_sessions":0,"checkout_sessions":0,"converted_sessions":null}`, h))
		}
		return "[" + strings.Join(out, ",") + "]"
	}
	report := func(converted bool) string {
		c := func(v string) string {
			if !converted {
				return ""
			}
			return `,"converted_sessions":` + v
		}
		since := ""
		if converted {
			since = `"conversions_since":"2026-10-02",`
		}
		return `{"currency":"USD","decimals":2,"timezone":"UTC","today":"2026-10-22","generated_at":"2026-10-22T00:00:00Z",
			"sessions_since":"2026-10-01",` + since + `
			"current":{"start":"2026-10-02","end":"2026-10-02","totals":{"sales":1200,"orders":9},
				"sessions":{"totals":{"sessions":40,"cart_sessions":9,"checkout_sessions":4` + c("3") + `},"complete":true,
					"daily":[{"date":"2026-10-02","sessions":40,"cart_sessions":9,"checkout_sessions":4` + c("3") + `}],
					"hourly":` + strings.Replace(hours(`{"hour":0,"sessions":40,"cart_sessions":9,"checkout_sessions":4`+c("3")+`}`), `,"converted_sessions":null`, c("null"), -1) + `,
					"channels":[{"key":"email","sessions":30,"cart_sessions":7,"checkout_sessions":3` + c("2") + `}],"sources":[],"landing_pages":[],"devices":[],"countries":[]}},
			"previous":{"start":"2026-10-01","end":"2026-10-01","totals":{"sales":0,"orders":0},
				"sessions":{"totals":{"sessions":5,"cart_sessions":0,"checkout_sessions":0` + c("null") + `},"complete":true,
					"daily":[{"date":"2026-10-01","sessions":5,"cart_sessions":0,"checkout_sessions":0` + c("null") + `}],
					"channels":[],"sources":[],"landing_pages":[],"devices":[],"countries":[]}},
			"products":[],"low_stock":[],"low_stock_total":0}`
	}
	now := serve(report(true))
	for _, tc := range []struct {
		path []any
		want any
	}{
		{[]any{"conversions_since"}, "2026-10-02"},
		{[]any{"current", "sessions", "totals", "converted_sessions"}, 3.0},
		{[]any{"current", "sessions", "daily", 0, "converted_sessions"}, 3.0},
		{[]any{"current", "sessions", "hourly", 0, "converted_sessions"}, 3.0},
		{[]any{"current", "sessions", "hourly", 1, "converted_sessions"}, nil},
		{[]any{"current", "sessions", "channels", 0, "converted_sessions"}, 2.0},
		{[]any{"previous", "sessions", "totals", "converted_sessions"}, nil},
		{[]any{"previous", "sessions", "daily", 0, "converted_sessions"}, nil},
		{[]any{"current", "totals", "orders"}, 9.0},
	} {
		if got := at(now, tc.path...); got != tc.want {
			t.Errorf("counted %v = %v, want %v", tc.path, got, tc.want)
		}
	}
	old := serve(report(false))
	for _, path := range [][]any{{"conversions_since"}, {"current", "sessions", "totals", "converted_sessions"}, {"current", "sessions", "daily", 0, "converted_sessions"},
		{"current", "sessions", "hourly", 0, "converted_sessions"}, {"current", "sessions", "channels", 0, "converted_sessions"}} {
		if got := at(old, path...); got != nil {
			t.Errorf("not counted %v = %v, want null", path, got)
		}
	}
}

func TestRemovedGA4Routes(t *testing.T) {
	r := chi.NewRouter()
	api := humachi.New(r, huma.DefaultConfig("test", "1"))
	NewHandler(module.New(module.Deps{})).Register(api)
	for path := range api.OpenAPI().Paths {
		if strings.Contains(path, "/ga4") || strings.Contains(path, "/traffic") {
			t.Errorf("retired analytics route still registered: %s", path)
		}
	}
}

// There is no merchant switch (analytics.md "Always on"): the settings routes are gone.
func TestSessionsSwitchRoutesGone(t *testing.T) {
	r := chi.NewRouter()
	api := humachi.New(r, huma.DefaultConfig("test", "1"))
	NewHandler(module.New(module.Deps{})).Register(api)
	if _, ok := api.OpenAPI().Paths["/api/v1/analytics/sessions"]; ok {
		t.Error("the sessions switch route is still registered")
	}
	if got := reflect.TypeOf(CommerceReport{}); hasJSONField(got, "sessions_enabled") {
		t.Error("the report still carries sessions_enabled")
	}
}

func hasJSONField(t reflect.Type, name string) bool {
	for i := 0; i < t.NumField(); i++ {
		if strings.Split(t.Field(i).Tag.Get("json"), ",")[0] == name {
			return true
		}
	}
	return false
}

// The sales breakdown reaches the Admin API wherever the report has it, and
// stays absent (not 0) where it has none.
func TestReportSalesBreakdownPassesThrough(t *testing.T) {
	n := func(v int64) *int64 { return &v }
	parts := module.CommerceParts{GrossSales: n(6000), Discounts: n(1000), Returns: n(0), Shipping: n(2000), Taxes: n(700)}
	in := module.CommercePeriod{Start: "2020-04-01", End: "2020-04-01",
		Totals: module.CommerceTotals{Sales: 7700, Orders: 1, CommerceParts: parts},
		Daily:  []module.CommerceDay{{Date: "2020-04-01", Sales: 7700, Orders: 1, CommerceParts: parts}},
		Hourly: []module.CommerceHour{{Hour: 8, Sales: n(7700), Orders: n(1), CommerceParts: parts}, {Hour: 9}}}
	body, err := json.Marshal(periodDTO(in))
	if err != nil {
		t.Fatal(err)
	}
	const want = `"gross_sales":6000,"discounts":1000,"returns":0,"shipping":2000,"taxes":700`
	if got := strings.Count(string(body), want); got != 3 {
		t.Fatalf("breakdown in totals, day and hour: %d in %s", got, body)
	}
	old, _ := json.Marshal(periodDTO(module.CommercePeriod{Daily: []module.CommerceDay{{Date: "2020-04-01", Sales: 1}}}))
	if strings.Contains(string(old), "gross_sales") {
		t.Fatalf("a report without the breakdown must not show a zero one: %s", old)
	}
}

func TestReportHasNoPaymentModeExclusionCount(t *testing.T) {
	var in module.CommercePeriod
	if err := json.Unmarshal([]byte(`{"totals":{"orders":1},"test_orders":11}`), &in); err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(periodDTO(in))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), "test_orders") || !strings.Contains(string(body), `"orders":1`) {
		t.Fatalf("expected one order and no separate exclusion count: %s", body)
	}
}

func TestNativeSessionBreakdownsAndConversions(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	_, err := db.Exec(t.Context(), `
 INSERT INTO commerce.analytics_session_buckets(bucket_start,channel,sessions,cart_sessions,checkout_sessions)
 VALUES ('2026-10-01 12:00Z','direct',10,1,1);
 INSERT INTO commerce.analytics_session_buckets(bucket_start,channel,source,landing,device,country,sessions,cart_sessions,checkout_sessions,converted_sessions)
 VALUES ('2026-10-02 12:00Z','email','list','/a','mobile','US',3,2,1,0),
 ('2026-10-02 12:00Z','email','list','/b','desktop','CA',1,1,1,2);`)
	if err != nil {
		t.Fatal(err)
	}
	rec := reportRequest(reportRouter(db, store), "/api/v1/analytics/commerce?start=2026-10-02&end=2026-10-02", "valid", store.String())
	var out struct{ Data module.CommerceReport }
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	r := out.Data
	s := r.Current.Sessions
	if s == nil || r.ConversionsSince == nil || *r.ConversionsSince != "2026-10-02" || r.Previous.Sessions.Totals.ConvertedSessions != nil || len(r.Previous.Sessions.Devices) != 0 || s.Totals.ConvertedSessions == nil || *s.Totals.ConvertedSessions != 2 || *s.Daily[0].ConvertedSessions != 2 || *s.Hourly[12].ConvertedSessions != 2 || *s.Hourly[11].ConvertedSessions != 0 {
		t.Fatalf("coverage: %s", rec.Body)
	}
	for key, rows := range map[string][]module.SessionBreakdown{"email": s.Channels, "list": s.Sources, "/a": s.LandingPages, "mobile": s.Devices, "US": s.Countries} {
		if len(rows) == 0 || rows[0].Key != key || rows[0].ConvertedSessions == nil || (len(rows) == 1 && *rows[0].ConvertedSessions != 2) || (len(rows) == 2 && *rows[1].ConvertedSessions != 1) {
			t.Fatalf("%s: %+v", key, rows)
		}
	}
}

func TestProductSalesTotalBeforeTopFiftyLimit(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	_, err := db.Exec(t.Context(), `
 INSERT INTO commerce.orders(id,order_state,funds_state,currency,price_decimals,shop_currency,shop_price_decimals,exchange_rate,payment_method,subtotal_amount,shipping_total,total_amount,created_at)
 VALUES (1,'processing','captured','USD',2,'USD',2,'1','stripe',51,5,56,'2026-10-01 12:00Z');
 INSERT INTO commerce.order_lines(order_id,product_id,title,quantity,total_net)
 SELECT 1,i,'Product '||i,1,1 FROM generate_series(1,51) i`)
	if err != nil {
		t.Fatal(err)
	}
	rec := reportRequest(reportRouter(db, store), "/api/v1/analytics/commerce?start=2026-10-01&end=2026-10-01", "valid", store.String())
	var out struct {
		Data struct {
			Products []CommerceProduct `json:"products"`
			Total    int64             `json:"product_sales_total"`
			Current  CommercePeriod    `json:"current"`
		}
	}
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	var visible int64
	for _, p := range out.Data.Products {
		visible += p.Sales
	}
	if len(out.Data.Products) != 50 || visible != 5000 || out.Data.Total != 5100 || out.Data.Current.Totals.Sales != 5600 {
		t.Fatalf("rows %d visible %d all %d store %d", len(out.Data.Products), visible, out.Data.Total, out.Data.Current.Totals.Sales)
	}
}
