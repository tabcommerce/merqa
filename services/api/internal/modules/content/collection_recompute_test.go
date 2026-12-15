package content

import (
	"context"
	_ "embed"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/platform/pgtest"
)

// The membership function of the baseline schema, as pg_temp.legacy_recompute_collection_members.
//
//go:embed testdata/legacy_recompute_collection_members.sql
var legacyRecompute string

//go:embed testdata/collection_membership_seed.sql
var membershipSeed string

// membershipOutcome is what one recompute leaves behind: every stored row as
// collection:product:rank:manual, the rows the function reported, and the
// collections whose stored rows it changed. A member's rank is its place when
// the collection is read by position: positions order members and need not be
// consecutive, so their values are not compared.
type membershipOutcome struct{ stored, reported, changed []string }

const storedMembership = `SELECT collection_id||':'||product_id||':'||row_number() OVER (PARTITION BY collection_id ORDER BY position NULLS LAST,product_id)||':'||coalesce(manual::text,'null')
		FROM commerce.collection_products ORDER BY collection_id,product_id`

// recomputeOutcome applies calls in one transaction and rolls it back, so
// every outcome of a test starts from the same committed catalog.
func recomputeOutcome(t *testing.T, db *pgxpool.Pool, store uuid.UUID, calls ...string) membershipOutcome {
	t.Helper()
	ctx := t.Context()
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	if _, err = tx.Exec(ctx, legacyRecompute); err != nil {
		t.Fatal(err)
	}
	var out membershipOutcome
	before, err := tx.Query(ctx, storedMembership)
	if err != nil {
		t.Fatal(err)
	}
	was, err := pgx.CollectRows(before, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	for _, call := range calls {
		rows, err := tx.Query(ctx, `SELECT collection_id||':'||product_id FROM `+call, store)
		if err != nil {
			t.Fatal(call, err)
		}
		reported, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatal(call, err)
		}
		slices.Sort(reported)
		out.reported = append(out.reported, reported...)
	}
	rows, err := tx.Query(ctx, storedMembership)
	if err != nil {
		t.Fatal(err)
	}
	if out.stored, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
		t.Fatal(err)
	}
	out.changed = collectionsOf(append(difference(was, out.stored), difference(out.stored, was)...))
	return out
}

// collectionsOf lists the collections of rows that start with "collection:".
func collectionsOf(rows []string) []string {
	out := []string{}
	for _, row := range rows {
		collection, _, _ := strings.Cut(row, ":")
		out = append(out, collection)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// requireSameMembership compares what the function left with what the legacy
// one left: the same members in the same order. The legacy function numbered
// members from 1 and reported every row whose number moved; the function
// reports the rows it wrote, which is at least one row of every collection
// whose members or order changed, and no row of any other.
func requireSameMembership(t *testing.T, name string, want, got membershipOutcome) {
	t.Helper()
	if !slices.Equal(want.stored, got.stored) {
		t.Fatalf("%s: stored rows differ\nlegacy only: %v\nnew only:    %v", name, difference(want.stored, got.stored), difference(got.stored, want.stored))
	}
	if reported := collectionsOf(got.reported); !slices.Equal(got.changed, reported) {
		t.Fatalf("%s: changed collections %v, reported %v", name, got.changed, reported)
	}
}

func difference(a, b []string) []string {
	var out []string
	for _, v := range a {
		if !slices.Contains(b, v) {
			out = append(out, v)
		}
	}
	return out
}

func membershipCatalog(t *testing.T) (*pgxpool.Pool, uuid.UUID) {
	t.Helper()
	db := pgtest.DB(t)
	store := pgtest.Store(t, db)
	if _, err := db.Exec(t.Context(), membershipSeed); err != nil {
		t.Fatal(err)
	}
	return db, store
}

const (
	legacyCall = "pg_temp.legacy_recompute_collection_members(%s,%d,$1)"
	arrayCall  = "commerce.recompute_collection_members(%s,%s::bigint[],$1)"
)

func TestRecomputeEveryProductMatchesLegacyFunction(t *testing.T) {
	db, store := membershipCatalog(t)

	legacy := recomputeOutcome(t, db, store, fmt.Sprintf(legacyCall, "'{0}'", 0))
	requireSameMembership(t, "every collection", legacy, recomputeOutcome(t, db, store, fmt.Sprintf(arrayCall, "'{0}'", "'{0}'")))
	requireSameMembership(t, "single-product signature", legacy, recomputeOutcome(t, db, store, "commerce.recompute_collection_members('{0}',0::bigint,$1)"))

	// The catalog has to reach every kind of collection for the comparison to mean anything.
	members := map[string]int{}
	for _, row := range legacy.stored {
		collection, _, _ := strings.Cut(row, ":")
		members[collection]++
	}
	empty := []string{"6", "40", "41", "53", "54", "55"}
	rows, err := db.Query(t.Context(), `SELECT id::text FROM commerce.collections ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	collections, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range collections {
		if n := members[id]; slices.Contains(empty, id) != (n == 0) || n == 240 {
			t.Fatalf("collection %s has %d of 240 products", id, n)
		}
	}

	var one, each []string
	for _, id := range collections {
		one = append(one, fmt.Sprintf(legacyCall, "'{"+id+"}'", 0))
		each = append(each, fmt.Sprintf(arrayCall, "'{"+id+"}'", "'{0}'"))
	}
	requireSameMembership(t, "one collection at a time", recomputeOutcome(t, db, store, one...), recomputeOutcome(t, db, store, each...))
	requireSameMembership(t, "some collections", recomputeOutcome(t, db, store, fmt.Sprintf(legacyCall, "'{2,3,22,56,57}'", 0)),
		recomputeOutcome(t, db, store, fmt.Sprintf(arrayCall, "'{2,3,22,56,57}'", "'{0}'")))
}

// A product write used to recompute every collection for every product. From
// a consistent membership, recomputing the written products alone has to
// leave exactly the rows that full recompute left.
func TestRecomputeWrittenProductsMatchesLegacyFullRecompute(t *testing.T) {
	db, store := membershipCatalog(t)
	ctx := t.Context()
	if _, err := db.Exec(ctx, `SELECT count(*) FROM commerce.recompute_collection_members('{0}','{0}'::bigint[],$1)`, store); err != nil {
		t.Fatal(err)
	}
	// What product writes change: every input a rule or a position reads.
	if _, err := db.Exec(ctx, `
		UPDATE commerce.products SET title='Aardvark Lamp' WHERE id=12;
		UPDATE commerce.products SET title='zz last hoodie',vendor='Vendor 2',product_type='Home' WHERE id=30;
		UPDATE commerce.products SET stock_status='outofstock' WHERE id=44;
		UPDATE commerce.products SET stock_status='instock' WHERE id=45;
		UPDATE commerce.products SET regular_price=500,sale_price=NULL WHERE id=60;
		UPDATE commerce.products SET sale_price=1 WHERE id=63;
		UPDATE commerce.product_variants SET regular_price=1,sale_price=NULL WHERE product_id=70;
		UPDATE commerce.product_variants SET status='private' WHERE product_id=71;
		DELETE FROM commerce.product_tag_links WHERE product_id=80;
		INSERT INTO commerce.product_tag_links(product_id,tag_id) VALUES (90,3),(90,5) ON CONFLICT DO NOTHING;
		DELETE FROM commerce.product_brand_links WHERE product_id=91;
		INSERT INTO commerce.product_brand_links(product_id,brand_id) VALUES (96,2) ON CONFLICT DO NOTHING;
		UPDATE commerce.native_metafield_documents SET values_json='{"custom":{"material":"Leather","weight":"999","features":["vegan"],"release":"2026-01-01","is_new":"true","ratio":"1.5"}}' WHERE owner_id=100;
		DELETE FROM commerce.native_metafield_documents WHERE owner_id=101;
		INSERT INTO commerce.products(id,title,slug,status,online_store,product_kind,regular_price,manage_stock,stock_status,backorders,vendor,product_type,images,metadata)
		VALUES (900,'Modern Hoodie 3','product-900','active',true,'simple',20,false,'instock','no','Vendor 2','Apparel','[]','{}');
		INSERT INTO commerce.product_tag_links(product_id,tag_id) VALUES (900,3);
	`); err != nil {
		t.Fatal(err)
	}
	written := []int64{12, 30, 44, 45, 60, 63, 70, 71, 80, 90, 91, 96, 100, 101, 900}

	full := recomputeOutcome(t, db, store, fmt.Sprintf(legacyCall, "'{0}'", 0))
	if slices.Equal(full.reported, []string(nil)) {
		t.Fatal("the writes changed no membership")
	}
	batch := recomputeOutcome(t, db, store, fmt.Sprintf(arrayCall, "'{0}'", int64Array(written)))
	requireSameMembership(t, "written products in one call", full, batch)

	// One call per product is what the single-product entry points run. The
	// legacy single-product path ranked every collection on each call, so it
	// reported rows of products written later earlier; only the rows left
	// behind are comparable.
	var legacyEach, arrayEach []string
	for _, id := range written {
		legacyEach = append(legacyEach, fmt.Sprintf(legacyCall, "'{0}'", id))
		arrayEach = append(arrayEach, fmt.Sprintf(arrayCall, "'{0}'", int64Array([]int64{id})))
	}
	for name, each := range map[string]membershipOutcome{"legacy": recomputeOutcome(t, db, store, legacyEach...), "new": recomputeOutcome(t, db, store, arrayEach...)} {
		if !slices.Equal(full.stored, each.stored) {
			t.Fatalf("one %s call per product: stored rows differ\nfull only: %v\neach only: %v", name, difference(full.stored, each.stored), difference(each.stored, full.stored))
		}
	}

	// Named collections with a named product, as a metafield write runs it:
	// the product's own rows are placed, so the other written products are
	// recomputed first, as their own writes would have.
	others := slices.DeleteFunc(slices.Clone(written), func(id int64) bool { return id == 100 })
	var legacyOthers []string
	for _, id := range others {
		legacyOthers = append(legacyOthers, fmt.Sprintf(legacyCall, "'{0}'", id))
	}
	requireSameMembership(t, "named collections",
		recomputeOutcome(t, db, store, append(legacyOthers, fmt.Sprintf(legacyCall, "'{1,2,29,33,38,51}'", 100))...),
		recomputeOutcome(t, db, store, fmt.Sprintf(arrayCall, "'{0}'", int64Array(others)), fmt.Sprintf(arrayCall, "'{1,2,29,33,38,51}'", "'{100}'")))
}

// A product write places that product's rows and leaves every other row as
// it is, however large the collection: the cost of a save does not follow the
// size of the collections the product is in.
func TestRecomputeWrittenProductWritesOnlyItsOwnRows(t *testing.T) {
	db, store := membershipCatalog(t)
	ctx := t.Context()
	if _, err := db.Exec(ctx, `SELECT count(*) FROM commerce.recompute_collection_members('{0}','{0}'::bigint[],$1)`, store); err != nil {
		t.Fatal(err)
	}
	others := func() map[string]string {
		rows, err := db.Query(ctx, `SELECT collection_id||':'||product_id,position||':'||manual||':'||xmin FROM commerce.collection_products WHERE product_id NOT IN (12,900)`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		out := map[string]string{}
		for rows.Next() {
			var k, v string
			if err := rows.Scan(&k, &v); err != nil {
				t.Fatal(err)
			}
			out[k] = v
		}
		return out
	}
	before := others()
	// 12 moves within its collections, then leaves the in-stock one; 900 is new.
	for _, step := range []string{
		`UPDATE commerce.products SET title='zzz moved to the end' WHERE id=12`,
		`UPDATE commerce.products SET title='Aaa moved to the front',created_at='2020-01-01' WHERE id=12`,
		`UPDATE commerce.products SET stock_status='outofstock' WHERE id=12`,
		`INSERT INTO commerce.products(id,title,slug,status,online_store,product_kind,regular_price,manage_stock,stock_status,backorders,vendor,product_type,images,metadata)
		 VALUES (900,'Modern Hoodie 3','product-900','active',true,'simple',20,false,'instock','no','Vendor 2','Apparel','[]','{}');
		 INSERT INTO commerce.product_tag_links(product_id,tag_id) VALUES (900,3)`,
	} {
		if _, err := db.Exec(ctx, step); err != nil {
			t.Fatal(err)
		}
		var foreign, own int
		if err := db.QueryRow(ctx, `SELECT count(*) FILTER (WHERE product_id NOT IN (12,900)),count(*) FILTER (WHERE product_id IN (12,900))
			FROM commerce.recompute_collection_members('{0}','{12,900}'::bigint[],$1)`, store).Scan(&foreign, &own); err != nil || foreign != 0 || own == 0 {
			t.Fatalf("%s: reported %d rows of other products and %d of its own, %v", step, foreign, own, err)
		}
		if after := others(); !maps.Equal(before, after) {
			t.Fatalf("%s: rows of other products were written", step)
		}
		// The rows it left are where a full ranking puts them.
		if full := recomputeOutcome(t, db, store, fmt.Sprintf(legacyCall, "'{0}'", 0)); len(full.changed) != 0 {
			t.Fatalf("%s: a full ranking still changes collections %v", step, full.changed)
		}
		if again := recomputeOutcome(t, db, store, fmt.Sprintf(arrayCall, "'{0}'", "'{0}'")); len(again.reported) != 0 {
			t.Fatalf("%s: a full recompute wrote %v", step, again.reported)
		}
	}
}

// Products that keep landing in the same gap use it up. The collection is
// then spaced out again and the order holds through it, in every sort order.
func TestRecomputeWrittenProductsKeepOrderWhenAGapRunsOut(t *testing.T) {
	db, store := membershipCatalog(t)
	ctx := t.Context()
	if _, err := db.Exec(ctx, `SELECT count(*) FROM commerce.recompute_collection_members('{0}','{0}'::bigint[],$1)`, store); err != nil {
		t.Fatal(err)
	}
	// Forty products take adjacent titles and creation times one after the
	// other, each landing next to the one before; one call per product.
	var calls []string
	for i := range 40 {
		id := int64(100 + i)
		if _, err := db.Exec(ctx, `UPDATE commerce.products SET title='Modern Hoodie 3 '||lpad($2::int::text,3,'0'),created_at=timestamptz '2026-01-01 05:00'+make_interval(secs => $3::int) WHERE id=$1`,
			id, 40-i, i%7); err != nil {
			t.Fatal(err)
		}
		calls = append(calls, fmt.Sprintf(arrayCall, "'{0}'", int64Array([]int64{id})))
		if _, err := db.Exec(ctx, `SELECT count(*) FROM `+calls[i], store); err != nil {
			t.Fatal(err)
		}
	}
	var respaced int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM (SELECT FROM commerce.collection_products GROUP BY collection_id HAVING count(*)>40 AND bool_and(position%1024=0)) c`).Scan(&respaced); err != nil || respaced == 0 {
		t.Fatalf("no collection was spaced out again: %d %v", respaced, err)
	}
	if full := recomputeOutcome(t, db, store, fmt.Sprintf(legacyCall, "'{0}'", 0)); len(full.changed) != 0 {
		t.Fatalf("a full ranking changes collections %v", full.changed)
	}
}

func int64Array(ids []int64) string {
	out := "'{"
	for i, id := range ids {
		if i > 0 {
			out += ","
		}
		out += fmt.Sprint(id)
	}
	return out + "}'"
}

// Products the write left alone keep their rows, even stale ones: recomputing
// a product reads and writes that product's membership only.
func TestRecomputeWrittenProductsLeavesOtherProductsAlone(t *testing.T) {
	db, store := membershipCatalog(t)
	ctx := t.Context()
	if _, err := db.Exec(ctx, `SELECT count(*) FROM commerce.recompute_collection_members('{0}','{0}'::bigint[],$1)`, store); err != nil {
		t.Fatal(err)
	}
	// Product 44 leaves "in stock" (collection 18) behind the function's back; product 45 is the one written.
	if _, err := db.Exec(ctx, `UPDATE commerce.products SET stock_status='outofstock' WHERE id IN (44,45)`); err != nil {
		t.Fatal(err)
	}
	var reported int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM commerce.recompute_collection_members('{0}','{45}'::bigint[],$1) WHERE product_id=44`, store).Scan(&reported); err != nil || reported != 0 {
		t.Fatal(reported, err)
	}
	var stale, written bool
	if err := db.QueryRow(ctx, `SELECT EXISTS (SELECT FROM commerce.collection_products WHERE collection_id=18 AND product_id=44),
		EXISTS (SELECT FROM commerce.collection_products WHERE collection_id=18 AND product_id=45)`).Scan(&stale, &written); err != nil {
		t.Fatal(err)
	}
	if !stale || written {
		t.Fatalf("unwritten product kept=%t, written product kept=%t", stale, written)
	}
	// No product named: nothing is recomputed.
	if err := db.QueryRow(ctx, `SELECT count(*) FROM commerce.recompute_collection_members('{0}','{}'::bigint[],$1)`, store).Scan(&reported); err != nil || reported != 0 {
		t.Fatal(reported, err)
	}
}
