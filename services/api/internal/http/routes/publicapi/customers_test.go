package publicapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/customers"
	"tabcommerce.io/api/internal/modules/integrations"
	"tabcommerce.io/domain/commerce/nativesource"
)

// customersHarness is the restricted harness for a store whose customers are its own rows: any call to a
// Bridge fails the test.
func customersHarness(t *testing.T) *publicHarness {
	t.Helper()
	return restrictedHarness(t)
}

// seedCustomer writes a signed-in customer with paid orders the way Storefront does.
func seedCustomer(t *testing.T, h *publicHarness, email string, orders int) int64 {
	t.Helper()
	ctx := context.Background()
	var id int64
	if err := h.db.QueryRow(ctx, `INSERT INTO commerce.customers(email,first_name,last_name,phone,accepts_marketing,note,tags,metadata)
		VALUES($1,'Ada','L.','must-not-leak',false,'must-not-leak','[]','{}') RETURNING id`, email).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.Exec(ctx, `INSERT INTO customer_account_bindings(source_id,customer_id) VALUES($1,$2)`, nativesource.ID(h.store), id); err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.Exec(ctx, `INSERT INTO commerce.store_settings(currency,price_decimals) VALUES('USD',2) ON CONFLICT (singleton) DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.Exec(ctx, `INSERT INTO commerce.orders(customer_id,source,order_state,funds_state,currency,price_decimals,exchange_rate,shop_currency,shop_price_decimals,shop_total_minor,billing_address,total_amount,refunded_total,paid_at)
		SELECT $1,'storefront','processing','captured','USD',2,'1','USD',2,4000,jsonb_build_object('email',$2::text,'address_1','1 Secret St'),40,0,now() FROM generate_series(1,$3::int)`, id, email, orders); err != nil {
		t.Fatal(err)
	}
	return id
}

func publicCustomer(t *testing.T, h *publicHarness, id, token string) (int, map[string]any, string) {
	t.Helper()
	w := h.call("GET", "/customers/"+id, "", token)
	var got struct {
		Data map[string]any `json:"data"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &got)
	return w.Code, got.Data, w.Body.String()
}

// TestPublicCustomerReadNeedsTheScope: a customer's summary is readable by a credential granted
// customers.read, keyed by the Admin's customer ID, and carries the summary only.
func TestPublicCustomerReadNeedsTheScope(t *testing.T) {
	h := customersHarness(t)
	ctx := context.Background()
	seedCustomer(t, h, "ada@example.test", 3)
	id := testCustomerIDs.ID("ada@example.test")
	// An integration's key holding the scope reads the summary like an installation's token.
	owner, err := h.tokens.Create(ctx, h.user, h.store, integrations.CreateRequest{ID: uuid.New(), Name: "Owner", Scopes: []string{"customers.read"}, ExpiresAt: time.Now().Add(48 * time.Hour)})
	if err != nil {
		t.Fatalf("an integration with customers.read: %v", err)
	}
	if w := h.call("GET", "/customers/"+id, "", owner.Token); w.Code != 200 {
		t.Fatalf("an integration's key with customers.read: %d %s", w.Code, w.Body.String())
	}
	other := h.token("subscriptions.read")
	if w := h.call("GET", "/customers/"+id, "", other); w.Code != 403 {
		t.Fatalf("subscriptions.read installation read a customer: %d", w.Code)
	}
	tok := h.token("customers.read")
	code, data, body := publicCustomer(t, h, id, tok)
	if code != 200 {
		t.Fatalf("GET /customers/{id}: %d %s", code, body)
	}
	if data["id"] != id || data["email"] != "ada@example.test" || data["name"] != "Ada L." || data["orders_count"] != float64(3) || data["total_spent"] != "120.00" || data["registered"] != true {
		t.Fatalf("customer answer: %v", data)
	}
	if strings.Contains(body, "must-not-leak") || strings.Contains(body, "Secret St") || data["phone"] != nil || data["note"] != nil {
		t.Fatalf("customer answer carries more than the summary: %s", body)
	}
	unknown := testCustomerIDs.ID("nobody@example.test")
	if w := h.call("GET", "/customers/"+unknown, "", tok); w.Code != 404 {
		t.Fatalf("unknown customer: %d %s", w.Code, w.Body.String())
	}
	if w := h.call("GET", "/customers/not-an-email-id", "", tok); w.Code != 404 {
		t.Fatalf("an ID that is no customer ID: %d", w.Code)
	}
}

// TestPublicCustomerTagsRoundTrip: customer tags are one native field. What the Admin writes (the
// customers service the Admin routes call, on the same database) is what an installation holding
// customers.read reads back, in the stored form, after every change; the merchant's note stays private.
func TestPublicCustomerTagsRoundTrip(t *testing.T) {
	h := customersHarness(t)
	ctx := context.Background()
	seedCustomer(t, h, "ada@example.test", 1)
	admin := customers.New(customers.Deps{DB: h.db, IDs: testCustomerIDs, Audit: audit.New(audit.Deps{DB: h.db, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})})
	actor := audit.Actor{StoreID: h.store, UserID: h.user}
	id := testCustomerIDs.ID("ada@example.test")
	tok := h.token("customers.read")
	tags := func() []string {
		t.Helper()
		code, data, body := publicCustomer(t, h, id, tok)
		list, ok := data["tags"].([]any)
		if code != 200 || !ok {
			t.Fatalf("GET /customers/{id}: %d %s", code, body)
		}
		if strings.Contains(body, "private note") {
			t.Fatalf("the merchant's note reached the public API: %s", body)
		}
		out := []string{}
		for _, v := range list {
			out = append(out, v.(string))
		}
		return out
	}
	if got := tags(); len(got) != 0 {
		t.Fatalf("a customer without tags reads an empty list: %v", got)
	}

	before, err := admin.Get(ctx, h.store, "ada@example.test")
	if err != nil {
		t.Fatal(err)
	}
	written, err := admin.Annotate(ctx, actor, "ada@example.test", "private note", []string{"  VIP", "Wholesale", "vip"}, before.Version)
	if err != nil {
		t.Fatal(err)
	}
	if got := tags(); !reflect.DeepEqual(got, []string{"vip", "wholesale"}) || !reflect.DeepEqual(got, written.Tags) {
		t.Fatalf("public tags %v, admin tags %v", got, written.Tags)
	}

	result, err := admin.BulkTags(ctx, actor, customers.BulkTagsInput{Add: []string{"Tier-Gold"}, Remove: []string{"WHOLESALE"},
		Customers: []customers.CustomerSelection{{ID: id, ExpectedVersion: written.Version}}})
	if err != nil || len(result.Items) != 1 || result.Items[0].Status != "applied" {
		t.Fatalf("bulk tags: %+v %v", result, err)
	}
	if got := tags(); !reflect.DeepEqual(got, []string{"vip", "tier-gold"}) {
		t.Fatalf("public tags after the bulk change: %v", got)
	}
	// The same tags answer the Admin's filter.
	if list, err := admin.Workspace(ctx, h.store, customers.WorkspaceQuery{Page: 1, PerPage: 5, CustomerFilters: customers.CustomerFilters{Tag: "tier-gold"}}); err != nil || len(list.Items) != 1 || list.Items[0].ID != id {
		t.Fatalf("admin filter: %+v %v", list, err)
	}

	after, err := admin.Get(ctx, h.store, "ada@example.test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Annotate(ctx, actor, "ada@example.test", "private note", nil, after.Version); err != nil {
		t.Fatal(err)
	}
	if got := tags(); len(got) != 0 {
		t.Fatalf("public tags after the merchant removed them: %v", got)
	}
}

func TestCustomerTagWritesRequireScope(t *testing.T) {
	h := customersHarness(t)
	seedCustomer(t, h, "ada@example.test", 1)
	id := testCustomerIDs.ID("ada@example.test")
	w := h.call("PATCH", "/customers/"+id+"/tags", "{}", h.token("customers.read"))
	if w.Code != 403 || errorCode(w) != "forbidden" {
		t.Fatalf("read-only credential attempting tag write: %d %s", w.Code, w.Body)
	}
	reader := h.token("customers.read")
	_, before, _ := publicCustomer(t, h, id, reader)
	writer, credential := h.credential("customers.read")
	// Exercise a write-only credential independent of the owner scope catalogue registration.
	if _, err := h.db.Exec(t.Context(), `UPDATE integration_tokens SET scopes='{customers.write}' WHERE id=$1`, credential); err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"expected_version":%q,"add":[" VIP "],"remove":[]}`, before["version"])
	if w := h.call("PATCH", "/customers/"+id+"/tags", body, writer); w.Code != 204 {
		t.Fatalf("write: %d %s", w.Code, w.Body)
	}
	_, after, _ := publicCustomer(t, h, id, reader)
	if !reflect.DeepEqual(after["tags"], []any{"vip"}) {
		t.Fatalf("tags: %v", after["tags"])
	}
	if w := h.call("PATCH", "/customers/"+id+"/tags", body, writer); w.Code != 409 {
		t.Fatalf("stale tags update: %d %s", w.Code, w.Body)
	}
}
