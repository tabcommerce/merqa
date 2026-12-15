// Package nativefixture seeds a store's own commerce.* rows for tests that run
// against the real test database.
package nativefixture

import (
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/platform/pgtest"
)

type Store struct {
	T  *testing.T
	DB *pgxpool.Pool
	ID uuid.UUID
}

// New creates a store that sells in USD with two decimals, tax-exclusive
// prices and stock management on.
func New(t *testing.T, db *pgxpool.Pool) Store {
	t.Helper()
	s := Store{T: t, DB: db, ID: pgtest.Store(t, db)}
	s.Exec(`INSERT INTO commerce.store_settings(currency, price_decimals, weight_unit, base_country, prices_include_tax, tax_based_on, shipping_tax_class, manage_stock_enabled, checkout_settings)
	        VALUES ('USD', 2, 'kg', 'US', false, 'shipping', 'inherit', true, '{}')`)
	return s
}

// Exec runs a statement.
func (s Store) Exec(sql string, args ...any) {
	s.T.Helper()
	if _, err := s.DB.Exec(s.T.Context(), sql, args...); err != nil {
		s.T.Fatal(err)
	}
}

// ID64 runs a statement and returns its id.
func (s Store) ID64(sql string, args ...any) int64 {
	s.T.Helper()
	var id int64
	if err := s.DB.QueryRow(s.T.Context(), sql, args...).Scan(&id); err != nil {
		s.T.Fatal(err)
	}
	return id
}

// Product adds an active simple product at a regular price.
func (s Store) Product(title, slug, price string) int64 {
	s.T.Helper()
	return s.ID64(`INSERT INTO commerce.products(title, slug, status, online_store, product_kind, regular_price, stock_status, tax_status, tax_class, images)
	               VALUES ($1, $2, 'active', true, 'simple', $3::numeric, 'instock', 'taxable', '', '[]') RETURNING id`, title, slug, price)
}

// Variable adds an active variable product with one option.
func (s Store) Variable(title, slug, option string, values ...string) int64 {
	s.T.Helper()
	id := s.ID64(`INSERT INTO commerce.products(title, slug, status, online_store, product_kind, stock_status, tax_status, tax_class, images)
	              VALUES ($1, $2, 'active', true, 'variable', 'instock', 'taxable', '', '[]') RETURNING id`, title, slug)
	s.Exec(`WITH o AS (INSERT INTO commerce.product_options(product_id,name,position) VALUES($1,$2,1) RETURNING id)
 INSERT INTO commerce.product_option_values(option_id,name,position) SELECT o.id,v.name,v.ord FROM o CROSS JOIN unnest($3::text[]) WITH ORDINALITY v(name,ord)`, id, option, values)
	return id
}

// Variant adds a variant in the given status ('publish' or 'private').
func (s Store) Variant(product int64, value, price, status string) int64 {
	s.T.Helper()
	return s.ID64(`WITH v AS (INSERT INTO commerce.product_variants(product_id, title, regular_price, stock_status, position, status)
	               VALUES ($1, $2::text, $3::numeric, 'instock', 1, $4) RETURNING id)
 INSERT INTO commerce.variant_option_values SELECT v.id,o.id,x.id FROM v CROSS JOIN commerce.product_options o
 JOIN commerce.product_option_values x ON x.option_id=o.id WHERE o.product_id=$1 AND x.name=$2 RETURNING variant_id`, product, value, price, status)
}

// Location adds an active stock location that fulfils online orders.
func (s Store) Location(id int64, country string) {
	s.T.Helper()
	s.Exec(`INSERT INTO commerce.stock_locations(location_id, rank, active, fulfills_online, country_code) VALUES ($1::bigint, $1::int, true, true, $2)
	        ON CONFLICT DO NOTHING`, id, country)
}

// TrackProduct makes a simple product manage its own stock with quantity units at location 1.
func (s Store) TrackProduct(product, quantity int64) {
	s.T.Helper()
	s.Location(1, "US")
	s.Exec(`UPDATE commerce.products SET manage_stock = true, backorders = 'no' WHERE id = $1`, product)
	s.Balance(product, 1, quantity)
}

// TrackVariant makes a variant manage its own stock with quantity units at location 1.
func (s Store) TrackVariant(variant, quantity int64) {
	s.T.Helper()
	s.Location(1, "US")
	s.Exec(`UPDATE commerce.product_variants SET manage_stock = true, backorders = 'no' WHERE id = $1`, variant)
	s.Balance(variant, 1, quantity)
}

// Balance sets an owner's stock at a location.
func (s Store) Balance(owner, location, quantity int64) {
	s.T.Helper()
	s.Exec(`INSERT INTO commerce.stock_owners(owner_id) VALUES ($1) ON CONFLICT DO NOTHING`, owner)
	s.Exec(`INSERT INTO commerce.stock_balances(owner_id, location_id, quantity) VALUES ($1, $2, $3)
	        ON CONFLICT (owner_id, location_id) DO UPDATE SET quantity = EXCLUDED.quantity`, owner, location, quantity)
}

// TaxRate adds a rate; rate is a percentage such as "20" or "7.25".
func (s Store) TaxRate(country, state, class, rate string, priority int, compound, shipping bool) int64 {
	s.T.Helper()
	return s.ID64(`INSERT INTO commerce.tax_rates(country_code, state_code, tax_class, name, rate, priority, compound, shipping, position)
	               VALUES ($1::text, $2, $3, $1::text || ' tax', $4::numeric, $5, $6, $7, 0) RETURNING id`, country, state, class, rate, priority, compound, shipping)
}

// Customer adds a customer.
func (s Store) Customer(email string) int64 {
	s.T.Helper()
	return s.ID64(`INSERT INTO commerce.customers(email, first_name, last_name) VALUES ($1, 'Ada', 'Lovelace') RETURNING id`, email)
}

// USMarket is a markets document with one primary market selling to the
// United States in USD and one market below it selling to France in EUR at
// half the rate, both shipped by the primary market's options.
const USMarket = `[
 {"id":"us","name":"United States","primary":true,"active":true,"countries":["US"],"currency":"USD","currency_decimals":2,"rate":"1","rounding":"none","languages":["en_US"]},
 {"id":"fr","name":"France","active":true,"countries":["FR"],"currency":"EUR","currency_decimals":2,"rate":"0.5","rounding":"none","languages":["fr_FR"],"parent_id":"us",
  "inheritance":{"currency":"custom","catalogs":"inherit","domain_language":"custom","shipping":"inherit"}}]`

// Markets saves the store's markets document.
func (s Store) Markets(document string) {
	s.T.Helper()
	s.Exec(`INSERT INTO store_markets(markets) VALUES ($1::jsonb)
	        ON CONFLICT (singleton) DO UPDATE SET markets = EXCLUDED.markets, version = store_markets.version + 1`, document)
}

// FlatShipping adds an enabled delivery option of a market at one flat cost (store currency).
func (s Store) FlatShipping(market, title, cost string) int64 {
	s.T.Helper()
	return s.ID64(`INSERT INTO shipping_options(market_id, position, enabled, title, rates)
	               VALUES ($1, 1, true, $2, jsonb_build_array(jsonb_build_object('id', 'flat', 'type', 'flat', 'cost', $3::text))) RETURNING id`, market, title, cost)
}

// Gateways enables payment methods by id.
func (s Store) Gateways(ids ...string) {
	s.T.Helper()
	s.Exec(`INSERT INTO store_gateways(scanned_at, gateways)
	        SELECT  now(), COALESCE(jsonb_agg(jsonb_build_object('id', id, 'title', '', 'enabled', true, 'supported', true)), '[]') FROM unnest($1::text[]) AS id
	        ON CONFLICT (singleton) DO UPDATE SET gateways = EXCLUDED.gateways`, ids)
}

// DiscountRule publishes a discount rule from its configuration document.
func (s Store) DiscountRule(code, title, definition string) int64 {
	s.T.Helper()
	return s.ID64(`WITH d AS (INSERT INTO commerce.discounts(title,method,status,starts_at,definition) VALUES ($2,'code','active','2000-01-01',$3) RETURNING id)
 INSERT INTO commerce.discount_codes(discount_id,code) SELECT id,$1 FROM d RETURNING discount_id`, code, title, definition)
}

// Count runs a count query.
func (s Store) Count(sql string, args ...any) int64 {
	s.T.Helper()
	return s.ID64(sql, args...)
}
