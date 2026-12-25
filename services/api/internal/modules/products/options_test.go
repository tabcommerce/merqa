package products

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"tabcommerce.io/domain/storefront/discovery"
	"testing"

	"tabcommerce.io/api/internal/adminerr"
)

func TestCustomizationMetadataPartialUpdate(t *testing.T) {
	s, a := catalogFixture(t)
	name := "Cup"
	fields := []ProductCustomizationField{{Key: "name", Label: "Name", Type: "text", Required: true, MaxLength: 40}}
	p, err := s.Create(t.Context(), a, ProductInput{Name: &name, CustomizationFields: &fields})
	if err != nil || len(p.CustomizationFields) != 1 || p.CustomizationFields[0] != fields[0] {
		t.Fatal(p, err)
	}
	fields = []ProductCustomizationField{}
	p, err = s.Update(t.Context(), a, p.ID, ProductInput{CustomizationFields: &fields})
	if err != nil || len(p.CustomizationFields) != 0 || p.Name != name {
		t.Fatal(p, err)
	}
}

func TestOptionIdentity(t *testing.T) {
	s, a := catalogFixture(t)
	ctx := t.Context()
	name := "Tee"
	opts := []ProductOptionInput{{Name: "Color", Values: []ProductOptionValueInput{{Name: "Red"}, {Name: "Blue"}}}}
	in := ProductInput{Name: &name, Options: &opts}
	rows := []NewVariation{{SelectedOptions: []SelectedOptionInput{{Name: "color", Value: "RED"}}, RegularPrice: "12"}}
	p, err := s.CreateWithVariations(ctx, a, in, rows, "tee-option-create")
	if err != nil || len(p.Options) != 1 {
		t.Fatal(p, err)
	}
	replay, err := s.CreateWithVariations(ctx, a, in, rows, "tee-option-create")
	if err != nil || replay.ID != p.ID {
		t.Fatal(replay, err)
	}
	o := p.Options[0]
	if !o.Values[0].HasVariants || o.Values[1].HasVariants {
		t.Fatal(o)
	}
	_, err = s.deps.DB.Exec(ctx, `INSERT INTO commerce.translation_fields(source_id,object_type,object_id,market_id,locale,field,value,source_digest,revision)
 SELECT $1,k,i,'','de','name','Label',repeat('0',64),gen_random_uuid() FROM (VALUES ('product_option',$2::bigint),('product_option_value',$3::bigint)) t(k,i)`, a.StoreID, o.ID, o.Values[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	opts[0].ID = o.ID
	opts[0].Name = "Colour"
	opts[0].Values = []ProductOptionValueInput{{ID: o.Values[1].ID, Name: "Red"}, {ID: o.Values[0].ID, Name: "Blue"}}
	update := func(v []ProductOptionInput) error {
		_, err := s.Update(ctx, a, p.ID, ProductInput{Options: &v})
		return err
	}
	if err = update(opts); err != nil {
		t.Fatal(err)
	}
	var count int
	if err = s.deps.DB.QueryRow(ctx, `SELECT count(*) FROM commerce.translation_fields WHERE object_type IN ('product_option','product_option_value') AND value='Label'`).Scan(&count); err != nil || count != 2 {
		t.Fatal(count, err)
	}
	vs, err := s.Variations(ctx, a.StoreID, p.ID)
	if err != nil || len(vs) != 1 || len(vs[0].SelectedOptions) != 1 || vs[0].SelectedOptions[0] != (SelectedOption{o.ID, "Colour", o.Values[0].ID, "Blue"}) {
		t.Fatal(vs, err)
	}
	opts[0].Values = opts[0].Values[:1]
	for _, v := range [][]ProductOptionInput{opts, {}, make([]ProductOptionInput, 4), {{ID: o.ID, Name: "Colour", Values: []ProductOptionValueInput{{ID: 999999, Name: "Blue"}}}}} {
		if e, ok := update(v).(*adminerr.Error); !ok || e.Status != 422 {
			t.Fatal("expected 422", v, e)
		}
	}
	for _, want := range []int{1, 0} {
		if n, e := s.GenerateVariations(ctx, a, p.ID, "12"); e != nil || n != want {
			t.Fatal(n, e)
		}
	}
}

func TestGenerateOptionLimits(t *testing.T) {
	s, a := catalogFixture(t)
	ctx := t.Context()
	axis := func(name string, n int) ProductOptionInput {
		o := ProductOptionInput{Name: name}
		for i := range n {
			o.Values = append(o.Values, ProductOptionValueInput{Name: strconv.Itoa(i)})
		}
		return o
	}
	kind := "variable"
	create := func(name string, opts ...ProductOptionInput) (Product, error) {
		return s.Create(ctx, a, ProductInput{Name: &name, Type: &kind, Options: &opts})
	}
	if _, err := create("Too many values", axis("A", 101)); err == nil {
		t.Fatal("101 values accepted")
	}
	if _, err := create("Too many options", axis("A", 1), axis("B", 1), axis("C", 1), axis("D", 1)); err == nil {
		t.Fatal("fourth option accepted")
	}
	over, err := create("Oversize", axis("A", 32), axis("B", 65))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.GenerateVariations(ctx, a, over.ID, "12"); err == nil {
		t.Fatal("oversized generation")
	}
	if rows, err := s.Variations(ctx, a.StoreID, over.ID); err != nil || len(rows) != 0 {
		t.Fatal(len(rows), err)
	}
	p, err := create("Exact", axis("A", 32), axis("B", 32), axis("C", 2))
	if err != nil {
		t.Fatal(err)
	}
	selectOption := func(i int) SelectedOptionInput { return SelectedOptionInput{ValueID: p.Options[i].Values[0].ID} }
	in := NativeVariationInput{SelectedOptions: []SelectedOptionInput{selectOption(2), selectOption(1), {ValueID: over.Options[0].Values[0].ID}}}
	if _, err = s.CreateNativeVariation(ctx, a, p.ID, in); err == nil {
		t.Fatal("foreign value accepted")
	}
	in.SelectedOptions[2] = selectOption(0)
	if _, err = s.CreateNativeVariation(ctx, a, p.ID, in); err != nil {
		t.Fatal(err)
	}
	if n, err := s.GenerateVariations(ctx, a, p.ID, "12"); err != nil || n != 2047 {
		t.Fatal(n, err)
	}
	if n, err := s.GenerateVariations(ctx, a, p.ID, "12"); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}

func TestReplaceUnusedValueAndChangeSelection(t *testing.T) {
	s, a := catalogFixture(t)
	ctx := t.Context()
	name := "Coat"
	opts := []ProductOptionInput{{Name: "Color", Values: []ProductOptionValueInput{{Name: "Red"}, {Name: "Blue"}}}}
	p, err := s.CreateWithVariations(ctx, a, ProductInput{Name: &name, Options: &opts}, []NewVariation{{SelectedOptions: []SelectedOptionInput{{Name: "Color", Value: "Blue"}}}}, "")
	if err != nil {
		t.Fatal(err)
	}
	o := p.Options[0]
	opts[0].ID = o.ID
	opts[0].Values[1].ID = o.Values[1].ID
	p, err = s.Update(ctx, a, p.ID, ProductInput{Options: &opts})
	if err != nil || p.Options[0].Values[0].ID == o.Values[0].ID {
		t.Fatal(p, err)
	}
	sel := []SelectedOptionInput{{ValueID: p.Options[0].Values[0].ID}}
	saved, err := s.UpdateVariations(ctx, a, p.ID, []VariationInput{{ID: p.VariationIDs[0], SelectedOptions: &sel}})
	if err != nil || len(saved) != 1 || saved[0].SelectedOptions[0].Value != "Red" {
		t.Fatal(saved, err)
	}
	opts[0].Values = []ProductOptionValueInput{{ID: sel[0].ValueID, Name: "Red"}}
	p, err = s.Update(ctx, a, p.ID, ProductInput{Options: &opts})
	if err != nil || len(p.Options[0].Values) != 1 || !p.Options[0].Values[0].HasVariants {
		t.Fatal(p, err)
	}
}

func TestAddOptionsToExistingVariants(t *testing.T) {
	for _, added := range []int{1, 2} {
		t.Run(strconv.Itoa(added), func(t *testing.T) {
			s, a := catalogFixture(t)
			ctx := t.Context()
			name := "Tee"
			colors := []ProductOptionInput{{Name: "Color", Values: []ProductOptionValueInput{{Name: "Blue"}, {Name: "Red"}}}}
			blueQty, redQty := 7, 11
			variants := []NewVariation{
				{SKU: "blue", RegularPrice: "15", SalePrice: "12", StockQuantity: &blueQty, SelectedOptions: []SelectedOptionInput{{Name: "Color", Value: "Blue"}}},
				{SKU: "red", RegularPrice: "17", StockQuantity: &redQty, SelectedOptions: []SelectedOptionInput{{Name: "Color", Value: "Red"}}},
			}
			p, err := s.CreateWithVariations(ctx, a, ProductInput{Name: &name, Options: &colors}, variants, "")
			if err != nil {
				t.Fatal(err)
			}
			before, err := s.Variations(ctx, a.StoreID, p.ID)
			if err != nil || len(before) != 2 {
				t.Fatal(before, err)
			}
			old := p.Options[0]
			colors[0].ID = old.ID
			for i, v := range old.Values {
				colors[0].Values[i].ID = v.ID
			}
			// Insert before a retained option and use a non-alphabetical first value.
			opts := []ProductOptionInput{
				{Name: "Size", Values: []ProductOptionValueInput{{Name: "Small"}, {Name: "Large"}}},
				colors[0],
				{Name: "Fit", Values: []ProductOptionValueInput{{Name: "Wide"}, {Name: "Narrow"}}},
			}[:added+1]
			p, err = s.Update(ctx, a, p.ID, ProductInput{Options: &opts})
			if err != nil {
				t.Fatal(err)
			}
			if len(p.Options) != len(opts) || len(p.VariationIDs) != len(before) {
				t.Fatal(p)
			}
			for i, o := range p.Options {
				if i != 1 && (!o.Values[0].HasVariants || o.Values[1].HasVariants) {
					t.Fatal(o)
				}
			}
			// A separate read after Update returns exercises the deferred constraints at commit.
			check := func(want int) {
				t.Helper()
				after, err := s.Variations(ctx, a.StoreID, p.ID)
				if err != nil || len(after) != want {
					t.Fatal(after, err)
				}
				seen := map[combination]bool{}
				saved := map[int64]Variation{}
				for _, v := range after {
					k := selectionKey(v)
					if seen[k] || len(v.SelectedOptions) != len(opts) {
						t.Fatal("duplicate or incomplete", v)
					}
					seen[k] = true
					saved[v.ID] = v
				}
				for _, v := range before {
					got, ok := saved[v.ID]
					if !ok || got.SKU != v.SKU || got.RegularPrice != v.RegularPrice || got.SalePrice != v.SalePrice || got.StockQuantity == nil || v.StockQuantity == nil || *got.StockQuantity != *v.StockQuantity || got.SelectedOptions[1] != v.SelectedOptions[0] {
						t.Fatal(v, got)
					}
					for i, o := range p.Options {
						if i != 1 && got.SelectedOptions[i].ValueID != o.Values[0].ID {
							t.Fatal("not first value", got)
						}
					}
				}
			}
			check(2)
			total := 2 << added
			for _, want := range []int{total - 2, 0} {
				if n, err := s.GenerateVariations(ctx, a, p.ID, "19"); err != nil || n != want {
					t.Fatal(n, want, err)
				}
				check(total)
			}
		})
	}
}

func TestBatchSwapSelectedOptions(t *testing.T) {
	s, a := catalogFixture(t)
	ctx := t.Context()
	name, kind := "Socks", "variable"
	options := []ProductOptionInput{
		{Name: "Size", Position: 2, Values: []ProductOptionValueInput{{Name: "Large"}, {Name: "Small"}}},
		{Name: "Color", Position: 1, Values: []ProductOptionValueInput{{Name: "Green"}}},
	}
	p, err := s.Create(ctx, a, ProductInput{Name: &name, Type: &kind, Options: &options})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := s.GenerateVariations(ctx, a, p.ID, "10"); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	rows, err := s.Variations(ctx, a.StoreID, p.ID)
	if err != nil || len(rows) != 2 || rows[0].SelectedOptions[0].Value != "Green" {
		t.Fatal(rows, err)
	}
	var changes []VariationInput
	want := map[int64]combination{}
	for i, row := range rows {
		target := selectionKey(rows[1-i])
		sel := target.inputs(2)
		changes = append(changes, VariationInput{ID: row.ID, SelectedOptions: &sel})
		want[row.ID] = target
	}
	saved, err := s.UpdateVariations(ctx, a, p.ID, changes)
	if err != nil || len(saved) != 2 {
		t.Fatal(saved, err)
	}
	for _, row := range saved {
		if selectionKey(row) != want[row.ID] {
			t.Fatalf("wrong selection for %d", row.ID)
		}
	}
}

func TestOptionMetaobjectIdentity(t *testing.T) {
	s, a := catalogFixture(t)
	ctx := t.Context()
	var entry string
	err := s.deps.DB.QueryRow(ctx, `WITH d AS (
 INSERT INTO commerce.metaobject_definitions(type,name,cursor_revision) VALUES ('color','Color',gen_random_uuid()) RETURNING id
 ) INSERT INTO commerce.metaobject_entries(definition_id,handle,status)
 SELECT id,'navy','active' FROM d RETURNING id::text`).Scan(&entry)
	if err != nil {
		t.Fatal(err)
	}
	name := "Shirt"
	opts := []ProductOptionInput{{Name: "Color", Values: []ProductOptionValueInput{{Name: "Navy", MetaobjectID: &entry}}}}
	p, err := s.CreateWithVariations(ctx, a, ProductInput{Name: &name, Options: &opts}, []NewVariation{{SelectedOptions: []SelectedOptionInput{{Name: "Color", Value: "Navy"}}, RegularPrice: "20"}}, "create-linked-option")
	if err != nil || p.Options[0].Values[0].MetaobjectID != entry {
		t.Fatal(p, err)
	}
	value := p.Options[0].Values[0]
	opts[0].ID = p.Options[0].ID
	opts[0].Values[0] = ProductOptionValueInput{ID: value.ID, Name: "Midnight"}
	update := func(id *string) (Product, error) {
		opts[0].Values[0].MetaobjectID = id
		return s.Update(ctx, a, p.ID, ProductInput{Options: &opts})
	}
	if saved, err := update(nil); err != nil || saved.Options[0].Values[0].MetaobjectID != entry || !saved.Options[0].Values[0].HasVariants {
		t.Fatal(saved, err)
	}
	for _, bad := range []string{"9223372036854775807", "9223372036854775808", "-1"} {
		if _, err := update(&bad); err == nil {
			t.Fatal("accepted invalid entry", bad)
		}
	}
	clear := ""
	if saved, err := update(&clear); err != nil || saved.Options[0].Values[0].MetaobjectID != "" {
		t.Fatal(saved, err)
	}
	if _, err := s.deps.DB.Exec(ctx, `UPDATE commerce.metaobject_entries SET status='draft' WHERE handle='navy'`); err != nil {
		t.Fatal(err)
	}
	if _, err := update(&entry); err == nil {
		t.Fatal("linked draft")
	}
}

func TestBuiltInOptionColors(t *testing.T) {
	s, a := catalogFixture(t)
	ctx := t.Context()
	category, name := "clothing", "Linen shirt"
	opts := []ProductOptionInput{{Name: "颜色", Values: []ProductOptionValueInput{{Name: "深蓝色", StandardColor: "navy"}, {Name: "White", StandardColor: "white"}}}}
	create := func() (Product, error) {
		return s.Create(ctx, a, ProductInput{Name: &name, Category: &category, Options: &opts})
	}
	p, err := create()
	if err != nil || p.Category != category || p.Options[0].Values[0].MetaobjectID == "" {
		t.Fatal(p, err)
	}
	again, err := create()
	if err != nil || again.Options[0].Values[0].MetaobjectID != p.Options[0].Values[0].MetaobjectID {
		t.Fatal(again, err)
	}
	var count int
	if err := s.deps.DB.QueryRow(ctx, `SELECT count(*) FROM commerce.metaobject_entries WHERE status='active' AND values_json->>'hex' LIKE '#%'`).Scan(&count); err != nil || count != 2 {
		t.Fatal(count, err)
	}
	opts[0].Values[0].StandardColor = "unknown"
	if _, err := create(); err == nil {
		t.Fatal("unknown standard color accepted")
	}
}

func TestCustomColorSwatch(t *testing.T) {
	s, a := catalogFixture(t)
	ctx := t.Context()
	var media int64
	if err := s.deps.DB.QueryRow(ctx, `INSERT INTO commerce.media_files(mime_type,url) VALUES('image/png','/media/mix.png') RETURNING id`).Scan(&media); err != nil {
		t.Fatal(err)
	}
	var value ProductOptionValueInput
	if err := json.Unmarshal([]byte(fmt.Sprintf(`{"name":"Sea glass","swatch_hex":"#125f73","swatch_image_id":%d}`, media)), &value); err != nil {
		t.Fatal(err)
	}
	opts := []ProductOptionInput{{Name: "Color", Values: []ProductOptionValueInput{value}}}
	name := "Glass"
	create := func() Product {
		p, err := s.Create(ctx, a, ProductInput{Name: &name, Options: &opts})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	p := create()
	link := p.Options[0].Values[0].MetaobjectID
	if link == "" || create().Options[0].Values[0].MetaobjectID != link {
		t.Fatal("missing reusable color entry")
	}
	rows, err := discovery.New(s.deps.DB).ProductOptions(ctx, []int64{p.ID})
	raw, _ := json.Marshal(rows)
	if err != nil || !strings.Contains(string(raw), "/media/mix.png") || !strings.Contains(string(raw), "#125F73") {
		t.Fatalf("swatch: %s %v", raw, err)
	}
}
