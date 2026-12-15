package products

import (
	"testing"

	"github.com/jackc/pgx/v5"
)

func TestSettledStockStatus(t *testing.T) {
	for _, c := range []struct {
		managed               bool
		quantity              int
		backorders, requested string
		want                  string
	}{
		{false, 0, "", "", "instock"},
		{false, 0, "", "outofstock", "outofstock"},
		{false, 0, "", "onbackorder", "onbackorder"},
		{false, 0, "", "discontinued", "instock"},
		{true, 3, "no", "outofstock", "instock"},
		{true, 0, "no", "instock", "outofstock"},
		{true, 0, "", "", "outofstock"},
		{true, -2, "notify", "", "onbackorder"},
		{true, 0, "yes", "instock", "onbackorder"},
	} {
		if got := settledStockStatus(c.managed, c.quantity, c.backorders, c.requested); got != c.want {
			t.Errorf("%+v: got %s", c, got)
		}
	}
}

// Every way of making a product or a variant leaves a status the store can show: the one its
// tracked quantity gives it, else the one asked for, else in stock.
func TestCreatedProductsAndVariantsAlwaysCarryAStockStatus(t *testing.T) {
	s, a := catalogFixture(t)
	ctx := t.Context()
	db := s.deps.DB
	status := func(table string, id int64) string {
		t.Helper()
		var got *string
		if err := db.QueryRow(ctx, `SELECT stock_status FROM commerce.`+table+` WHERE id=$1`, id).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got == nil {
			return "NULL"
		}
		return *got
	}
	yes, zero, five := true, 0, 5
	out, notify, variable, empty := "outofstock", "notify", "variable", ""
	for name, c := range map[string]struct {
		in   ProductInput
		want string
	}{
		"nothing about stock":            {ProductInput{}, "instock"},
		"a status asked for":             {ProductInput{StockStatus: &out}, "outofstock"},
		"tracked without a quantity":     {ProductInput{ManageStock: &yes}, "outofstock"},
		"tracked, backorders allowed":    {ProductInput{ManageStock: &yes, Backorders: &notify}, "onbackorder"},
		"tracked with stock":             {ProductInput{StockQuantity: &five}, "instock"},
		"tracked with none":              {ProductInput{StockQuantity: &zero}, "outofstock"},
		"tracked, asked to be in stock":  {ProductInput{ManageStock: &yes, StockStatus: new("instock")}, "outofstock"},
		"a variable product":             {ProductInput{Type: &variable}, "instock"},
		"an import source with no value": {ProductInput{StockStatus: &empty, Backorders: &empty}, "instock"},
	} {
		t.Run(name, func(t *testing.T) {
			c.in.Name = &name
			p, err := s.Create(ctx, a, c.in)
			if err != nil {
				t.Fatal(err)
			}
			if got := status("products", p.ID); got != c.want || p.StockStatus != c.want {
				t.Fatalf("stored %s, returned %s, want %s", got, p.StockStatus, c.want)
			}
		})
	}

	t.Run("variants made with the product", func(t *testing.T) {
		name := "Shirt"
		opts := []ProductOptionInput{{Name: "Size", Values: []ProductOptionValueInput{{Name: "S"}, {Name: "M"}, {Name: "L"}}}}
		rows := []NewVariation{
			{SelectedOptions: []SelectedOptionInput{{Name: "Size", Value: "S"}}, RegularPrice: "12"},
			{SelectedOptions: []SelectedOptionInput{{Name: "Size", Value: "M"}}, RegularPrice: "12", StockQuantity: &five},
			{SelectedOptions: []SelectedOptionInput{{Name: "Size", Value: "L"}}, RegularPrice: "12", StockQuantity: &zero},
		}
		p, err := s.CreateWithVariations(ctx, a, ProductInput{Name: &name, Options: &opts}, rows, "")
		if err != nil || len(p.VariationIDs) != 3 {
			t.Fatal(p, err)
		}
		for i, want := range []string{"instock", "instock", "outofstock"} {
			if got := status("product_variants", p.VariationIDs[i]); got != want {
				t.Errorf("variant %d: %s, want %s", i, got, want)
			}
		}
		if got := status("products", p.ID); got != "instock" {
			t.Errorf("parent: %s", got)
		}
	})

	t.Run("generated variants", func(t *testing.T) {
		name := "Cap"
		opts := []ProductOptionInput{{Name: "Colour", Values: []ProductOptionValueInput{{Name: "Red"}, {Name: "Blue"}}}}
		p, err := s.Create(ctx, a, ProductInput{Name: &name, Type: &variable, Options: &opts})
		if err != nil {
			t.Fatal(err)
		}
		if n, err := s.GenerateVariations(ctx, a, p.ID, "9"); err != nil || n != 2 {
			t.Fatal(n, err)
		}
		var unset int
		if err := db.QueryRow(ctx, `SELECT count(*) FROM commerce.product_variants WHERE product_id=$1 AND stock_status IS DISTINCT FROM 'instock'`, p.ID).Scan(&unset); err != nil || unset != 0 {
			t.Fatal(unset, err)
		}
	})

	t.Run("imported variations", func(t *testing.T) {
		name := "Imported"
		var parent int64
		ids := map[string]int64{}
		err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
			var err error
			if parent, err = ImportProduct(ctx, tx, a.StoreID, 0, ProductInput{Name: &name, Type: &variable, StockStatus: &empty}); err != nil {
				return err
			}
			for key, v := range map[string]HistoricalVariant{
				"no status":         {Status: "publish", SKU: "i-1"},
				"source status":     {Status: "publish", SKU: "i-2", StockStatus: "outofstock"},
				"unknown status":    {Status: "publish", SKU: "i-3", StockStatus: "preorder"},
				"tracked, none":     {Status: "publish", SKU: "i-4", Managed: true, StockStatus: "instock", Quantity: &zero},
				"tracked, no count": {Status: "publish", SKU: "i-5", Managed: true, Backorders: "yes"},
				"tracked, some":     {Status: "publish", SKU: "i-6", Managed: true, StockStatus: "outofstock", Quantity: &five},
			} {
				v.SelectedOptions = []SelectedOptionInput{{Name: "Kind", Value: key}}
				if ids[key], err = ImportVariant(ctx, tx, a.StoreID, parent, 0, v); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if got := status("products", parent); got != "instock" {
			t.Errorf("parent: %s", got)
		}
		for key, want := range map[string]string{"no status": "instock", "source status": "outofstock", "unknown status": "instock",
			"tracked, none": "outofstock", "tracked, no count": "onbackorder", "tracked, some": "instock"} {
			if got := status("product_variants", ids[key]); got != want {
				t.Errorf("%s: %s, want %s", key, got, want)
			}
		}
		// A later import page that names no count keeps the status the held quantity gives.
		err = pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
			_, err := ImportVariant(ctx, tx, a.StoreID, parent, ids["tracked, some"], HistoricalVariant{Status: "publish", SKU: "i-6", Managed: true,
				SelectedOptions: []SelectedOptionInput{{Name: "Kind", Value: "tracked, some"}}})
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		if got := status("product_variants", ids["tracked, some"]); got != "instock" {
			t.Errorf("re-imported: %s", got)
		}
	})

	t.Run("the column refuses anything else", func(t *testing.T) {
		for _, stmt := range []string{
			`INSERT INTO commerce.products(title,slug,status,product_kind,stock_status) VALUES('x','refused-1','draft','simple',NULL)`,
			`INSERT INTO commerce.products(title,slug,status,product_kind,stock_status) VALUES('x','refused-2','draft','simple','')`,
			`UPDATE commerce.product_variants SET stock_status=NULL`,
			`UPDATE commerce.product_variants SET stock_status='preorder'`,
		} {
			if _, err := db.Exec(ctx, stmt); err == nil {
				t.Errorf("accepted: %s", stmt)
			}
		}
	})
}

// Every way of making a product or a variant says whether it tracks stock (O-8): a quantity given means
// it does, nothing said means it does not, and the column takes no NULL.
func TestCreatedProductsAndVariantsAlwaysSayWhetherTheyTrackStock(t *testing.T) {
	s, a := catalogFixture(t)
	ctx := t.Context()
	db := s.deps.DB
	managed := func(table string, id int64) string {
		t.Helper()
		var got *bool
		if err := db.QueryRow(ctx, `SELECT manage_stock FROM commerce.`+table+` WHERE id=$1`, id).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got == nil {
			return "NULL"
		}
		return map[bool]string{true: "true", false: "false"}[*got]
	}
	yes, no, five, variable := true, false, 5, "variable"
	for name, c := range map[string]struct {
		in   ProductInput
		want string
	}{
		"nothing about stock": {ProductInput{}, "false"},
		"a quantity":          {ProductInput{StockQuantity: &five}, "true"},
		"tracked":             {ProductInput{ManageStock: &yes}, "true"},
		"untracked":           {ProductInput{ManageStock: &no}, "false"},
		"a variable product":  {ProductInput{Type: &variable}, "false"},
	} {
		t.Run(name, func(t *testing.T) {
			c.in.Name = &name
			p, err := s.Create(ctx, a, c.in)
			if err != nil {
				t.Fatal(err)
			}
			if got := managed("products", p.ID); got != c.want {
				t.Fatalf("stored %s, want %s", got, c.want)
			}
		})
	}

	t.Run("a variant added on its own", func(t *testing.T) {
		name := "Added"
		opts := []ProductOptionInput{{Name: "Size", Values: []ProductOptionValueInput{{Name: "S"}}}}
		p, err := s.Create(ctx, a, ProductInput{Name: &name, Type: &variable, Options: &opts})
		if err != nil {
			t.Fatal(err)
		}
		v, err := s.CreateNativeVariation(ctx, a, p.ID, NativeVariationInput{RegularPrice: "3", SelectedOptions: []SelectedOptionInput{{Name: "Size", Value: "S"}}})
		if err != nil {
			t.Fatal(err)
		}
		if got := managed("product_variants", v.ID); got != "false" {
			t.Fatalf("stored %s", got)
		}
	})

	t.Run("the column refuses NULL", func(t *testing.T) {
		for _, stmt := range []string{
			`INSERT INTO commerce.products(title,slug,status,product_kind,manage_stock) VALUES('x','refused-ms','draft','simple',NULL)`,
			`UPDATE commerce.product_variants SET manage_stock=NULL`,
		} {
			if _, err := db.Exec(ctx, stmt); err == nil {
				t.Errorf("accepted: %s", stmt)
			}
		}
	})
}
