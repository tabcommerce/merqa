package orders

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/accounts"
	module "tabcommerce.io/api/internal/modules/orders"
	"tabcommerce.io/platform/pgtest"
)

// site is the order routes over one store's own tables: a tax rate, a stock location and one tracked product.
type site struct {
	t           *testing.T
	db          *pgxpool.Pool
	api         huma.API
	router      http.Handler
	store, user uuid.UUID
	shirt       int64
}

type who func(context.Context) context.Context

func anonymous(ctx context.Context) context.Context { return ctx }

func (s *site) owner(ctx context.Context) context.Context {
	return identity.WithStore(ctx, s.user, s.store)
}

func staff(store uuid.UUID, permissions ...string) who {
	return func(ctx context.Context) context.Context {
		return identity.WithAccess(ctx, accounts.Access{UserID: uuid.New(), StoreID: store, Role: "staff", Permissions: permissions})
	}
}

func newSite(t *testing.T) *site {
	t.Helper()
	db := pgtest.IsolatedPool(t)
	s := &site{t: t, db: db, store: pgtest.Store(t, db), user: uuid.New()}

	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO commerce.store_settings(currency,price_decimals,base_country,base_city,base_postcode,base_address,prices_include_tax,tax_based_on,shipping_tax_class)
			VALUES('EUR',2,'DE','Berlin','10115','Invalidenstr. 1',false,'shipping','inherit')`, []any{}},
		{`INSERT INTO commerce.tax_rates(country_code,state_code,postcode_pattern,city_pattern,tax_class,name,rate,priority,compound,shipping,position)
			VALUES('DE','','','','','VAT',19,1,false,true,0)`, []any{}},
		{`INSERT INTO commerce.stock_locations(location_id,rank,country_code) VALUES(12,1,'DE')`, []any{}},
	} {
		if _, err := db.Exec(t.Context(), q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.QueryRow(t.Context(), `INSERT INTO commerce.products(title,slug,status,product_kind,sku,regular_price,manage_stock,backorders,virtual,tax_status,tax_class,weight)
		VALUES('Shirt','shirt','active','simple','SHIRT',20,true,'no',false,'taxable','',0.25) RETURNING id`).Scan(&s.shirt); err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{`INSERT INTO commerce.stock_owners(owner_id) VALUES($1)`,
		`INSERT INTO commerce.stock_balances(owner_id,location_id,quantity) VALUES($1,12,8)`} {
		if _, err := db.Exec(t.Context(), sql, s.shirt); err != nil {
			t.Fatal(err)
		}
	}
	router := chi.NewRouter()
	s.api = humachi.New(router, huma.DefaultConfig("test", "1"))
	NewHandler(module.New(module.Deps{DB: db})).WithCustomerIDs(func(email string) string { return "page-" + email }).Register(s.api)
	s.router = router
	return s
}

type answer struct {
	status int
	raw    string
	body   map[string]any
}

// data is the answer's data object.
func (a answer) data() map[string]any {
	out, _ := a.body["data"].(map[string]any)
	return out
}

// code is the refusal's error code.
func (a answer) code() string {
	for _, key := range []string{"code", "error"} {
		if s, ok := a.body[key].(string); ok {
			return s
		}
	}
	return ""
}

func (s *site) call(as who, method, path, body string) answer {
	s.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	s.router.ServeHTTP(w, req.WithContext(as(req.Context())))
	out := answer{status: w.Code, raw: w.Body.String()}
	_ = json.Unmarshal(w.Body.Bytes(), &out.body)
	return out
}

func (s *site) want(a answer, status int, code string) answer {
	s.t.Helper()
	if a.status != status || (code != "" && !strings.Contains(a.raw, `"`+code+`"`)) {
		s.t.Fatalf("got %d %s, want %d %s", a.status, a.raw, status, code)
	}
	return a
}

const address = `{"first_name":"Ada","last_name":"Lovelace","company":"","address_1":"Unter den Linden 1","address_2":"","city":"Berlin","state":"","postcode":"10117","country":"DE","email":"ada@example.test","phone":""}`

func (s *site) manual(quantity int) string {
	return fmt.Sprintf(`{"key":%q,"id":0,"expected_version":"","order":{"status":"pending","customer_id":"0","billing":%s,"shipping":%s,"customer_note":"","line_items":[{"product_id":%d,"variation_id":0,"quantity":%d}],"coupon_lines":[]}}`,
		uuid.NewString(), address, address, s.shirt, quantity)
}

// place creates a pending order of the shirt through the manual order route and answers its id and line.
func (s *site) place(quantity int) (id, line int64) {
	s.t.Helper()
	out := s.want(s.call(s.owner, "POST", "/api/v1/orders/manual", s.manual(quantity)), 200, "").data()
	if out["status"] != "saved" {
		s.t.Fatalf("manual order: %v", out)
	}
	id = int64(out["id"].(float64))
	order := s.want(s.call(s.owner, "GET", "/api/v1/orders/"+strconv.FormatInt(id, 10), ""), 200, "").data()
	return id, int64(order["line_items"].([]any)[0].(map[string]any)["id"].(float64))
}

func (s *site) version(id int64) string {
	s.t.Helper()
	return s.want(s.call(s.owner, "GET", fmt.Sprintf("/api/v1/orders/%d/operations", id), ""), 200, "").data()["version"].(string)
}

func (s *site) count(sql string, args ...any) int {
	s.t.Helper()
	var n int
	if err := s.db.QueryRow(s.t.Context(), sql, args...).Scan(&n); err != nil {
		s.t.Fatal(err)
	}
	return n
}

// Every order route refuses a request that carries no session, and one whose member acts in no store,
// before it reads or writes anything. The table must name every registered route.
func TestOrderRoutesRefuseUnauthenticatedRequests(t *testing.T) {
	s := newSite(t)
	id, line := s.place(2)
	version := s.version(id)
	key, hex := uuid.NewString(), strings.Repeat("a", 64)
	shipment := fmt.Sprintf(`{"items":[{"line_item_id":%d,"quantity":1}],"carrier":"DHL","tracking_number":"T1","tracking_url":"","notify_customer":false}`, line)
	operation := fmt.Sprintf(`{"key":%q,"expected_version":%q}`, key, version)
	routes := map[string]string{
		"POST /api/v1/orders/{order_id}/refund-restocks/resolve":               fmt.Sprintf(`{"key":%q,"command_id":%q,"expected_version":%q,"decision":"post","reason":"Verified warehouse stock"}`, key, uuid.NewString(), version),
		"GET /api/v1/orders/{order_id}/lines/{line_id}/artwork/{index}":        "",
		"GET /api/v1/orders/{order_id}/attachments":                            "",
		"POST /api/v1/orders/{order_id}/attachments":                           "",
		"POST /api/v1/orders/{order_id}/attachments/{attachment_id}":           fmt.Sprintf(`{"key":%q,"revision":1,"action":"remove","visible":false}`, key),
		"GET /api/v1/orders/{order_id}/attachments/{attachment_id}/{revision}": "",
		"GET /api/v1/orders/{order_id}/downloads":                              "",
		"POST /api/v1/orders/{order_id}/downloads":                             fmt.Sprintf(`{"key":%q,"grant":%q,"revision":1,"action":"reset"}`, key, key),
		"GET /api/v1/orders":                                                     "",
		"GET /api/v1/orders/{order_id}":                                          "",
		"GET /api/v1/orders/{order_id}/operations":                               "",
		"GET /api/v1/orders/{order_id}/draft":                                    "",
		"GET /api/v1/orders/workspace":                                           "",
		"GET /api/v1/orders/views":                                               "",
		"GET /api/v1/orders/{order_id}/workspace":                                "",
		"GET /api/v1/orders/unmatched-withdrawals":                               "",
		"GET /api/v1/orders/email-sender":                                        "",
		"GET /api/v1/orders/{order_id}/emails/{note_id}":                         "",
		"POST /api/v1/orders/manual":                                             s.manual(1),
		"POST /api/v1/orders/manual/shipping-tax":                                `{"amount":"4.90","billing":` + address + `,"shipping":` + address + `,"line_items":[]}`,
		"POST /api/v1/orders/{order_id}/status":                                  `{"status":"processing"}`,
		"PATCH /api/v1/orders/{order_id}/contact":                                fmt.Sprintf(`{"expected_version":%q,"customer_id":"0","billing":%s,"shipping":%s}`, version, address, address),
		"PATCH /api/v1/orders/{order_id}/customer-note":                          `{"text":"Ring twice"}`,
		"POST /api/v1/orders/{order_id}/notes":                                   `{"text":"Packed","customer_note":false}`,
		"POST /api/v1/orders/{order_id}/refunds":                                 `{"amount":"1.00","restock":false,"refund_payment":false,"idempotency_key":"refund-key-000000001"}`,
		"POST /api/v1/orders/{order_id}/shipments":                               shipment,
		"PUT /api/v1/orders/{order_id}/shipments/{shipment_id}":                  shipment,
		"DELETE /api/v1/orders/{order_id}/shipments/{shipment_id}":               "",
		"POST /api/v1/orders/shipments-preview":                                  fmt.Sprintf(`{"ids":[%d]}`, id),
		"POST /api/v1/orders/shipments-batch":                                    fmt.Sprintf(`{"key":%q,"items":[{"id":%d,"expected_version":%q,"shipment":%s}]}`, key, id, version, shipment),
		"POST /api/v1/orders/{order_id}/cancel":                                  fmt.Sprintf(`{"key":%q,"expected_version":%q,"restock":true,"notify_customer":false}`, key, version),
		"POST /api/v1/orders/{order_id}/company-deposit":                         fmt.Sprintf(`{"key":%q,"expected_version":%q,"action":"receive"}`, key, version),
		"POST /api/v1/orders/{order_id}/mark-paid":                               operation,
		"PUT /api/v1/orders/{order_id}/lines":                                    operation,
		"POST /api/v1/orders/{order_id}/returns":                                 operation,
		"POST /api/v1/orders/{order_id}/operations/recheck":                      operation,
		"POST /api/v1/orders/{order_id}/operations/review":                       fmt.Sprintf(`{"key":%q,"note":"Checked"}`, key),
		"POST /api/v1/orders/{order_id}/invoice":                                 operation,
		"POST /api/v1/orders/{order_id}/invoice/preview":                         `{}`,
		"POST /api/v1/orders/{order_id}/returns/{return_id}/receive":             operation,
		"POST /api/v1/orders/{order_id}/returns/{return_id}/exchange":            operation,
		"POST /api/v1/orders/{order_id}/returns/{return_id}/close":               operation,
		"POST /api/v1/orders/{order_id}/emails/{note_id}/resend":                 fmt.Sprintf(`{"key":%q,"recipient":"me"}`, key),
		"POST /api/v1/orders/{order_id}/locations":                               fmt.Sprintf(`{"moves":[{"item_id":%d,"from_location_id":12,"to_location_id":13,"quantity":1}],"expected_version":%q,"idempotency_key":"location-key-0000001"}`, line, version),
		"POST /api/v1/orders/{order_id}/service-requests/{request_id}":           `{"expected_status":"requested","decision":"approved","response":"Yes"}`,
		"PUT /api/v1/orders/views":                                               fmt.Sprintf(`{"views":[],"expected_version":%q}`, hex),
		"PUT /api/v1/orders/{order_id}/workspace":                                fmt.Sprintf(`{"expected_version":%q,"tags":["vip"],"archived":true}`, hex),
		"POST /api/v1/orders/bulk-annotations":                                   fmt.Sprintf(`{"orders":[{"id":%d,"expected_version":%q}],"add":["vip"],"remove":[]}`, id, hex),
		"POST /api/v1/orders/packing-slips":                                      fmt.Sprintf(`{"ids":[%d]}`, id),
		"POST /api/v1/orders/{order_id}/payment-attention/{attention_id}/handle": "",
		"POST /api/v1/orders/unmatched-withdrawals/{receipt_id}/handle":          "",
	}
	registered := 0
	for path, item := range s.api.OpenAPI().Paths {
		for method, op := range map[string]*huma.Operation{"GET": item.Get, "POST": item.Post, "PUT": item.Put, "PATCH": item.Patch, "DELETE": item.Delete} {
			if op == nil {
				continue
			}
			registered++
			if _, ok := routes[method+" "+path]; !ok {
				t.Errorf("%s %s (%s) is not checked", method, path, op.OperationID)
			}
		}
	}
	if registered != len(routes) {
		t.Errorf("%d routes are registered, %d are checked", registered, len(routes))
	}
	state := func() string {
		var out string
		if err := s.db.QueryRow(t.Context(), `SELECT concat_ws(' ', (SELECT count(*) FROM commerce.order_attachments), (SELECT count(*) FROM commerce.orders WHERE true), (SELECT sum(version) FROM commerce.orders WHERE true),
			(SELECT count(*) FROM commerce.order_notes WHERE true), (SELECT count(*) FROM commerce.order_fulfillments WHERE true),
			(SELECT count(*) FROM commerce.order_refunds WHERE true), (SELECT count(*) FROM commerce.order_operation_receipts WHERE true),
			(SELECT sum(quantity) FROM commerce.stock_balances WHERE true))`).Scan(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	before := state()
	fill := strings.NewReplacer("{line_id}", "1", "{index}", "0", "{attachment_id}", uuid.NewString(), "{revision}", "1", "{order_id}", strconv.FormatInt(id, 10), "{shipment_id}", "1", "{note_id}", "1", "{receipt_id}", "1",
		"{return_id}", uuid.NewString(), "{request_id}", uuid.NewString(), "{attention_id}", "aaaaaaaaaaaa")
	names := make([]string, 0, len(routes))
	for name := range routes {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		method, path, _ := strings.Cut(name, " ")
		if a := s.call(anonymous, method, fill.Replace(path), routes[name]); a.status != 401 || !strings.Contains(a.raw, "unauthenticated") {
			t.Errorf("%s without a session: %d %s", name, a.status, a.raw)
		}
		// A signed-in user who is no member of the store.
		if a := s.call(staff(uuid.Nil, "orders.read", "orders.write", "orders.refund"), method, fill.Replace(path), routes[name]); a.status != 403 {
			t.Errorf("%s without a store: %d %s", name, a.status, a.raw)
		}
	}
	if after := state(); after != before {
		t.Fatalf("a refused request changed the store: %s, was %s", after, before)
	}
}

// A member of another store never reads or changes this store's orders.
func TestOrderRoutesAreScopedToTheStore(t *testing.T) {
	s := newSite(t)
	id, line := s.place(1)
	version := s.version(id)
	peer := newSite(t)
	other := staff(peer.store, "orders.read", "orders.write", "orders.refund")
	path := fmt.Sprintf("/api/v1/orders/%d", id)
	for _, tc := range []struct{ method, path, body string }{
		{"GET", path, ""}, {"GET", path + "/operations", ""},
		{"POST", path + "/status", `{"status":"processing"}`},
		{"POST", path + "/notes", `{"text":"Packed","customer_note":false}`},
		{"PATCH", path + "/customer-note", `{"text":"x"}`},
		{"POST", path + "/shipments", fmt.Sprintf(`{"items":[{"line_item_id":%d,"quantity":1}],"carrier":"","tracking_number":"","tracking_url":"","notify_customer":false}`, line)},
		{"POST", path + "/refunds", `{"amount":"1.00","restock":false,"refund_payment":false,"idempotency_key":"refund-key-000000001"}`},
		{"POST", path + "/company-deposit", fmt.Sprintf(`{"key":%q,"expected_version":%q,"action":"receive"}`, uuid.NewString(), version)},
		{"POST", path + "/mark-paid", fmt.Sprintf(`{"key":%q,"expected_version":%q}`, uuid.NewString(), version)},
	} {
		peer.want(peer.call(other, tc.method, tc.path, tc.body), 404, "order_not_found")
	}
	if list := peer.want(peer.call(other, "GET", "/api/v1/orders", ""), 200, "").data(); len(list["nodes"].([]any)) != 0 {
		t.Fatalf("another store lists the order: %v", list)
	}
	if s.version(id) != version {
		t.Fatal("another store's member changed the order")
	}
}

func TestOrderRoutesOnNativeTables(t *testing.T) {
	s := newSite(t)
	a, line := s.place(2)
	b, _ := s.place(1)
	c, _ := s.place(1)
	path := fmt.Sprintf("/api/v1/orders/%d", a)

	// The list: newest first, paged with its total, filtered by status and searched.
	nodes := func(query string) ([]int64, map[string]any) {
		t.Helper()
		data := s.want(s.call(s.owner, "GET", "/api/v1/orders"+query, ""), 200, "").data()
		var ids []int64
		for _, node := range data["nodes"].([]any) {
			ids = append(ids, int64(node.(map[string]any)["id"].(float64)))
		}
		return ids, data["page_info"].(map[string]any)
	}
	ids, page := nodes("?per_page=2")
	if fmt.Sprint(ids) != fmt.Sprint([]int64{c, b}) || page["has_next_page"] != true || page["has_previous_page"] != false || page["total_count"] != float64(3) || page["end_cursor"] != "2" {
		t.Fatalf("first page: %v %v", ids, page)
	}
	ids, page = nodes("?per_page=2&page=2")
	if fmt.Sprint(ids) != fmt.Sprint([]int64{a}) || page["has_next_page"] != false || page["has_previous_page"] != true || page["total_count"] != float64(3) {
		t.Fatalf("second page: %v %v", ids, page)
	}
	if ids, _ = nodes("?status=completed"); len(ids) != 0 {
		t.Fatalf("completed orders: %v", ids)
	}
	if ids, _ = nodes(fmt.Sprintf("?q=%d", b)); fmt.Sprint(ids) != fmt.Sprint([]int64{b}) {
		t.Fatalf("search by number: %v", ids)
	}
	if ids, _ = nodes("?q=lovelace&status=pending"); len(ids) != 3 {
		t.Fatalf("search by buyer: %v", ids)
	}
	s.want(s.call(s.owner, "GET", "/api/v1/orders?status=shipped", ""), 422, "")
	s.want(s.call(s.owner, "GET", "/api/v1/orders?per_page=101", ""), 422, "")

	// Detail.
	order := s.want(s.call(s.owner, "GET", path, ""), 200, "").data()
	if order["status"] != "pending" || order["total"] != "47.60" || order["total_tax"] != "7.60" || order["currency"] != "EUR" || order["number"] != strconv.FormatInt(a, 10) ||
		order["billing"].(map[string]any)["email"] != "ada@example.test" || len(order["line_items"].([]any)) != 1 || order["fulfillment_status"] != "no_fulfillments" {
		t.Fatalf("detail: %v", order)
	}
	s.want(s.call(s.owner, "GET", "/api/v1/orders/999999999", ""), 404, "order_not_found")
	s.want(s.call(s.owner, "GET", "/api/v1/orders/0", ""), 422, "")

	// Status: the state machine answers 409, an unknown status 422.
	s.want(s.call(s.owner, "POST", path+"/status", `{"status":"shipped"}`), 422, "")
	s.want(s.call(s.owner, "POST", path+"/status", `{"status":"refunded"}`), 422, "")
	if got := s.want(s.call(s.owner, "POST", path+"/status", `{"status":"processing"}`), 200, "").data(); got["status"] != "processing" {
		t.Fatalf("status: %v", got["status"])
	}
	s.want(s.call(s.owner, "POST", path+"/status", `{"status":"pending"}`), 409, "status_transition_refused")

	// Notes: one per idempotency key; the customer note is the order's own field.
	note := `{"text":"Packed with care","customer_note":true,"idempotency_key":"note-key-0000000001"}`
	for range 2 {
		order = s.want(s.call(s.owner, "POST", path+"/notes", note), 200, "").data()
	}
	written := 0
	for _, n := range order["notes"].([]any) {
		if n := n.(map[string]any); n["text"] == "Packed with care" && n["customer_note"] == true {
			written++
		}
	}
	if written != 1 {
		t.Fatalf("the keyed note is on the order %d times", written)
	}
	s.want(s.call(s.owner, "POST", path+"/notes", `{"text":"","customer_note":false}`), 422, "")
	if got := s.want(s.call(s.owner, "PATCH", path+"/customer-note", `{"text":"Ring twice"}`), 200, "").data(); got["customer_note"] != "Ring twice" {
		t.Fatalf("customer note: %v", got["customer_note"])
	}

	// Fulfilment: ship one, replace its tracking, refuse more than is pending, delete it.
	ship := func(quantity int, tracking string) string {
		return fmt.Sprintf(`{"items":[{"line_item_id":%d,"quantity":%d}],"carrier":"DHL","tracking_number":%q,"tracking_url":"https://track.example/%s","notify_customer":false,"idempotency_key":"ship-key-%s-00000000"}`,
			line, quantity, tracking, tracking, tracking)
	}
	order = s.want(s.call(s.owner, "POST", path+"/shipments", ship(1, "T1")), 200, "").data()
	shipments := order["shipments"].([]any)
	if len(shipments) != 1 || order["fulfillment_status"] != "partially_fulfilled" || shipments[0].(map[string]any)["tracking_number"] != "T1" {
		t.Fatalf("shipment: %v %v", order["fulfillment_status"], shipments)
	}
	shipment := strconv.FormatInt(int64(shipments[0].(map[string]any)["id"].(float64)), 10)
	// The same request again ships nothing more.
	if order = s.want(s.call(s.owner, "POST", path+"/shipments", ship(1, "T1")), 200, "").data(); len(order["shipments"].([]any)) != 1 {
		t.Fatalf("a repeated shipment shipped again: %v", order["shipments"])
	}
	s.want(s.call(s.owner, "POST", path+"/shipments", ship(2, "T2")), 422, "quantity_unavailable")
	s.want(s.call(s.owner, "POST", path+"/shipments", `{"items":[],"carrier":"","tracking_number":"","tracking_url":"","notify_customer":false}`), 422, "")
	s.want(s.call(s.owner, "POST", path+"/shipments", strings.Replace(ship(1, "T3"), "https://track.example/T3", "javascript:alert(1)", 1)), 422, "")
	order = s.want(s.call(s.owner, "PUT", path+"/shipments/"+shipment, ship(2, "T4")), 200, "").data()
	if got := order["shipments"].([]any)[0].(map[string]any); got["tracking_number"] != "T4" || order["fulfillment_status"] != "fulfilled" {
		t.Fatalf("replaced shipment: %v %v", order["fulfillment_status"], got)
	}
	s.want(s.call(s.owner, "DELETE", path+"/shipments/"+shipment, ""), 404, "shipment_not_found")
	shipment = strconv.FormatInt(int64(order["shipments"].([]any)[0].(map[string]any)["id"].(float64)), 10)
	s.want(s.call(s.owner, "PUT", path+"/shipments/999", ship(1, "T5")), 404, "shipment_not_found")
	s.want(s.call(s.owner, "DELETE", path+"/shipments/999", ""), 404, "shipment_not_found")
	if order = s.want(s.call(s.owner, "DELETE", path+"/shipments/"+shipment, ""), 200, "").data(); len(order["shipments"].([]any)) != 0 || order["fulfillment_status"] != "no_fulfillments" {
		t.Fatalf("deleted shipment: %v", order["shipments"])
	}

	// Payment and refund: nothing to refund before the payment; the payment needs the version the merchant saw.
	refund := func(amount, key string) string {
		return fmt.Sprintf(`{"amount":%q,"reason":"Too small","items":[{"id":%d,"quantity":1}],"restock":true,"refund_payment":false,"idempotency_key":%q}`, amount, line, key)
	}
	s.want(s.call(s.owner, "POST", path+"/refunds", refund("23.80", "refund-key-000000001")), 409, "not_refundable")
	stale := strings.Repeat("0", 64)
	s.want(s.call(s.owner, "POST", path+"/mark-paid", fmt.Sprintf(`{"key":%q,"expected_version":%q}`, uuid.NewString(), stale)), 409, "edit_conflict")
	s.want(s.call(s.owner, "POST", path+"/mark-paid", `{"key":"not-a-key"}`), 422, "")
	if got := s.want(s.call(s.owner, "POST", path+"/mark-paid", fmt.Sprintf(`{"key":%q,"expected_version":%q}`, uuid.NewString(), s.version(a))), 200, "").data(); got["status"] != "saved" {
		t.Fatalf("mark paid: %v", got)
	}
	for range 2 {
		order = s.want(s.call(s.owner, "POST", path+"/refunds", refund("23.80", "refund-key-000000001")), 200, "").data()
	}
	if order["total_refunded"] != "23.80" || len(order["refunds"].([]any)) != 1 || order["line_items"].([]any)[0].(map[string]any)["refunded_quantity"] != float64(1) {
		t.Fatalf("refund: %v %v", order["total_refunded"], order["refunds"])
	}
	if n := s.count(`SELECT quantity FROM commerce.stock_balances WHERE owner_id=$1`, s.shirt); n != 5 {
		t.Fatalf("stock after four units ordered and one restocked: %d", n)
	}
	s.want(s.call(s.owner, "POST", path+"/refunds", refund("24.00", "refund-key-000000001")), 409, "idempotency_conflict")
	s.want(s.call(s.owner, "POST", path+"/refunds", refund("99.00", "refund-key-000000002")), 422, "refund_invalid")
	s.want(s.call(s.owner, "POST", path+"/refunds", refund("0", "refund-key-000000003")), 422, "refund_invalid")
	s.want(s.call(s.owner, "POST", path+"/refunds", refund("1.00", "short")), 422, "")
	s.want(s.call(s.owner, "POST", path+"/refunds", strings.Replace(refund("1.00", "refund-key-000000004"), `"refund_payment":false`, `"refund_payment":true`, 1)), 422, "gateway_refund_unavailable")

	// What the store keeps no data for yet refuses plainly or reads empty; it never pretends.
	s.want(s.call(s.owner, "PUT", path+"/lines", fmt.Sprintf(`{"key":%q,"expected_version":%q}`, uuid.NewString(), s.version(a))), 422, "order_operation_unsupported")
	s.want(s.call(s.owner, "PUT", path+"/workspace", fmt.Sprintf(`{"expected_version":%q,"tags":["vip"],"archived":false}`, stale)), 409, "edit_conflict")
	s.want(s.call(s.owner, "POST", "/api/v1/orders/unmatched-withdrawals/1/handle", ""), 404, "withdrawal_not_found")
	if inbox := s.want(s.call(s.owner, "GET", "/api/v1/orders/unmatched-withdrawals", ""), 200, "").data(); inbox["available"] != true || len(inbox["items"].([]any)) != 0 {
		t.Fatalf("withdrawals: %v", inbox)
	}
	work := s.want(s.call(s.owner, "GET", "/api/v1/orders/workspace?payment=partially_refunded", ""), 200, "").data()
	if work["total"] != float64(1) || int64(work["items"].([]any)[0].(map[string]any)["id"].(float64)) != a {
		t.Fatalf("workspace: %v", work)
	}
}

// Cancelling with a refund needs the refund permission on top of the write permission.
func TestCancelRefundRequiresRefundPermission(t *testing.T) {
	s := newSite(t)
	id, _ := s.place(1)
	path := fmt.Sprintf("/api/v1/orders/%d", id)
	s.want(s.call(s.owner, "POST", path+"/mark-paid", fmt.Sprintf(`{"key":%q,"expected_version":%q}`, uuid.NewString(), s.version(id))), 200, "")
	cancel := func(field string) string {
		return fmt.Sprintf(`{"key":%q,"expected_version":%q,"restock":true,"notify_customer":false%s}`, uuid.NewString(), s.version(id), field)
	}
	s.want(s.call(staff(s.store, "orders.read", "orders.write"), "POST", path+"/cancel", cancel(`,"refund_amount":"23.80"`)), 403, "permission_required")
	s.want(s.call(staff(s.store, "orders.refund"), "POST", path+"/cancel", cancel("")), 403, "permission_required")
	s.want(s.call(s.owner, "POST", path+"/cancel", cancel(`,"refund_amount":null`)), 422, "")
	s.want(s.call(s.owner, "POST", path+"/cancel", cancel(`,"refund_amount":""`)), 422, "")
	if n := s.count(`SELECT count(*) FROM commerce.orders WHERE id=$1 AND order_state='processing' AND funds_state='paid'`, id); n != 1 {
		t.Fatal("a refused cancellation changed the order")
	}
	// With both, the payment the store took itself is refunded and the order closes, its stock back.
	if got := s.want(s.call(staff(s.store, "orders.write", "orders.refund"), "POST", path+"/cancel", cancel(`,"refund_amount":"23.80"`)), 200, "").data(); got["status"] != "saved" {
		t.Fatalf("cancel: %v", got)
	}
	if n := s.count(`SELECT count(*) FROM commerce.orders WHERE id=$1 AND order_state='cancelled' AND funds_state='refunded' AND refunded_total=23.8`, id); n != 1 {
		t.Fatal("the order is not cancelled and refunded")
	}
	if n := s.count(`SELECT quantity FROM commerce.stock_balances WHERE owner_id=$1`, s.shirt); n != 8 {
		t.Fatalf("stock after the cancellation: %d", n)
	}
}

// The shipping dialog's question: what tax a typed charge carries on the order being written.
func TestManualShippingTaxRoute(t *testing.T) {
	s := newSite(t)
	body := fmt.Sprintf(`{"amount":"4.90","billing":%s,"shipping":%s,"line_items":[{"product_id":%d,"variation_id":0,"quantity":1}]}`, address, address, s.shirt)
	out := s.want(s.call(s.owner, "POST", "/api/v1/orders/manual/shipping-tax", body), 200, "").data()
	rates, _ := out["rates"].([]any)
	if out["tax"] != "0.93" || out["total"] != "5.83" || out["amount"] != "4.90" || len(rates) != 1 {
		t.Fatalf("%v", out)
	}
	s.want(s.call(s.owner, "POST", "/api/v1/orders/manual/shipping-tax", strings.Replace(body, `"4.90"`, `"4.905"`, 1)), 422, "manual_order_invalid")
}

func TestOrderContactEdits(t *testing.T) {
	s := newSite(t)
	id, _ := s.place(1)
	path := fmt.Sprintf("/api/v1/orders/%d/contact", id)
	body := fmt.Sprintf(`{"expected_version":%q,"customer_id":"0","billing":%s,"shipping":%s}`, s.version(id), strings.Replace(address, "ada@", "billing@", 1), strings.Replace(address, "Berlin", "Hamburg", 1))
	saved := s.want(s.call(s.owner, "PATCH", path, body), 200, "").data()
	if saved["shipping"].(map[string]any)["city"] != "Hamburg" || saved["billing"].(map[string]any)["email"] != "billing@example.test" {
		t.Fatal(saved)
	}
	s.want(s.call(s.owner, "PATCH", path, body), 409, "edit_conflict")
}

func TestManualOrderCustomerAccess(t *testing.T) {
	s := newSite(t)
	if _, err := s.db.Exec(t.Context(), `INSERT INTO commerce.customers(id,email) VALUES(42,'profile@example.test')`); err != nil {
		t.Fatal(err)
	}
	input := strings.Replace(s.manual(1), `"customer_id":"0"`, `"customer_id":"42"`, 1)
	input = strings.Replace(input, "ada@example.test", "", 1)
	s.want(s.call(staff(s.store, "orders.write", "orders.read"), "POST", "/api/v1/orders/manual", input), 403, "permission_required")
	if s.count("select count(*) from commerce.orders") != 0 {
		t.Fatal("saved without customer access")
	}
	s.want(s.call(staff(s.store, "orders.write", "orders.read", "customers.read"), "POST", "/api/v1/orders/manual", input), 200, "")
}

func TestOrderPageFollowsLinkedProfile(t *testing.T) {
	s := newSite(t)
	if _, err := s.db.Exec(t.Context(), `INSERT INTO commerce.customers(id,email) VALUES(42,'profile@example.test'),(43,'ada@example.test')`); err != nil {
		t.Fatal(err)
	}
	id, _ := s.place(1)
	path := fmt.Sprintf("/api/v1/orders/%d", id)
	if _, err := s.db.Exec(t.Context(), `UPDATE commerce.orders SET customer_id=42 WHERE id=$1`, id); err != nil {
		t.Fatal(err)
	}
	read := func(as who) any { return s.want(s.call(as, "GET", path, ""), 200, "").data()["customer_page_id"] }
	if got := read(s.owner); got != "page-profile@example.test" {
		t.Errorf("wrong profile: %v", got)
	}
	if got := read(staff(s.store, "orders.read")); got != nil {
		t.Errorf("profile link without permission: %v", got)
	}
	body := fmt.Sprintf(`{"expected_version":%q,"customer_id":"0","billing":%s,"shipping":%s}`, s.version(id), address, address)
	saved := s.want(s.call(s.owner, "PATCH", path+"/contact", body), 200, "").data()
	if saved["customer_page_id"] != nil || read(s.owner) != nil {
		t.Fatal("detached order still links billing email")
	}
}

func TestAdminOrderProfileIDRoundTrip(t *testing.T) {
	s := newSite(t)
	const profile = "9007199254740993"
	if _, err := s.db.Exec(t.Context(), `INSERT INTO commerce.customers(id,email) VALUES(9007199254740992,'wrong@example.test'),(9007199254740993,'ada@example.test')`); err != nil {
		t.Fatal(err)
	}
	const path = "/api/v1/orders/manual"
	for _, invalid := range []string{`0`, `9007199254740993`, `"01"`, `"-1"`, `"9223372036854775808"`, `null`} {
		s.want(s.call(s.owner, "POST", path, strings.Replace(s.manual(1), `"customer_id":"0"`, `"customer_id":`+invalid, 1)), 422, "")
	}
	input := strings.Replace(s.manual(1), `"customer_id":"0"`, `"customer_id":"`+profile+`"`, 1)
	out := s.want(s.call(s.owner, "POST", path, strings.Replace(input, `"pending"`, `"checkout-draft"`, 1)), 200, "").data()
	draft := s.want(s.call(s.owner, "GET", fmt.Sprintf("/api/v1/orders/%.0f/draft", out["id"]), ""), 200, "").data()["order"].(map[string]any)
	if draft["customer_id"] != profile {
		t.Fatalf("draft customer id %v", draft["customer_id"])
	}
	id, _ := s.place(1)
	base := fmt.Sprintf("/api/v1/orders/%d", id)
	body := fmt.Sprintf(`{"expected_version":%q,"customer_id":%q,"billing":%s,"shipping":%s}`, s.version(id), profile, address, address)
	for _, data := range []map[string]any{s.want(s.call(s.owner, "PATCH", base+"/contact", body), 200, "").data(), s.want(s.call(s.owner, "GET", base, ""), 200, "").data()} {
		if data["customer_id"] != profile || data["customer_page_id"] != "page-ada@example.test" {
			t.Fatalf("customer link %v, %v", data["customer_id"], data["customer_page_id"])
		}
	}
}
