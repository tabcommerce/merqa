package products

import (
	"fmt"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/modules/audit"
)

// membershipScope is a rule collection of vendor "acme" plus a bystander whose
// vendor became "acme" without a recompute. A write entry point has to place
// the products it wrote and leave the bystander for its own write.
type membershipScope struct {
	s          *Service
	a          audit.Actor
	collection int64
	bystander  int64
}

func newMembershipScope(t *testing.T) membershipScope {
	t.Helper()
	s, a := catalogFixture(t)
	f := membershipScope{s: s, a: a, bystander: makeItem(t, s, a, "Bystander").ID}
	if err := s.deps.DB.QueryRow(t.Context(), `INSERT INTO commerce.collections(title,slug,mode,storefront_visible,sort_order,rules,sources)
		VALUES ('Acme','acme','automated',true,'title','{"match":"all","conditions":[{"field":"vendor","operator":"eq","value":"acme"}]}','[]') RETURNING id`).Scan(&f.collection); err != nil {
		t.Fatal(err)
	}
	f.drift(t, f.bystander)
	return f
}

// drift changes what the rule reads without a recompute.
func (f membershipScope) drift(t *testing.T, products ...int64) {
	t.Helper()
	if _, err := f.s.deps.DB.Exec(t.Context(), `UPDATE commerce.products SET vendor='acme' WHERE id=ANY($1)`, products); err != nil {
		t.Fatal(err)
	}
}

func (f membershipScope) members(t *testing.T) []int64 {
	t.Helper()
	rows, err := f.s.deps.DB.Query(t.Context(), `SELECT product_id FROM commerce.collection_products WHERE collection_id=$1 ORDER BY product_id`, f.collection)
	if err != nil {
		t.Fatal(err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		t.Fatal(err)
	}
	return ids
}

func (f membershipScope) variable(t *testing.T, name string) Product {
	t.Helper()
	opts := []ProductOptionInput{{Name: "Color", Values: []ProductOptionValueInput{{Name: "Red"}, {Name: "Blue"}}}}
	rows := []NewVariation{{SelectedOptions: []SelectedOptionInput{{Name: "Color", Value: "Red"}}, RegularPrice: "12"}}
	p, err := f.s.CreateWithVariations(t.Context(), f.a, ProductInput{Name: &name, Options: &opts}, rows, uuid.NewString())
	if err != nil || len(p.VariationIDs) != 1 {
		t.Fatal(p, err)
	}
	return p
}

func (f membershipScope) stocked(t *testing.T, name string, quantity int) Product {
	t.Helper()
	p, err := f.s.Create(t.Context(), f.a, ProductInput{Name: &name, StockQuantity: &quantity})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestProductWritesRecomputeOnlyTheWrittenProducts(t *testing.T) {
	f := newMembershipScope(t)
	s, a, ctx := f.s, f.a, t.Context()
	price, vendor := "15", "Acme"
	for _, tc := range []struct {
		name  string
		write func(t *testing.T) []int64
	}{
		{"create", func(t *testing.T) []int64 {
			name := "Created"
			p, err := s.Create(ctx, a, ProductInput{Name: &name, Vendor: &vendor})
			if err != nil {
				t.Fatal(err)
			}
			return []int64{p.ID}
		}},
		{"update", func(t *testing.T) []int64 {
			p := makeItem(t, s, a, "Updated")
			f.drift(t, p.ID)
			if _, err := s.Update(ctx, a, p.ID, ProductInput{RegularPrice: &price}); err != nil {
				t.Fatal(err)
			}
			return []int64{p.ID}
		}},
		{"batch edit", func(t *testing.T) []int64 {
			first, second, untouched := makeItem(t, s, a, "Batch one"), makeItem(t, s, a, "Batch two"), makeItem(t, s, a, "Batch unchanged")
			f.drift(t, first.ID, second.ID, untouched.ID)
			out, err := s.BatchEdit(ctx, a, []BatchEditItem{{first.ID, ProductInput{RegularPrice: &price}}, {untouched.ID, ProductInput{}}, {second.ID, ProductInput{RegularPrice: &price}}})
			if err != nil || out.Rows[0].Status != "saved" || out.Rows[1].Status != "unchanged" || out.Rows[2].Status != "saved" {
				t.Fatal(out, err)
			}
			return []int64{first.ID, second.ID}
		}},
		{"csv import", func(t *testing.T) []int64 {
			first, second := makeItem(t, s, a, "Csv one"), makeItem(t, s, a, "Csv two")
			f.drift(t, first.ID, second.ID)
			out, err := s.ApplyCSV(ctx, a, uuid.NewString(), fmt.Sprintf("id,name\n%d,Csv one renamed\n%d,Csv two renamed", first.ID, second.ID))
			if err != nil || len(out) != 2 || out[0].Status != "saved" || out[1].Status != "saved" {
				t.Fatal(out, err)
			}
			return []int64{first.ID, second.ID}
		}},
		{"change variations", func(t *testing.T) []int64 {
			p := f.variable(t, "Changed variants")
			f.drift(t, p.ID)
			out, err := s.ChangeVariations(ctx, a, p.ID, VariationsChange{Update: []VariationInput{{ID: p.VariationIDs[0], RegularPrice: &price}}})
			if err != nil || len(out.Saved) != 1 {
				t.Fatal(out, err)
			}
			return []int64{p.ID}
		}},
		{"generate variations", func(t *testing.T) []int64 {
			p := f.variable(t, "Generated variants")
			f.drift(t, p.ID)
			if n, err := s.GenerateVariations(ctx, a, p.ID, "12"); err != nil || n != 1 {
				t.Fatal(n, err)
			}
			return []int64{p.ID}
		}},
		{"create variation", func(t *testing.T) []int64 {
			p := f.variable(t, "Created variant")
			f.drift(t, p.ID)
			in := NativeVariationInput{SelectedOptions: []SelectedOptionInput{{Name: "Color", Value: "Blue"}}, RegularPrice: "12"}
			if _, err := s.CreateNativeVariation(ctx, a, p.ID, in); err != nil {
				t.Fatal(err)
			}
			return []int64{p.ID}
		}},
		{"set inventory to sold out", func(t *testing.T) []int64 {
			p := f.stocked(t, "Sold out", 5)
			f.drift(t, p.ID)
			if level, err := s.SetInventory(ctx, a, p.ID, 0, 5, 0); err != nil || level.StockStatus != "outofstock" {
				t.Fatal(level, err)
			}
			return []int64{p.ID}
		}},
		{"set inventory with receipt to sold out", func(t *testing.T) []int64 {
			p := f.stocked(t, "Sold out by receipt", 5)
			f.drift(t, p.ID)
			if _, err := s.SetInventoryWithReceipt(ctx, a, p.ID, 0, 5, 0, uuid.New()); err != nil {
				t.Fatal(err)
			}
			return []int64{p.ID}
		}},
		{"set stock state", func(t *testing.T) []int64 {
			qty := 5
			p := f.stocked(t, "Unmanaged", qty)
			f.drift(t, p.ID)
			if _, err := s.SetStockState(ctx, a, p.ID, 0, StockState{ManageStock: true, StockStatus: "instock", Quantity: &qty}, StockState{StockStatus: "outofstock"}); err != nil {
				t.Fatal(err)
			}
			return []int64{p.ID}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := f.members(t)
			written := tc.write(t)
			want := append(before, written...)
			slices.Sort(want)
			if got := f.members(t); !slices.Equal(got, want) {
				t.Fatalf("members %v, want %v (bystander %d)", got, want, f.bystander)
			}
		})
	}
	// The bystander's own write places it.
	if _, err := s.Update(ctx, a, f.bystander, ProductInput{RegularPrice: &price}); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(f.members(t), f.bystander) {
		t.Fatal("the bystander's own write did not place it")
	}
}

// Collection rules read the stock status, never the quantity: an adjustment
// that keeps the status recomputes nothing.
func TestStockAdjustmentsThatKeepTheStatusSkipMembership(t *testing.T) {
	f := newMembershipScope(t)
	s, a, ctx := f.s, f.a, t.Context()
	var soldOut int64
	if err := s.deps.DB.QueryRow(ctx, `INSERT INTO commerce.collections(title,slug,mode,storefront_visible,sort_order,rules,sources)
		VALUES ('Sold out','sold-out','automated',true,'title','{"match":"all","conditions":[{"field":"stock_status","operator":"eq","value":"outofstock"}]}','[]') RETURNING id`).Scan(&soldOut); err != nil {
		t.Fatal(err)
	}
	qty := 5
	p := f.stocked(t, "Counted", qty)
	f.drift(t, p.ID)

	if level, err := s.SetInventory(ctx, a, p.ID, 0, 5, 7); err != nil || level.StockStatus != "instock" {
		t.Fatal(level, err)
	}
	if _, err := s.SetInventoryWithReceipt(ctx, a, p.ID, 0, 7, 9, uuid.New()); err != nil {
		t.Fatal(err)
	}
	// Stock tracking turned off with the status kept.
	u := f.stocked(t, "Untracked", qty)
	f.drift(t, u.ID)
	if _, err := s.SetStockState(ctx, a, u.ID, 0, StockState{ManageStock: true, StockStatus: "instock", Quantity: &qty}, StockState{StockStatus: "instock"}); err != nil {
		t.Fatal(err)
	}
	if got := f.members(t); len(got) != 0 {
		t.Fatalf("a stock write that kept the status recomputed membership: %v", got)
	}

	// Leaving "in stock" is a rule input: the product joins both collections it now matches.
	if _, err := s.SetStockState(ctx, a, u.ID, 0, StockState{StockStatus: "instock"}, StockState{StockStatus: "outofstock"}); err != nil {
		t.Fatal(err)
	}
	if got := f.members(t); !slices.Equal(got, []int64{u.ID}) {
		t.Fatalf("members %v", got)
	}
	var listed bool
	if err := s.deps.DB.QueryRow(ctx, `SELECT EXISTS (SELECT FROM commerce.collection_products WHERE collection_id=$1 AND product_id=$2)`, soldOut, u.ID).Scan(&listed); err != nil || !listed {
		t.Fatal(listed, err)
	}

	// A variant's stock never moves its product between collections, whatever its status does.
	v := f.variable(t, "Counted variants")
	manage, zero := true, 0
	if _, err := s.ChangeVariations(ctx, a, v.ID, VariationsChange{Update: []VariationInput{{ID: v.VariationIDs[0], ManageStock: &manage}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetInventory(ctx, a, v.ID, v.VariationIDs[0], 0, 4); err != nil {
		t.Fatal(err)
	}
	if level, err := s.SetInventory(ctx, a, v.ID, v.VariationIDs[0], 4, zero); err != nil || level.StockStatus != "outofstock" {
		t.Fatal(level, err)
	}
	if err := s.deps.DB.QueryRow(ctx, `SELECT EXISTS (SELECT FROM commerce.collection_products WHERE collection_id=$1 AND product_id=$2)`, soldOut, v.ID).Scan(&listed); err != nil || listed {
		t.Fatal(listed, err)
	}
}
