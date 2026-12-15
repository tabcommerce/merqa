package catalog

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http/httptest"

	"fmt"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"os"
	"slices"
	"strings"
	"sync"
	"tabcommerce.io/storefront/internal/modules/catalog"
	"tabcommerce.io/storefront/internal/modules/commerceread"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/storefront/internal/testutil/nativefixture"
)

type planDB struct {
	*pgxpool.Pool
	t *testing.T
}
type planTx struct {
	pgx.Tx
	t *testing.T
}

func (d planDB) BeginTx(ctx context.Context, o pgx.TxOptions) (pgx.Tx, error) {
	tx, e := d.Pool.BeginTx(ctx, o)
	return planTx{tx, d.t}, e
}
func (p planTx) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	name, _, _ := strings.Cut(sql, "\n")
	if slices.Contains([]string{"-- name: Candidates :many", "-- name: Offers :many", "-- name: Choices :many", "-- name: Fields :many"}, name) {
		rows, e := p.Tx.Query(ctx, "EXPLAIN (ANALYZE,BUFFERS) "+sql, args...)
		if e != nil {
			return nil, e
		}
		lines, e := pgx.CollectRows(rows, pgx.RowTo[string])
		if e != nil {
			return nil, e
		}
		p.t.Log(name, "\n", strings.Join(lines, "\n"))
	}
	return p.Tx.Query(ctx, sql, args...)
}

func catalogRoute(db *pgxpool.Pool, store uuid.UUID) *chi.Mux {
	r := chi.NewRouter()
	svc := catalog.New(catalog.Deps{Host: func(context.Context, string) (uuid.UUID, error) { return store, nil }, CatalogReader: commerceread.Reader{DB: db}})
	Register(r, svc, slog.New(slog.DiscardHandler), false)
	return r
}

func postQuery(r *chi.Mux, body []byte) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", "/api/storefront/v1/products/query", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestUnknownFilter(t *testing.T) {
	db := pgtest.Pool(t)
	s := nativefixture.New(t, db)
	w := postQuery(catalogRoute(db, s.ID), []byte(`{"filters":[{"key":"option:unknown","values":["Red"]}]}`))
	if w.Code != 400 || !strings.Contains(w.Body.String(), "merqa_bad_filter") {
		t.Fatal(w.Code, w.Body.String())
	}
}

// Opt-in capacity run, including page hydration and HTTP serialization.
func TestDiscoveryCapacity(t *testing.T) {
	if os.Getenv("MERQA_DISCOVERY_CAPACITY") != "1" {
		t.Skip("set MERQA_DISCOVERY_CAPACITY=1 for the 100000 variant fixture")
	}
	db := pgtest.Pool(t)
	s := nativefixture.New(t, db)
	s.Exec(`INSERT INTO commerce.store_settings(checkout_settings) VALUES('{"discovery":{"filters":[{"key":"option:size"},{"key":"availability"},{"key":"metafield:product:x.material"},{"key":"price"}]}}') ON CONFLICT(singleton) DO UPDATE SET checkout_settings=excluded.checkout_settings`)
	s.Exec(`INSERT INTO commerce.products(title,slug,status,product_kind) SELECT 'Fixture '||i,'fixture-'||i,'active','variable' FROM generate_series(1,5000) i`)
	s.Exec(`INSERT INTO commerce.product_options(product_id,name,position) SELECT id,'Size',1 FROM commerce.products`)
	s.Exec(`INSERT INTO commerce.product_option_values(option_id,name,position) SELECT id,'size-'||i,i FROM commerce.product_options CROSS JOIN generate_series(1,20)i`)
	s.Exec(`WITH v AS (INSERT INTO commerce.product_variants(product_id,title,status,regular_price,position) SELECT product_id,x.name,'publish',x.position,x.position FROM commerce.product_options o JOIN commerce.product_option_values x ON x.option_id=o.id RETURNING id,product_id,position)
 INSERT INTO commerce.variant_option_values SELECT v.id,o.id,x.id FROM v JOIN commerce.product_options o USING(product_id) JOIN commerce.product_option_values x ON x.option_id=o.id AND x.position=v.position`)
	s.Exec(`INSERT INTO commerce.native_metafield_documents(source_id,owner_type,owner_id,values_json) SELECT $1,'product',id,jsonb_build_object('x',jsonb_build_object('material','material-'||(id%125))) FROM commerce.products`, s.ID)
	s.Exec(`INSERT INTO commerce.native_field_definitions(owner_type,namespace,key,name,value_type,is_list,public_read,filterable) VALUES('product','x','material','Material','single_line_text_field',false,true,true)`)
	s.Exec("ANALYZE")
	query := data.ProductQuery{Page: 2, PerPage: 24, Filters: []data.ProductFilter{{Key: "option:size", Values: []string{"size-2", "size-4"}}, {Key: "metafield:product:x.material", Values: []string{"material-99"}}, {Key: "availability", Values: []string{"1"}}}}
	check := func(r commerceread.Reader) error {
		out, e := r.Query(t.Context(), s.ID, data.Context{}, query)
		if e != nil {
			return e
		}
		if out.Total != 40 || out.Pages != 2 || len(out.Products) != 16 || !out.Facets[2].Truncated || len(out.Facets[2].Values) != 100 || out.Facets[2].Values[0].Value != "material-99" {
			return fmt.Errorf("invalid capacity response %d %+v", out.Total, out.Facets)
		}
		return nil
	}
	if e := check(commerceread.Reader{DB: planDB{db, t}}); e != nil {
		t.Fatal(e)
	}
	route := catalogRoute(db, s.ID)
	body, err := json.Marshal(query)
	if err != nil {
		t.Fatal(err)
	}
	for _, workers := range []int{1, 4} {
		times := make([]time.Duration, 100)
		var wg sync.WaitGroup
		for i := range workers {
			wg.Go(func() {
				for j := i; j < len(times); j += workers {
					start := time.Now()
					w := postQuery(route, body)
					if w.Code != 200 || !strings.Contains(w.Body.String(), `"total":40`) {
						t.Error(w.Code, w.Body.String()[:min(250, w.Body.Len())])
						return
					}
					times[j] = time.Since(start)
				}
			})
		}
		wg.Wait()
		if t.Failed() {
			return
		}
		slices.Sort(times)
		t.Logf("5000x20 HTTP handler n=100 concurrency=%d p50=%s p95=%s max=%s", workers, times[49], times[94], times[99])
	}
}
