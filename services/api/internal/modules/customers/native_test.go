package customers

import (
	"context"
	"encoding/csv"
	"errors"
	"log/slog"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/domain/commerce/nativesource"
	"tabcommerce.io/platform/eventbus"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/pgtest/roletest"
	"tabcommerce.io/platform/riverqueue"
)

type noAudit struct{}

func (noAudit) Record(context.Context, audit.Actor, audit.Write, error) {}

// harness is a store with no Woo connection whose customers service runs as the API's database role.
type harness struct {
	t      *testing.T
	ctx    context.Context
	db     *pgxpool.Pool
	store  uuid.UUID
	other  uuid.UUID
	peerDB *pgxpool.Pool
	svc    *Service
	actor  audit.Actor
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	db := pgtest.PristinePool(t)
	peerDB := pgtest.IsolatedPool(t)
	h := &harness{peerDB: peerDB, t: t, ctx: t.Context(), db: db, store: pgtest.Store(t, db), other: pgtest.Store(t, peerDB)}
	// The API role's grants name the queue and event tables.
	logger := slog.New(slog.DiscardHandler)
	if err := riverqueue.Migrate(h.ctx, db, logger); err != nil {
		t.Fatal(err)
	}
	if err := eventbus.Initialize(h.ctx, db, eventbus.Topic); err != nil {
		t.Fatal(err)
	}
	h.actor = audit.Actor{StoreID: h.store, UserID: uuid.New()}
	h.svc = New(Deps{DB: roletest.Committed(t, db, "../../../../../db/roles/api.sql", "customers_api_"), IDs: testIDs(t, 5), Audit: noAudit{}})
	var connections int
	if err := db.QueryRow(h.ctx, `SELECT (to_regclass('woo_connections') IS NOT NULL)::int`).Scan(&connections); err != nil || connections != 0 {
		t.Fatalf("the stores must have no Woo connection: %d %v", connections, err)
	}
	h.exec(`INSERT INTO commerce.store_settings(currency,price_decimals,checkout_settings) VALUES('USD',2,'{"general":{"timezone":"America/New_York"}}')`)
	return h
}

func (h *harness) exec(query string, args ...any) {
	h.t.Helper()
	if _, err := h.db.Exec(h.ctx, query, args...); err != nil {
		h.t.Fatal(err)
	}
}

// customer inserts a customer row the way Storefront creates one; signedIn adds the account binding of a
// first sign-in.
func (h *harness) customer(store uuid.UUID, email, first, last string, signedIn bool) int64 {
	h.t.Helper()
	pool := map[uuid.UUID]*pgxpool.Pool{h.store: h.db, h.other: h.peerDB}[store]
	var id int64
	if err := pool.QueryRow(h.ctx, `INSERT INTO commerce.customers(email,first_name,last_name,phone,accepts_marketing,tags,metadata)
		VALUES($1,$2,$3,'',false,'[]','{}') RETURNING id`, email, first, last).Scan(&id); err != nil {
		h.t.Fatal(err)
	}
	if signedIn {
		if _, err := pool.Exec(h.ctx, `INSERT INTO customer_account_bindings(source_id,customer_id) VALUES($1,$2)`, store, id); err != nil {
			h.t.Fatal(err)
		}
	}
	return id
}

type order struct {
	customer        int64
	email, country  string
	total, refunded string
	currency, rate  string
	paid            bool
	at              string
	items           int
}

// order inserts an order with the columns Storefront writes (services/storefront .../orders.sql).
func (h *harness) order(store uuid.UUID, o order) int64 {
	h.t.Helper()
	if o.currency == "" {
		o.currency, o.rate = "USD", "1"
	}
	if o.refunded == "" {
		o.refunded = "0"
	}
	var customer any
	if o.customer > 0 {
		customer = o.customer
	}
	var paid any
	if o.paid {
		paid = o.at
	}
	pool := map[uuid.UUID]*pgxpool.Pool{h.store: h.db, h.other: h.peerDB}[store]
	var id int64
	if err := pool.QueryRow(h.ctx, `INSERT INTO commerce.orders(number,customer_id,source,order_state,funds_state,currency,price_decimals,exchange_rate,shop_currency,shop_price_decimals,
		billing_address,shipping_address,total_amount,refunded_total,paid_at,created_at)
		VALUES('N-'||nextval('commerce.orders_id_seq'),$1,'storefront',CASE WHEN $2::timestamptz IS NULL THEN 'pending' ELSE 'processing' END,
		CASE WHEN $2::timestamptz IS NULL THEN 'unpaid' ELSE 'captured' END,$3,2,$4,CASE WHEN $4::text<>'' THEN 'USD' END,CASE WHEN $4::text<>'' THEN 2 END,
		jsonb_build_object('email',$5::text,'first_name','Order','last_name','Name','phone','555','city','Lyon','country',$6::text,'address_1','1 Rue'),
		jsonb_build_object('first_name','Ship','city','Paris','country',$6::text),$7::numeric,$8::numeric,$2,$9::timestamptz) RETURNING id`, customer, paid, o.currency, o.rate, o.email, o.country, o.total, o.refunded, o.at).Scan(&id); err != nil {
		h.t.Fatal(err)
	}
	if o.items > 0 {
		if _, err := pool.Exec(h.ctx, `INSERT INTO commerce.order_lines(order_id,title,quantity) VALUES($1,'Thing',$2)`, id, o.items); err != nil {
			h.t.Fatal(err)
		}
	}
	return id
}

// The directory reads profiles and their linked orders in shop currency.
func TestCustomerDirectoryReadsNativeRows(t *testing.T) {
	h := newHarness(t)
	ada := h.customer(h.store, "Ada@Example.test", "Ada", "Lovelace", true)
	h.customer(h.store, "nobody@example.test", "No", "Orders", false)
	h.exec(`UPDATE commerce.customers SET accepts_marketing=true WHERE id=$1`, ada)
	// Ada: two paid orders (one partly refunded, one in EUR at 0.9 per USD), one unpaid. The order placed
	// under another billing email still is hers: it names her customer row.
	h.order(h.store, order{customer: ada, email: "ada@example.test", country: "us", total: "100.00", refunded: "25.50", paid: true, at: "2026-03-01T10:00:00Z", items: 2})
	h.order(h.store, order{customer: ada, email: "work@example.test", country: "us", total: "90.00", currency: "EUR", rate: "0.9", paid: true, at: "2026-03-05T10:00:00Z", items: 1})
	h.order(h.store, order{customer: ada, email: "ada@example.test", country: "us", total: "999.00", at: "2026-03-06T10:00:00Z"})
	draft := h.order(h.store, order{customer: ada, email: "ada@example.test", country: "us", total: "50", at: "2026-03-07T10:00:00Z"})
	h.exec("UPDATE commerce.orders SET order_state='checkout-draft' WHERE id=$1", draft)
	// A guest with one paid order; the same email on another store must not count.
	h.order(h.store, order{email: "Guest@Example.test", country: "fr", total: "40.00", paid: true, at: "2026-02-01T03:30:00Z", items: 3})
	h.order(h.other, order{email: "guest@example.test", country: "fr", total: "5000.00", paid: true, at: "2026-04-01T10:00:00Z"})
	h.customer(h.other, "ada@example.test", "Other", "Store", true)

	all, err := h.svc.Workspace(h.ctx, h.store, WorkspaceQuery{Page: 1, PerPage: 25})
	if err != nil || all.Total != 3 || len(all.Items) != 3 {
		t.Fatalf("directory: %+v %v", all, err)
	}
	// Newest order first; a customer without orders last.
	if got := []string{all.Items[0].Email, all.Items[1].Email, all.Items[2].Email}; !reflect.DeepEqual(got, []string{"ada@example.test", "guest@example.test", "nobody@example.test"}) {
		t.Fatalf("default order: %v", got)
	}
	a := all.Items[0]
	if a.ID != h.svc.ID("ada@example.test") || a.Name != "Ada Lovelace" || a.OrdersCount != 3 || a.PaidOrdersCount != 2 || a.TotalSpent != "174.50" ||
		!a.Registered || a.UserID != ada || a.Consent != "subscribed" || a.LastOrderAt != "2026-03-06T10:00:00Z" || a.Country != "US" || len(a.Version) != 64 {
		t.Fatalf("customer with an account: %+v", a)
	}
	g := all.Items[1]
	if g.Name != "Order Name" || g.OrdersCount != 1 || g.TotalSpent != "40.00" || g.Registered || g.UserID != 0 || g.Consent != "not_subscribed" || g.City != "Lyon" || g.Country != "FR" {
		t.Fatalf("guest: %+v", g)
	}
	if n := all.Items[2]; n.OrdersCount != 0 || n.TotalSpent != "0.00" || n.LastOrderAt != "" || n.Registered {
		t.Fatalf("customer without orders or sign-in: %+v", n)
	}

	for name, tc := range map[string]struct {
		q    WorkspaceQuery
		want []string
	}{
		"search by name":       {WorkspaceQuery{CustomerFilters: CustomerFilters{Q: "LOVE"}}, []string{"ada@example.test"}},
		"search by email":      {WorkspaceQuery{CustomerFilters: CustomerFilters{Q: "guest@"}}, []string{"guest@example.test"}},
		"country":              {WorkspaceQuery{CustomerFilters: CustomerFilters{Country: "FR"}}, []string{"guest@example.test"}},
		"accounts":             {WorkspaceQuery{CustomerFilters: CustomerFilters{Registered: "account"}}, []string{"ada@example.test"}},
		"guests by email":      {WorkspaceQuery{OrderBy: "email", Order: "asc", CustomerFilters: CustomerFilters{Registered: "guest"}}, []string{"guest@example.test", "nobody@example.test"}},
		"subscribed":           {WorkspaceQuery{CustomerFilters: CustomerFilters{Consent: "subscribed"}}, []string{"ada@example.test"}},
		"no native state":      {WorkspaceQuery{CustomerFilters: CustomerFilters{Consent: "pending"}}, []string{}},
		"min orders":           {WorkspaceQuery{CustomerFilters: CustomerFilters{MinOrders: "2"}}, []string{"ada@example.test"}},
		"min spent":            {WorkspaceQuery{OrderBy: "total_spent", Order: "asc", CustomerFilters: CustomerFilters{MinSpent: "40"}}, []string{"guest@example.test", "ada@example.test"}},
		"min spent above":      {WorkspaceQuery{CustomerFilters: CustomerFilters{MinSpent: "174.51"}}, []string{}},
		"by spent, descending": {WorkspaceQuery{OrderBy: "total_spent"}, []string{"ada@example.test", "guest@example.test", "nobody@example.test"}},
		"by orders, ascending": {WorkspaceQuery{OrderBy: "orders_count", Order: "asc"}, []string{"nobody@example.test", "guest@example.test", "ada@example.test"}},
		"by name":              {WorkspaceQuery{OrderBy: "name", Order: "asc"}, []string{"ada@example.test", "nobody@example.test", "guest@example.test"}},
		// 2026-02-01T03:30Z is still 31 January in New York: the shop's day decides.
		"last order before, shop day": {WorkspaceQuery{CustomerFilters: CustomerFilters{LastOrderBefore: "2026-01-31"}}, []string{"guest@example.test"}},
		"last order before, earlier":  {WorkspaceQuery{CustomerFilters: CustomerFilters{LastOrderBefore: "2026-01-30"}}, []string{}},
		"second page":                 {WorkspaceQuery{Page: 2, PerPage: 2}, []string{"nobody@example.test"}},
	} {
		if tc.q.Page == 0 {
			tc.q.Page, tc.q.PerPage = 1, 25
		}
		got, err := h.svc.Workspace(h.ctx, h.store, tc.q)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		emails := []string{}
		for _, c := range got.Items {
			emails = append(emails, c.Email)
		}
		if !reflect.DeepEqual(emails, tc.want) {
			t.Errorf("%s: %v, want %v", name, emails, tc.want)
		}
	}

	rows, total, err := h.svc.List(h.ctx, h.store, "example", 1, 2)
	if err != nil || total != 3 || len(rows) != 2 {
		t.Fatalf("list: %d %+v %v", total, rows, err)
	}

	got, err := h.svc.Get(h.ctx, h.store, "ADA@example.test")
	if err != nil || len(got.Orders) != 3 || got.Orders[0].Total != "999.00" || got.Orders[0].Status != "pending" || got.Orders[1].Currency != "EUR" ||
		got.Orders[2].ItemsCount != 2 || got.RegisteredAt == "" || got.Note != "" || len(got.Tags) != 0 {
		t.Fatalf("get: %+v %v", got, err)
	}
	if _, err := h.svc.Get(h.ctx, h.store, "work@example.test"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a billing email on an account's order is not a customer of its own: %v", err)
	}
	if _, err := h.svc.Get(h.ctx, h.store, "stranger@example.test"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown email: %v", err)
	}

	export, err := h.svc.Export(h.ctx, h.store, ExportInput{IDs: []string{h.svc.ID("guest@example.test"), h.svc.ID("ada@example.test"), h.svc.ID("stranger@example.test")}})
	if err != nil || export.Count != 2 {
		t.Fatalf("export: %+v %v", export, err)
	}
	records, err := csv.NewReader(strings.NewReader(export.CSV)).ReadAll()
	if err != nil || len(records) != 3 || records[1][0] != "ada@example.test" || records[1][4] != "174.50" || records[2][2] != "FR" {
		t.Fatalf("export rows: %v %v", records, err)
	}
}

// Profiles are editable independently of sign-in. Order addresses remain snapshots.
func TestCustomerProfileIsNative(t *testing.T) {
	h := newHarness(t)
	ada := h.customer(h.store, "ada@example.test", "Ada", "Lovelace", true)
	placed := h.order(h.store, order{customer: ada, email: "ada@example.test", country: "us", total: "10.00", paid: true, at: "2026-03-01T10:00:00Z"})
	h.order(h.store, order{email: "guest@example.test", country: "fr", total: "40.00", paid: true, at: "2026-02-01T10:00:00Z"})

	before, err := h.svc.Profile(h.ctx, h.store, "ada@example.test")
	if err != nil || !before.Editable || before.Profile.FirstName != "Ada" || before.Profile.BillingAddress.City != "Lyon" || before.Consent.State != "not_subscribed" {
		t.Fatalf("profile before: %+v %v", before, err)
	}
	in := ProfileInput{ExpectedVersion: before.Version, Profile: ProfileFields{FirstName: "Augusta", LastName: "King", Phone: "+44 20",
		BillingAddress:  CustomerAddress{FirstName: "Augusta", Address1: "12 St James", City: "London", Postcode: "SW1", Country: "gb"},
		ShippingAddress: CustomerAddress{FirstName: "Depot", City: "Leeds", Country: "GB"}}}
	saved, err := h.svc.SaveProfile(h.ctx, h.actor, "ada@example.test", in)
	if err != nil || saved.Version == before.Version || saved.Profile.FirstName != "Augusta" || saved.Profile.Phone != "+44 20" ||
		saved.Profile.BillingAddress.City != "London" || saved.Profile.BillingAddress.Country != "GB" || saved.Profile.ShippingAddress.City != "Leeds" {
		t.Fatalf("saved profile: %+v %v", saved, err)
	}
	var conflict *adminerr.ConflictError
	if _, err := h.svc.SaveProfile(h.ctx, h.actor, "ada@example.test", in); !errors.As(err, &conflict) || conflict.CurrentVersion != saved.Version {
		t.Fatalf("a stale version must conflict with the current one: %v", err)
	}
	// A second save edits the same two address rows.
	in.ExpectedVersion, in.Profile.ShippingAddress.City = saved.Version, "York"
	if again, err := h.svc.SaveProfile(h.ctx, h.actor, "ada@example.test", in); err != nil || again.Profile.ShippingAddress.City != "York" || again.Profile.BillingAddress.City != "London" {
		t.Fatalf("second save: %+v %v", again, err)
	}
	var addresses int
	var orderCity string
	if err := h.db.QueryRow(h.ctx, `SELECT (SELECT count(*) FROM commerce.customer_addresses WHERE customer_id=$1),
		(SELECT billing_address->>'city' FROM commerce.orders WHERE id=$2)`, ada, placed).Scan(&addresses, &orderCity); err != nil || addresses != 2 || orderCity != "Lyon" {
		t.Fatalf("addresses=%d order city=%q %v", addresses, orderCity, err)
	}
	if list, err := h.svc.Workspace(h.ctx, h.store, WorkspaceQuery{Page: 1, PerPage: 5, CustomerFilters: CustomerFilters{Country: "GB"}}); err != nil || len(list.Items) != 1 || list.Items[0].Name != "Augusta King" || list.Items[0].City != "London" {
		t.Fatalf("the list shows the edited profile: %+v %v", list, err)
	}

	guest, err := h.svc.Profile(h.ctx, h.store, "guest@example.test")
	if err != nil || !guest.Editable || guest.Profile.FirstName != "Order" || guest.Profile.ShippingAddress.City != "Paris" {
		t.Fatalf("guest profile: %+v %v", guest, err)
	}
	guest.Profile.FirstName = "Updated"
	if saved, err := h.svc.SaveProfile(h.ctx, h.actor, "guest@example.test", ProfileInput{ExpectedVersion: guest.Version, Profile: guest.Profile}); err != nil || saved.Profile.FirstName != "Updated" {
		t.Fatal(saved, err)
	}
	if _, err := h.svc.Profile(h.ctx, h.store, "stranger@example.test"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown email: %v", err)
	}
}

// Saved segments live with the store's settings, versioned as one document.
func TestCustomerSegmentsAreNative(t *testing.T) {
	h := newHarness(t)
	empty, err := h.svc.Segments(h.ctx, h.store)
	if err != nil || len(empty.Segments) != 0 || len(empty.Version) != 64 {
		t.Fatalf("no segments yet: %+v %v", empty, err)
	}
	id := uuid.NewString()
	saved, err := h.svc.SaveSegments(h.ctx, h.actor, SegmentsInput{ExpectedVersion: empty.Version, Segments: []CustomerSegment{
		{ID: id, Name: " Big spenders ", Filters: CustomerFilters{MinSpent: "500", Tag: "vip"}}, {Name: "French guests", Filters: CustomerFilters{Country: "FR", Registered: "guest"}}}})
	if err != nil || len(saved.Segments) != 2 || saved.Segments[0].ID != id || saved.Segments[0].Name != "Big spenders" || saved.Segments[0].Filters.Tag != "vip" || saved.Version == empty.Version {
		t.Fatalf("saved: %+v %v", saved, err)
	}
	if _, err := uuid.Parse(saved.Segments[1].ID); err != nil {
		t.Fatalf("a new segment gets an id: %+v", saved.Segments[1])
	}
	var conflict *adminerr.ConflictError
	if _, err := h.svc.SaveSegments(h.ctx, h.actor, SegmentsInput{ExpectedVersion: empty.Version, Segments: nil}); !errors.As(err, &conflict) || conflict.CurrentVersion != saved.Version {
		t.Fatalf("stale version: %v", err)
	}
	// The general settings group written beside the segments is untouched, and the other store has none.
	var zone string
	if err := h.db.QueryRow(h.ctx, `SELECT checkout_settings->'general'->>'timezone' FROM commerce.store_settings WHERE true`).Scan(&zone); err != nil || zone != "America/New_York" {
		t.Fatalf("settings beside the segments: %q %v", zone, err)
	}
	if peer, err := New(Deps{DB: h.peerDB}).Segments(h.ctx, h.other); err != nil || len(peer.Segments) != 0 {
		t.Fatalf("another store's segments: %+v %v", peer, err)
	}
	cleared, err := h.svc.SaveSegments(h.ctx, h.actor, SegmentsInput{ExpectedVersion: saved.Version, Segments: []CustomerSegment{}})
	if err != nil || len(cleared.Segments) != 0 {
		t.Fatalf("cleared: %+v %v", cleared, err)
	}
}

// The review's author is found under the store's own source: the value Storefront writes a submitted
// review with. No Woo connection decides which reviews are the store's.
func TestReviewCustomerUsesTheNativeSource(t *testing.T) {
	h := newHarness(t)
	source, foreign := nativesource.ID(h.store), uuid.New()
	h.exec(`INSERT INTO commerce.review_records(source_id,id,product_id,rating,body,author,author_email) VALUES
		($1,91,19,4,'current','a','new@example.test'), ($2,92,24,3,'foreign source','b','old@example.test')`, source, foreign)
	if _, err := h.peerDB.Exec(h.ctx, `INSERT INTO commerce.review_records(source_id,id,product_id,rating,body,author,author_email) VALUES($1,91,19,5,'other','c','else@example.test')`, h.other); err != nil {
		t.Fatal(err)
	}
	if id, err := h.svc.ReviewCustomer(h.ctx, h.store, 91); err != nil || id != h.svc.ID("new@example.test") {
		t.Fatalf("review author: %q %v", id, err)
	}
	if _, err := h.svc.ReviewCustomer(h.ctx, h.store, 92); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a review under another source is not the store's: %v", err)
	}
	if _, err := h.svc.ReviewCustomer(h.ctx, h.store, 7); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown review: %v", err)
	}
}

func TestCustomerCSVFormulaSafety(t *testing.T) {
	rows := []WorkspaceCustomer{{CustomerSummary: CustomerSummary{Email: "safe@example.com", Name: "  =HYPERLINK(\"bad\")", TotalSpent: "12.34"}, Consent: "unsubscribed", Tags: []string{"+SUM(1,1)"}}}
	text, err := customerCSV(rows)
	if err != nil {
		t.Fatal(err)
	}
	records, err := csv.NewReader(strings.NewReader(text)).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 2 || records[1][1] != "'  =HYPERLINK(\"bad\")" || records[1][7] != "'+SUM(1,1)" || records[1][6] != "unsubscribed" {
		t.Fatalf("unsafe or malformed export: %#v", records)
	}
}

func TestCustomerProfileExistsAtGuestCheckout(t *testing.T) {
	h := newHarness(t)
	for _, email := range []string{"Guest@Example.test", "guest@example.test"} {
		h.order(h.store, order{email: email, country: "fr", total: "19.00", at: "2026-02-01T03:30:00Z"})
	}
	c, err := h.svc.Get(h.ctx, h.store, "guest@example.test")
	if err != nil || c.Registered || c.MetafieldOwnerID == "" || c.OrdersCount != 2 {
		t.Fatalf("missing guest profile %v %+v", err, c)
	}
	var n int
	if err := h.db.QueryRow(h.ctx, `SELECT count(*) FROM commerce.orders WHERE customer_id::text=$1`, c.MetafieldOwnerID).Scan(&n); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	h.exec(`INSERT INTO customer_account_bindings(source_id,customer_id) SELECT $1,id FROM commerce.customers WHERE email='guest@example.test'`, h.store)
	after, err := h.svc.Get(h.ctx, h.store, "guest@example.test")
	if err != nil || !after.Registered || after.MetafieldOwnerID != c.MetafieldOwnerID || after.OrdersCount != 2 {
		t.Fatal(err, after)
	}
}
