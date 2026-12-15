package content

import (
	"log/slog"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/platform/pgtest"
)

// Rules name tags and brands. Renaming or deleting one moves the products
// that carry it in and out of the collections with a rule on its old or new
// name, and recomputes nothing else.
func TestRenamedAndDeletedTermsMoveOnlyTheirOwnProducts(t *testing.T) {
	for _, kind := range []string{"tags", "brands"} {
		t.Run(kind, func(t *testing.T) {
			db := pgtest.Pool(t)
			store := pgtest.Store(t, db)
			s := New(Deps{DB: db, Audit: audit.New(audit.Deps{DB: db, Logger: slog.New(slog.DiscardHandler)})})
			a := audit.Actor{StoreID: store}
			ctx := t.Context()
			field, links := "tag", "commerce.product_tag_links(product_id,tag_id)"
			if kind == "brands" {
				field, links = "brand", "commerce.product_brand_links(product_id,brand_id)"
			}
			if _, err := db.Exec(ctx, `INSERT INTO commerce.products(id,title,slug,product_kind,status,vendor) VALUES
				(1,'Carries the term','p1','simple','active',''),(2,'Carries it too','p2','simple','active',''),
				(3,'Carries another term','p3','simple','active',''),(4,'Drifted bystander','p4','simple','active','')`); err != nil {
				t.Fatal(err)
			}
			term, err := s.Save(ctx, a, kind, 0, "", uuid.NewString(), ContentInput{Title: "Summer"})
			if err != nil {
				t.Fatal(err)
			}
			other, err := s.Save(ctx, a, kind, 0, "", uuid.NewString(), ContentInput{Title: "Winter"})
			if err != nil {
				t.Fatal(err)
			}
			if _, err = db.Exec(ctx, `INSERT INTO `+links+` VALUES (1,$1),(2,$1),(3,$2)`, term.ID, other.ID); err != nil {
				t.Fatal(err)
			}
			collection := func(title string, conditions ...CollectionCondition) int64 {
				t.Helper()
				out, err := s.Save(ctx, a, "collections", 0, "", uuid.NewString(), ContentInput{Title: title, Collection: &CollectionSettings{Mode: "automated", StorefrontVisible: true, Rules: &CollectionRules{Match: "all", Conditions: conditions}}})
				if err != nil {
					t.Fatal(err)
				}
				return out.ID
			}
			summer := collection("Summer", CollectionCondition{Field: field, Operator: "eq", Value: "summer"})
			sun := collection("Sun", CollectionCondition{Field: field, Operator: "eq", Value: "Sun"})
			notSun := collection("Not sun", CollectionCondition{Field: field, Operator: "neq", Value: "sun"})
			unrelated := collection("Acme", CollectionCondition{Field: "vendor", Operator: "eq", Value: "acme"})
			members := func(id int64) []int64 {
				t.Helper()
				rows, err := db.Query(ctx, `SELECT product_id FROM commerce.collection_products WHERE collection_id=$1 ORDER BY product_id`, id)
				if err != nil {
					t.Fatal(err)
				}
				ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
				if err != nil {
					t.Fatal(err)
				}
				return ids
			}
			check := func(step string, want map[int64][]int64) {
				t.Helper()
				for id, ids := range want {
					if got := members(id); !slices.Equal(got, ids) {
						t.Fatalf("%s: collection %d has %v, want %v", step, id, got, ids)
					}
				}
				// Product 4 became an "acme" product behind the function's back: a term
				// change that recomputed more than its own scope would place it.
				var pending int
				tx, err := db.Begin(ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer tx.Rollback(ctx)
				if err := tx.QueryRow(ctx, `SELECT count(*) FROM commerce.recompute_collection_members('{0}','{1,2,3}'::bigint[],$1)`, store).Scan(&pending); err != nil || pending != 0 {
					t.Fatalf("%s: products 1-3 are not settled: %d rows pending, %v", step, pending, err)
				}
			}
			if _, err = db.Exec(ctx, `UPDATE commerce.products SET vendor='acme' WHERE id=4`); err != nil {
				t.Fatal(err)
			}
			check("start", map[int64][]int64{summer: {1, 2}, sun: nil, notSun: {1, 2, 3, 4}, unrelated: nil})

			// A new description is not a rename.
			term, err = s.Save(ctx, a, kind, term.ID, term.Version, "", ContentInput{Title: "SUMMER", Slug: term.Slug})
			if err != nil {
				t.Fatal(err)
			}
			check("same name", map[int64][]int64{summer: {1, 2}, sun: nil, notSun: {1, 2, 3, 4}, unrelated: nil})

			term, err = s.Save(ctx, a, kind, term.ID, term.Version, "", ContentInput{Title: "Sun", Slug: term.Slug})
			if err != nil {
				t.Fatal(err)
			}
			check("renamed", map[int64][]int64{summer: nil, sun: {1, 2}, notSun: {3, 4}, unrelated: nil})

			if err = s.Delete(ctx, a, kind, term.ID, term.Version); err != nil {
				t.Fatal(err)
			}
			check("deleted", map[int64][]int64{summer: nil, sun: nil, notSun: {1, 2, 3, 4}, unrelated: nil})
		})
	}
}
