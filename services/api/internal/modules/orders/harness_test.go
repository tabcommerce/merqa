package orders

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/platform/pgtest"
)

// recorded keeps what the module audited.
type recorded struct {
	mu     sync.Mutex
	writes []audit.Write
	errs   []error
}

func (r *recorded) Record(_ context.Context, _ audit.Actor, w audit.Write, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.writes, r.errs = append(r.writes, w), append(r.errs, err)
}

func (r *recorded) actions() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, 0, len(r.writes))
	for _, w := range r.writes {
		out = append(out, w.Action)
	}
	return out
}

// shop is one store with a small catalog, stock at one location and a tax rate.
type shop struct {
	t     *testing.T
	db    *pgxpool.Pool
	svc   *Service
	actor audit.Actor
	audit *recorded
	// shirt is tracked (8 in stock at location 12), ebook is virtual and untracked, mug is tracked and out of stock.
	shirt, ebook, mug int64
}

func (s *shop) exec(sql string, args ...any) {
	s.t.Helper()
	if _, err := s.db.Exec(s.t.Context(), sql, args...); err != nil {
		s.t.Fatalf("%s: %v", strings.SplitN(sql, "\n", 2)[0], err)
	}
}

func (s *shop) scan(sql string, args []any, dest ...any) {
	s.t.Helper()
	if err := s.db.QueryRow(s.t.Context(), sql, args...).Scan(dest...); err != nil {
		s.t.Fatalf("%s: %v", strings.SplitN(sql, "\n", 2)[0], err)
	}
}

func (s *shop) product(title, price string, tracked, virtual bool) int64 {
	s.t.Helper()
	var id int64
	s.scan(`INSERT INTO commerce.products(title,slug,status,product_kind,sku,regular_price,manage_stock,backorders,virtual,tax_status,tax_class,weight)
		VALUES($1,lower($1),'active','simple',upper($1),$2::numeric,$3,'no',$4,'taxable','',0.25) RETURNING id`, []any{title, price, tracked, virtual}, &id)
	return id
}

func (s *shop) stock(owner, location, quantity int64) {
	s.t.Helper()

	s.exec(`INSERT INTO commerce.stock_owners(owner_id) VALUES($1) ON CONFLICT DO NOTHING`, owner)
	s.exec(`INSERT INTO commerce.stock_balances(owner_id,location_id,quantity) VALUES($1,$2,$3)`, owner, location, quantity)
}

func (s *shop) balance(owner, location int64) int64 {
	s.t.Helper()
	var n int64
	s.scan(`SELECT quantity FROM commerce.stock_balances WHERE owner_id=$1 AND location_id=$2`, []any{owner, location}, &n)
	return n
}

func (s *shop) count(sql string, args ...any) int {
	s.t.Helper()
	var n int
	s.scan(sql, args, &n)
	return n
}

func newShop(t *testing.T) *shop {
	t.Helper()
	db := pgtest.IsolatedPool(t)
	log := &recorded{}
	s := &shop{t: t, db: db, audit: log, actor: audit.Actor{StoreID: pgtest.Store(t, db), UserID: uuid.New()}}
	s.svc = New(Deps{DB: db, Audit: log})

	s.exec(`INSERT INTO commerce.store_settings(currency,price_decimals,base_country,base_city,base_postcode,base_address,prices_include_tax,tax_based_on,shipping_tax_class)
		VALUES('EUR',2,'DE','Berlin','10115','Invalidenstr. 1',false,'shipping','inherit')`)
	s.exec(`INSERT INTO commerce.tax_rates(country_code,state_code,postcode_pattern,city_pattern,tax_class,name,rate,priority,compound,shipping,position)
		VALUES('DE','','','','','VAT',19,1,false,true,0)`)
	s.exec(`INSERT INTO commerce.stock_locations(location_id,rank,country_code) VALUES(12,1,'DE')`)
	s.shirt, s.ebook, s.mug = s.product("Shirt", "20.00", true, false), s.product("Ebook", "5.00", false, true), s.product("Mug", "8.00", true, false)
	s.stock(s.shirt, 12, 8)
	s.stock(s.mug, 12, 0)
	return s
}

var german = OrderAddress{FirstName: "Ada", LastName: "Lovelace", Address1: "Unter den Linden 1", City: "Berlin", Postcode: "10117", Country: "DE", Email: "ada@example.test"}

// place writes a pending manual order of the given lines and answers its id.
func (s *shop) place(lines ...ManualLine) int64 {
	s.t.Helper()
	out, err := s.svc.SaveManual(s.t.Context(), s.actor, ManualInput{Key: uuid.NewString(), Order: ManualOrder{Status: "pending", Billing: german, Shipping: german, LineItems: lines}})
	if err != nil || out.Status != "saved" || out.ID < 1 {
		s.t.Fatalf("manual order: %+v %v (audited: %v)", out, err, s.audit.errs)
	}
	return out.ID
}

func (s *shop) order(id int64) Order {
	s.t.Helper()
	o, err := s.svc.Get(s.t.Context(), s.actor.StoreID, id)
	if err != nil {
		s.t.Fatal(err)
	}
	return o
}

func (s *shop) version(id int64) string {
	s.t.Helper()
	ops, err := s.svc.Operations(s.t.Context(), s.actor.StoreID, id)
	if err != nil {
		s.t.Fatal(err)
	}
	return ops.Version
}

// paid records the order's payment, as the merchant does for money received outside a provider.
func (s *shop) paid(id int64) {
	s.t.Helper()
	out, err := s.svc.Operate(s.t.Context(), s.actor, id, "mark-paid", "", OperationInput{Key: uuid.NewString(), ExpectedVersion: s.version(id)})
	if err != nil || out.Status != "saved" {
		s.t.Fatalf("mark paid: %+v %v", out, err)
	}
}

func refused(t *testing.T, err error, status int, code string) {
	t.Helper()
	r, ok := err.(*Refusal)
	if !ok || r.Status != status || r.Code != code {
		t.Fatalf("want refusal %d %s, got %v", status, code, err)
	}
}
