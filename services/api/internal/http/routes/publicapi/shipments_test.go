package publicapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/http/openapi"
	"tabcommerce.io/api/internal/http/routes/publicapi"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/discounts"
	"tabcommerce.io/api/internal/modules/integrations"
	"tabcommerce.io/api/internal/modules/orders"
	"tabcommerce.io/api/internal/modules/products"
	"tabcommerce.io/api/internal/modules/stores"
	"tabcommerce.io/platform/pgtest"
)

// orderShop is a store whose orders live in its own tables, behind the public API's order and shipment routes.
type orderShop struct {
	*publicHarness
	orders *orders.Service
	actor  audit.Actor
	// tee is tracked and weighs 0.3 kg; cap is not tracked and has no weight.
	tee, cap int64
}

var parisian = orders.OrderAddress{FirstName: "Ada", LastName: "Lovelace", Address1: "1 Rue", City: "Paris", Postcode: "75001", Country: "FR", Email: "ada@example.test", Phone: "555-0100"}

// seedOrderShop gives the store what a native order needs: its settings, two stock locations and two products.
func seedOrderShop(t *testing.T, db *pgxpool.Pool, store uuid.UUID) (tee, cap int64) {
	t.Helper()
	ctx := context.Background()

	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO commerce.store_settings(currency,price_decimals,base_country,base_city,base_postcode,base_address,prices_include_tax,tax_based_on,shipping_tax_class)
		VALUES('EUR',2,'FR','Paris','75001','1 Rue',false,'shipping','inherit')`)
	exec(`INSERT INTO commerce.stock_locations(location_id,rank,country_code) VALUES(3,1,'FR'), (5,2,'DE')`)
	product := func(title, price string, tracked bool, weight any) (id int64) {
		if err := db.QueryRow(ctx, `INSERT INTO commerce.products(title,slug,status,product_kind,sku,regular_price,manage_stock,backorders,virtual,tax_status,tax_class,weight)
			VALUES($1,lower($1),'active','simple',upper($1),$2::numeric,$3,'no',false,'taxable','',$4::numeric) RETURNING id`, title, price, tracked, weight).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	tee, cap = product("Tee", "20.00", true, "0.3"), product("Cap", "7.50", false, nil)
	exec(`INSERT INTO commerce.stock_owners(owner_id) VALUES($1)`, tee)
	return tee, cap
}

func shipmentHarness(t *testing.T) *orderShop {
	t.Helper()
	db := pgtest.IsolatedPool(t)
	ctx := context.Background()
	h := &publicHarness{t: t, db: db, store: pgtest.Store(t, db), user: uuid.New()}
	if _, e := db.Exec(ctx, `INSERT INTO users(id,email,name,password_hash) VALUES($1,$2,'API owner','test')`, h.user, h.user.String()+"@example.test"); e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { db.Exec(ctx, `DELETE FROM users WHERE id=$1`, h.user) })
	if _, e := db.Exec(ctx, `INSERT INTO memberships(user_id,role) VALUES($1,'owner')`, h.user); e != nil {
		t.Fatal(e)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	h.tokens = integrations.New(integrations.Deps{DB: db, Now: time.Now, Logger: logger})
	log := audit.New(audit.Deps{DB: db, Logger: logger})
	s := &orderShop{publicHarness: h, orders: orders.New(orders.Deps{DB: db, Audit: log, Logger: logger}), actor: audit.Actor{StoreID: h.store, UserID: h.user}}
	s.tee, s.cap = seedOrderShop(t, db, h.store)
	shop := func(context.Context, uuid.UUID) (stores.PublicShop, error) {
		return stores.PublicShop{Name: "Shop", Currency: "EUR", WeightUnit: "kg"}, nil
	}
	h.router = chi.NewRouter()
	publicapi.NewHandler(h.tokens, products.New(products.Deps{DB: db, Audit: log}), nil, discounts.New(discounts.Deps{DB: db, Audit: log}), shop).
		WithOrders(s.orders).
		Register(openapi.NewPublicAPI(h.router, "development", logger))
	return s
}

func (s *orderShop) exec(sql string, args ...any) {
	s.t.Helper()
	if _, err := s.db.Exec(context.Background(), sql, args...); err != nil {
		s.t.Fatal(err)
	}
}

// stock puts units of the tee at a location.
func (s *orderShop) stock(location, quantity int64) {
	s.t.Helper()

	s.exec(`INSERT INTO commerce.stock_balances(owner_id,location_id,quantity) VALUES($1,$2,$3)`, s.tee, location, quantity)
}

// placeOrder writes a pending order through the orders service and answers its id and line ids.
func placeOrder(t *testing.T, svc *orders.Service, actor audit.Actor, order orders.ManualOrder) (int64, []int64) {
	t.Helper()
	order.Status, order.Billing, order.Shipping = "pending", parisian, parisian
	out, err := svc.SaveManual(context.Background(), actor, orders.ManualInput{Key: uuid.NewString(), Order: order})
	if err != nil || out.Status != "saved" {
		t.Fatalf("order: %+v %v", out, err)
	}
	made, err := svc.Get(context.Background(), actor.StoreID, out.ID)
	if err != nil {
		t.Fatal(err)
	}
	var lines []int64
	for _, l := range made.LineItems {
		lines = append(lines, l.ID)
	}
	return out.ID, lines
}

func (s *orderShop) order(lines ...orders.ManualLine) (int64, []int64) {
	s.t.Helper()
	return placeOrder(s.t, s.orders, s.actor, orders.ManualOrder{LineItems: lines})
}

func (s *orderShop) fulfillments(order int64) int {
	s.t.Helper()
	var n int
	if err := s.db.QueryRow(context.Background(), `SELECT count(*) FROM commerce.order_fulfillments WHERE order_id=$1 AND status='fulfilled'`, order).Scan(&n); err != nil {
		s.t.Fatal(err)
	}
	return n
}

func shipmentBody(line int64, quantity int) string {
	return fmt.Sprintf(`{"idempotency_key":"shippo-label-req_000000000001","items":[{"line_item_id":%d,"quantity":%d}],"carrier":"USPS","tracking_number":"9400111899223344556677","tracking_url":"https://tools.usps.com/go/TrackConfirmAction?tLabels=9400111899223344556677","notify_customer":true}`, line, quantity)
}

type shipmentAnswer struct {
	Data struct {
		Shipment struct {
			ID             int64  `json:"id"`
			Status         string `json:"status"`
			Carrier        string `json:"carrier"`
			TrackingNumber string `json:"tracking_number"`
			ShippedAt      string `json:"shipped_at"`
			LocationID     *int64 `json:"location_id"`
			Items          []struct {
				LineItemID int64 `json:"line_item_id"`
				Quantity   int   `json:"quantity"`
			} `json:"items"`
		} `json:"shipment"`
		Created bool `json:"created"`
	} `json:"data"`
}

// A shipment an app writes is the order's fulfilment in the store's own tables: written once per
// installation and key, checked against what the order still has to ship, and read back by the order.
func TestShipmentWritesTheNativeFulfillment(t *testing.T) {
	s := shipmentHarness(t)
	s.stock(3, 5)
	id, lines := s.order(orders.ManualLine{ProductID: s.tee, Quantity: 3})
	path := fmt.Sprintf("/orders/%d/shipments", id)
	tok, installation := s.credential("orders.read", "shipments.write")

	w := s.call("POST", path, shipmentBody(lines[0], 1), tok)
	if w.Code != 201 {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	var first shipmentAnswer
	_ = json.Unmarshal(w.Body.Bytes(), &first)
	made := first.Data.Shipment
	if !first.Data.Created || made.ID < 1 || made.Status != "fulfilled" || made.Carrier != "USPS" || made.TrackingNumber != "9400111899223344556677" || made.ShippedAt == "" ||
		len(made.Items) != 1 || made.Items[0].LineItemID != lines[0] || made.Items[0].Quantity != 1 || made.LocationID == nil || *made.LocationID != 3 {
		t.Fatalf("created shipment: %s", w.Body.String())
	}
	// The fulfilment is a row of the order, from the location its line is planned at.
	var n int
	if err := s.db.QueryRow(t.Context(), `SELECT count(*) FROM commerce.order_fulfillments f WHERE order_id=$1 AND location_id=3 AND status='fulfilled'
		AND tracking_company='USPS' AND tracking_number='9400111899223344556677' AND tracking_url LIKE 'https://tools.usps.com/%' AND notify_customer
		AND (SELECT count(*) FROM commerce.order_fulfillment_lines l WHERE l.order_id=f.order_id AND l.fulfillment_id=f.id)=1
        AND EXISTS (SELECT FROM commerce.order_fulfillment_lines l WHERE l.fulfillment_id=f.id AND l.line_id=$2 AND l.quantity=1)`, id, lines[0]).Scan(&n); err != nil || n != 1 {
		t.Fatalf("fulfilment rows: %d %v", n, err)
	}
	// Its receipt names the installation, never the app's own key.
	var receipt string
	if err := s.db.QueryRow(t.Context(), `SELECT response::text FROM commerce.order_operation_receipts WHERE order_id=$1 AND action='order.app_shipment'`, id).Scan(&receipt); err != nil ||
		!strings.Contains(receipt, installation.String()) || strings.Contains(receipt, "req_000000000001") {
		t.Fatalf("receipt: %s %v", receipt, err)
	}
	if err := s.db.QueryRow(t.Context(), `SELECT count(*) FROM audit_events WHERE action='order.create_shipment'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("audited shipments: %d %v", n, err)
	}

	// The same key again answers the same shipment and writes nothing.
	w = s.call("POST", path, shipmentBody(lines[0], 1), tok)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"created":false`) || !strings.Contains(w.Body.String(), fmt.Sprintf(`"id":%d`, made.ID)) || s.fulfillments(id) != 1 {
		t.Fatalf("repeat: %d %s (%d fulfilments)", w.Code, w.Body.String(), s.fulfillments(id))
	}
	// Another installation using the same key makes its own shipment.
	other := s.token("orders.read", "shipments.write")
	var second shipmentAnswer
	if w := s.call("POST", path, shipmentBody(lines[0], 1), other); w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &second) != nil || second.Data.Shipment.ID == made.ID || s.fulfillments(id) != 2 {
		t.Fatalf("other installation, same key: %d %s", w.Code, w.Body.String())
	}

	// Invalid input is refused before anything is read: a short key, no items, a script URL.
	for _, bad := range []string{
		fmt.Sprintf(`{"idempotency_key":"short","items":[{"line_item_id":%d,"quantity":1}]}`, lines[0]),
		`{"idempotency_key":"shippo-label-req_000000000009","items":[]}`,
		fmt.Sprintf(`{"idempotency_key":"shippo-label-req_000000000009","items":[{"line_item_id":%d,"quantity":1}],"tracking_url":"javascript:alert(1)"}`, lines[0]),
	} {
		if w := s.call("POST", path, bad, tok); w.Code != 422 {
			t.Errorf("bad body %s: %d %s", bad, w.Code, w.Body.String())
		}
	}
	// One unit is still pending: two are refused, as is a line of another order.
	fresh := func(body string) string { return strings.Replace(body, "0001", "0002", 1) }
	if w := s.call("POST", path, fresh(shipmentBody(lines[0], 2)), tok); w.Code != 422 || errorCode(w) != "quantity_unavailable" {
		t.Errorf("more than pending: %d %s", w.Code, w.Body.String())
	}
	if w := s.call("POST", path, fresh(shipmentBody(lines[0]+100000, 1)), tok); w.Code != 422 || errorCode(w) != "unknown_line" {
		t.Errorf("unknown line: %d %s", w.Code, w.Body.String())
	}
	if w := s.call("POST", "/orders/999999999/shipments", shipmentBody(lines[0], 1), tok); w.Code != 404 || errorCode(w) != "order_not_found" {
		t.Errorf("unknown order: %d %s", w.Code, w.Body.String())
	}
	if s.fulfillments(id) != 2 {
		t.Fatalf("a refused shipment was written: %d fulfilments", s.fulfillments(id))
	}

	// The order reads its shipments back and what is left to ship.
	w = s.call("GET", fmt.Sprintf("/orders/%d", id), "", tok)
	var order struct {
		Data struct {
			LineItems []struct {
				PendingQuantity int `json:"pending_quantity"`
			} `json:"line_items"`
			Shipments []struct {
				ID int64 `json:"id"`
			} `json:"shipments"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &order); err != nil || w.Code != 200 || len(order.Data.Shipments) != 2 || order.Data.LineItems[0].PendingQuantity != 1 {
		t.Fatalf("order after shipping: %d %s", w.Code, w.Body.String())
	}

	// Another store's installation never reaches the order, and a closed order takes no shipment.
	foreign := shipmentHarness(t)
	theirs := foreign.token("orders.read", "shipments.write")
	if w := foreign.call("POST", path, shipmentBody(lines[0], 1), theirs); w.Code != 404 || errorCode(w) != "order_not_found" {
		t.Errorf("another store's installation: %d %s", w.Code, w.Body.String())
	}
	closed, closedLines := s.order(orders.ManualLine{ProductID: s.tee, Quantity: 1})
	if _, err := s.orders.SetStatus(t.Context(), s.actor, closed, "cancelled"); err != nil {
		t.Fatal(err)
	}
	if w := s.call("POST", fmt.Sprintf("/orders/%d/shipments", closed), shipmentBody(closedLines[0], 1), tok); w.Code != 409 || errorCode(w) != "order_closed" {
		t.Errorf("shipping a cancelled order: %d %s", w.Code, w.Body.String())
	}
}

func TestAppShipmentsRequireShipmentWrite(t *testing.T) {
	s := shipmentHarness(t)
	s.stock(3, 5)
	id, lines := s.order(orders.ManualLine{ProductID: s.tee, Quantity: 2})
	path := fmt.Sprintf("/orders/%d/shipments", id)
	ctx := context.Background()
	made, err := s.tokens.Create(ctx, s.user, s.store, integrations.CreateRequest{ID: uuid.New(), Name: "Catalog reader", Scopes: []string{"products.read"}, ExpiresAt: time.Now().Add(48 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	readOnly := s.token("orders.read")
	for _, tok := range []string{made.Token, readOnly} {
		if w := s.call("POST", path, shipmentBody(lines[0], 1), tok); w.Code != 403 {
			t.Errorf("create without shipments.write: %d %s", w.Code, w.Body.String())
		}
		if w := s.call("DELETE", path+"/301", "", tok); w.Code != 403 {
			t.Errorf("delete without shipments.write: %d %s", w.Code, w.Body.String())
		}
	}
	// Anonymous callers and product-only keys cannot use the order endpoints.
	for _, tc := range []struct{ method, path, body string }{{"GET", "/orders", ""}, {"GET", fmt.Sprintf("/orders/%d", id), ""}, {"POST", path, shipmentBody(lines[0], 1)}, {"DELETE", path + "/301", ""}} {
		if w := s.call(tc.method, tc.path, tc.body, ""); w.Code != 401 {
			t.Errorf("%s %s without a credential: %d %s", tc.method, tc.path, w.Code, w.Body.String())
		}
		if w := s.call(tc.method, tc.path, tc.body, made.Token); w.Code != 403 {
			t.Errorf("%s %s with an owner credential: %d %s", tc.method, tc.path, w.Code, w.Body.String())
		}
	}
	if s.fulfillments(id) != 0 {
		t.Fatalf("a refused call wrote a fulfilment: %d", s.fulfillments(id))
	}
}

func TestAppShipmentDeleteOnlyRemovesItsOwnShipment(t *testing.T) {
	s := shipmentHarness(t)
	s.stock(3, 5)
	id, lines := s.order(orders.ManualLine{ProductID: s.tee, Quantity: 3})
	path := fmt.Sprintf("/orders/%d/shipments", id)
	// One shipment was made in the Admin.
	staff, err := s.orders.CreateShipment(t.Context(), s.actor, id, orders.ShipmentInput{Items: []orders.ShipmentItem{{LineItemID: lines[0], Quantity: 1}}, TrackingNumber: "1Z"})
	if err != nil || len(staff.Shipments) != 1 {
		t.Fatalf("Admin shipment: %v", err)
	}
	mine := s.token("orders.read", "shipments.write")
	theirs := s.token("orders.read", "shipments.write")
	w := s.call("POST", path, shipmentBody(lines[0], 1), mine)
	var made shipmentAnswer
	if err := json.Unmarshal(w.Body.Bytes(), &made); err != nil || w.Code != 201 {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	own := fmt.Sprintf("%s/%d", path, made.Data.Shipment.ID)
	for _, tc := range []struct{ tok, path string }{{mine, fmt.Sprintf("%s/%d", path, staff.Shipments[0].ID)}, {theirs, own}, {mine, path + "/999"}} {
		if w := s.call("DELETE", tc.path, "", tc.tok); w.Code != 404 || errorCode(w) != "shipment_not_found" {
			t.Errorf("DELETE %s: %d %s", tc.path, w.Code, w.Body.String())
		}
	}
	if s.fulfillments(id) != 2 {
		t.Fatalf("a refused delete removed a fulfilment: %d left", s.fulfillments(id))
	}
	if w := s.call("DELETE", own, "", mine); w.Code != 204 {
		t.Fatalf("delete own: %d %s", w.Code, w.Body.String())
	}
	var left string
	if err := s.db.QueryRow(t.Context(), `SELECT string_agg(tracking_number, ',') FROM commerce.order_fulfillments WHERE order_id=$1 AND status='fulfilled'`, id).Scan(&left); err != nil || left != "1Z" {
		t.Fatalf("fulfilments left: %q %v", left, err)
	}
	// A delayed retry must never send a reversed shipment again.
	if w := s.call("POST", path, shipmentBody(lines[0], 1), mine); w.Code != 409 || errorCode(w) != "shipment_reversed" {
		t.Fatalf("replayed a reversed shipment: %d %s", w.Code, w.Body.String())
	}
	fresh := strings.Replace(shipmentBody(lines[0], 2), "0001", "0002", 1)
	if w := s.call("POST", path, fresh, mine); w.Code != 201 || !strings.Contains(w.Body.String(), `"created":true`) {
		t.Fatalf("shipping again after the delete: %d %s", w.Code, w.Body.String())
	}
}

// An integration's key holding orders.read and shipments.write reads the order and ships it, like an
// installation's token; a shipment belongs to whoever wrote it, and only its writer deletes it.
func TestIntegrationKeyShipsAndDeletesOnlyItsOwnShipments(t *testing.T) {
	h := shipmentHarness(t)
	h.stock(3, 5)
	id, lines := h.order(orders.ManualLine{ProductID: h.tee, Quantity: 2})
	path := fmt.Sprintf("/orders/%d/shipments", id)
	body := shipmentBody(lines[0], 1)
	ctx := context.Background()
	key := func(name string) string {
		t.Helper()
		made, err := h.tokens.Create(ctx, h.user, h.store, integrations.CreateRequest{ID: uuid.New(), Name: name, Scopes: []string{"orders.read", "shipments.write"}, ExpiresAt: time.Now().Add(48 * time.Hour)})
		if err != nil {
			t.Fatalf("an integration with shipments.write: %v", err)
		}
		return made.Token
	}
	mine, theirs := key("ERP"), key("Warehouse")
	app := h.token("orders.read", "shipments.write")
	if w := h.call("GET", fmt.Sprintf("/orders/%d", id), "", mine); w.Code != 200 {
		t.Fatalf("order read: %d %s", w.Code, w.Body.String())
	}
	w := h.call("POST", path, body, mine)
	var made shipmentAnswer
	if err := json.Unmarshal(w.Body.Bytes(), &made); err != nil || w.Code != 201 {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	own := fmt.Sprintf("%s/%d", path, made.Data.Shipment.ID)
	if w := h.call("POST", path, body, mine); w.Code != 200 || h.fulfillments(id) != 1 {
		t.Fatalf("the same idempotency key again: %d %s", w.Code, w.Body.String())
	}
	for name, tok := range map[string]string{"another integration": theirs, "an app installation": app} {
		if w := h.call("DELETE", own, "", tok); w.Code != 404 || errorCode(w) != "shipment_not_found" {
			t.Errorf("delete by %s: %d %s", name, w.Code, w.Body.String())
		}
	}
	if w := h.call("DELETE", own, "", mine); w.Code != 204 {
		t.Fatalf("delete own: %d %s", w.Code, w.Body.String())
	}
	if got := h.fulfillments(id); got != 0 {
		t.Fatalf("remaining fulfillments: %d", got)
	}
}

func TestPublicOrderCarriesShippingFacts(t *testing.T) {
	s := shipmentHarness(t)
	s.stock(3, 5)
	id, lines := s.order(orders.ManualLine{ProductID: s.tee, Quantity: 3}, orders.ManualLine{ProductID: s.cap, Quantity: 1})
	// The tee line was discounted to 50.00, and the merchant keeps a private note.
	s.exec(`UPDATE commerce.order_lines SET total_net=50 WHERE id=$1`, lines[0])
	if _, err := s.orders.AddNote(t.Context(), s.actor, id, "secret note", false, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.orders.CreateShipment(t.Context(), s.actor, id, orders.ShipmentInput{Items: []orders.ShipmentItem{{LineItemID: lines[0], Quantity: 1}},
		Carrier: "UPS", TrackingNumber: "1Z999", TrackingURL: "https://ups.example/1Z999"}); err != nil {
		t.Fatal(err)
	}
	tok := s.token("orders.read")
	w := s.call("GET", fmt.Sprintf("/orders/%d", id), "", tok)
	if w.Code != 200 {
		t.Fatalf("order: %d %s", w.Code, w.Body.String())
	}
	var got struct {
		Data struct {
			Number       string `json:"number"`
			BillingEmail string `json:"billing_email"`
			Shipping     struct {
				Postcode string `json:"postcode"`
			} `json:"shipping"`
			LineItems []struct {
				ID              int64  `json:"id"`
				SKU             string `json:"sku"`
				UnitPrice       string `json:"unit_price"`
				Total           string `json:"total"`
				Weight          string `json:"weight"`
				PendingQuantity int    `json:"pending_quantity"`
			} `json:"line_items"`
			Shipments []struct {
				Carrier        string `json:"carrier"`
				TrackingNumber string `json:"tracking_number"`
				TrackingURL    string `json:"tracking_url"`
				ShippedAt      string `json:"shipped_at"`
			} `json:"shipments"`
			ShipmentsAvailable bool `json:"shipments_available"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	d := got.Data
	if d.Number != fmt.Sprint(id) || d.BillingEmail != "ada@example.test" || d.Shipping.Postcode != "75001" || len(d.LineItems) != 2 {
		t.Fatalf("order: %s", w.Body.String())
	}
	if l := d.LineItems[0]; l.ID != lines[0] || l.SKU != "TEE" || l.UnitPrice != "16.6667" || l.Total != "50.00" || l.Weight != "0.3" || l.PendingQuantity != 2 {
		t.Errorf("tee line: %+v", l)
	}
	if l := d.LineItems[1]; l.UnitPrice != "7.5" || l.Total != "7.50" || l.Weight != "" || l.PendingQuantity != 1 {
		t.Errorf("cap line: %+v", l)
	}
	if !d.ShipmentsAvailable || len(d.Shipments) != 1 || d.Shipments[0].Carrier != "UPS" || d.Shipments[0].TrackingNumber != "1Z999" || d.Shipments[0].TrackingURL != "https://ups.example/1Z999" || d.Shipments[0].ShippedAt == "" {
		t.Errorf("shipments: %s", w.Body.String())
	}
	for _, private := range []string{"secret note", `"notes"`, "payment_method", "order_key", "installation", "location_version"} {
		if strings.Contains(w.Body.String(), private) {
			t.Errorf("%s leaked into the order: %s", private, w.Body.String())
		}
	}
	// The list is paged with its total and filtered by status.
	other, _ := s.order(orders.ManualLine{ProductID: s.cap, Quantity: 1})
	w = s.call("GET", "/orders?per_page=1", "", tok)
	if w.Code != 200 || !strings.Contains(w.Body.String(), fmt.Sprintf(`"id":%d`, other)) || strings.Contains(w.Body.String(), fmt.Sprintf(`"id":%d,`, id)) ||
		!strings.Contains(w.Body.String(), `"has_next_page":true`) || !strings.Contains(w.Body.String(), `"total_count":2`) || !strings.Contains(w.Body.String(), `"customer_email":"ada@example.test"`) {
		t.Errorf("order list: %d %s", w.Code, w.Body.String())
	}
	if w = s.call("GET", "/orders?status=completed", "", tok); w.Code != 200 || !strings.Contains(w.Body.String(), `"nodes":[]`) {
		t.Errorf("completed orders: %d %s", w.Code, w.Body.String())
	}
	if w = s.call("GET", "/orders/999999999", "", tok); w.Code != 404 || errorCode(w) != "order_not_found" {
		t.Errorf("unknown order: %d %s", w.Code, w.Body.String())
	}
	w = s.call("GET", "/shop", "", tok)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"weight_unit":"kg"`) {
		t.Errorf("shop weight unit: %d %s", w.Code, w.Body.String())
	}
}
