package marketpricing

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func ptr(s string) *string { return &s }

func TestParsePriceListCSV(t *testing.T) {
	t.Run("Shopify columns decide fields, blank cells clear", func(t *testing.T) {
		list, err := parsePriceListCSV("\xef\xbb\xbfCatalog Title,SKU,Handle,Option1 Name,Option1 Value,Fixed Price,Compare At,Quantity Break 1,Price Break 1,Quantity Break 2,Price Break 2,Published\r\n" +
			"Wholesale,TEE-S,tee,Size,S,18.00,24.00,10,16.50,50,15.00,TRUE\r\n" +
			"Wholesale,TEE-M,tee,Size,M,,,,,,,TRUE\r\n" +
			",,,,,,,,,,,\r\n")
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(list.Fields, []string{PriceFieldPrice, PriceFieldCompareAt, PriceFieldTiers, PriceFieldPublished}) {
			t.Fatalf("fields %v", list.Fields)
		}
		if len(list.Rows) != 2 {
			t.Fatalf("blank row kept: %d rows", len(list.Rows))
		}
		first, second := list.Rows[0], list.Rows[1]
		if first.Line != 2 || first.SKU != "TEE-S" || first.Catalog != "Wholesale" || *first.Price != "18.00" || *first.CompareAtPrice != "24.00" ||
			!reflect.DeepEqual(first.QuantityPrices, []CatalogQuantityPrice{{10, "16.50"}, {50, "15.00"}}) || len(first.Issues) != 0 {
			t.Fatalf("first row %+v", first)
		}
		if second.Price != nil || second.CompareAtPrice != nil || len(second.QuantityPrices) != 0 || second.QuantityPrices == nil {
			t.Fatalf("blank cells must clear: %+v", second)
		}
		if len(list.Warnings) != 1 || !strings.Contains(list.Warnings[0], "handle") || strings.Contains(list.Warnings[0], "published") {
			t.Fatalf("ignored Shopify columns must be reported, Published is read: %v", list.Warnings)
		}
		if first.Published == nil || !*first.Published || second.Published == nil || !*second.Published {
			t.Fatalf("Published TRUE: %+v %+v", first.Published, second.Published)
		}
	})
	t.Run("Published alone, TRUE and FALSE in any case, blank keeps", func(t *testing.T) {
		list, err := parsePriceListCSV("SKU,Published\nA,false\nB,True\nC,\nD,yes\n")
		if err != nil || !reflect.DeepEqual(list.Fields, []string{PriceFieldPublished}) {
			t.Fatalf("fields %v %v", list.Fields, err)
		}
		r := list.Rows
		if *r[0].Published || !*r[1].Published || r[2].Published != nil || r[3].Published != nil || len(r[3].Issues) != 1 || !strings.Contains(r[3].Issues[0], "TRUE or FALSE") {
			t.Fatalf("rows %+v", r)
		}
	})
	t.Run("exported marker restores guarded cells and keeps absent columns out", func(t *testing.T) {
		list, err := parsePriceListCSV(priceListMarker + ",,,\nID,SKU,Product,Fixed Price\n12,'-007,'=Tee,9\n")
		if err != nil {
			t.Fatal(err)
		}
		row := list.Rows[0]
		if !reflect.DeepEqual(list.Fields, []string{PriceFieldPrice}) || row.Line != 3 || row.ProductID != 12 || row.SKU != "-007" || row.QuantityPrices != nil {
			t.Fatalf("got %+v %+v", list.Fields, row)
		}
		unmarked, err := parsePriceListCSV("id,sku,price\n12,'-007,9\n")
		if err != nil || unmarked.Rows[0].SKU != "'-007" {
			t.Fatalf("an arbitrary upload is never unguarded: %+v %v", unmarked.Rows, err)
		}
	})
	t.Run("aliases and separators", func(t *testing.T) {
		list, err := parsePriceListCSV("variant_sku,compare-at price,quantity_break_3,price_break_3\nA,5,10,4\n")
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(list.Fields, []string{PriceFieldCompareAt, PriceFieldTiers}) || list.Rows[0].SKU != "A" || list.Rows[0].QuantityPrices[0].MinimumQuantity != 10 {
			t.Fatalf("got %+v", list)
		}
	})
	t.Run("cell problems become row issues", func(t *testing.T) {
		list, err := parsePriceListCSV("ID,Quantity Break 1,Price Break 1,Quantity Break 2,Price Break 2\nx,10,,ten,5\n")
		if err != nil {
			t.Fatal(err)
		}
		issues := strings.Join(list.Rows[0].Issues, "|")
		if !strings.Contains(issues, "ID") || !strings.Contains(issues, "Price break 1") || !strings.Contains(issues, "Quantity Break 2") {
			t.Fatalf("issues %q", issues)
		}
	})
	for name, body := range map[string]string{
		"unknown column":        "ID,Fixed Price,Colour\n1,2,red\n",
		"no price column":       "ID,SKU,Product\n1,a,b\n",
		"no identifier":         "Product,Fixed Price\nTee,2\n",
		"duplicate alias":       "ID,Price,Fixed Price\n1,2,3\n",
		"unpaired break column": "ID,Quantity Break 1\n1,10\n",
		"break beyond 20":       "ID,Quantity Break 21,Price Break 21\n1,10,2\n",
		"no rows":               "ID,Fixed Price\n",
		"not UTF-8":             "ID,Fixed Price\n1,\xff\n",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := parsePriceListCSV(body)
			var invalid *PriceListError
			if !errors.As(err, &invalid) {
				t.Fatalf("want a PriceListError, got %v", err)
			}
		})
	}
	t.Run("row limit", func(t *testing.T) {
		_, err := parsePriceListCSV("ID,Fixed Price\n" + strings.Repeat("1,2\n", MaxPriceListRows+1))
		var invalid *PriceListError
		if !errors.As(err, &invalid) {
			t.Fatalf("want a PriceListError, got %v", err)
		}
	})
}

func TestValidatePriceListRows(t *testing.T) {
	all := map[string]bool{PriceFieldPrice: true, PriceFieldCompareAt: true, PriceFieldTiers: true}
	catalog := Catalog{ID: "wholesale", Name: "Wholesale", CurrencyDecimals: 2}
	ok := PriceListRow{ProductID: 1, Price: ptr("18.5"), CompareAtPrice: ptr("0"), QuantityPrices: []CatalogQuantityPrice{{2, "18"}, {10, "18"}, {999, "1.25"}}}
	if issues := validatePriceRow(ok, all, catalog); len(issues) != 0 {
		t.Fatalf("valid row refused: %v", issues)
	}
	if issues := validatePriceRow(PriceListRow{SKU: "A", Catalog: "wholesale"}, all, catalog); len(issues) != 0 {
		t.Fatalf("catalog id and clearing all fields are valid: %v", issues)
	}
	if issues := validatePriceRow(PriceListRow{SKU: strings.Repeat("é", 100)}, all, catalog); len(issues) != 0 {
		t.Fatalf("a 100-character SKU is valid: %v", issues)
	}
	twentyOne := make([]CatalogQuantityPrice, 21)
	for i := range twentyOne {
		twentyOne[i] = CatalogQuantityPrice{i + 2, "1"}
	}
	cases := map[string]struct {
		row    PriceListRow
		decs   int
		expect string
	}{
		"too many decimals":       {PriceListRow{ProductID: 1, Price: ptr("1.234")}, 2, "Fixed price"},
		"whole currency":          {PriceListRow{ProductID: 1, Price: ptr("1.5")}, 0, "whole amount"},
		"currency symbol":         {PriceListRow{ProductID: 1, CompareAtPrice: ptr("$5")}, 2, "Compare-at price"},
		"thousands separator":     {PriceListRow{ProductID: 1, Price: ptr("1,200.00")}, 2, "Fixed price"},
		"negative":                {PriceListRow{ProductID: 1, Price: ptr("-1")}, 2, "Fixed price"},
		"tier quantity below 2":   {PriceListRow{ProductID: 1, QuantityPrices: []CatalogQuantityPrice{{1, "5"}}}, 2, "Price break 1"},
		"tier quantity above 999": {PriceListRow{ProductID: 1, QuantityPrices: []CatalogQuantityPrice{{1000, "5"}}}, 2, "Price break 1"},
		"tier not increasing":     {PriceListRow{ProductID: 1, QuantityPrices: []CatalogQuantityPrice{{10, "5"}, {10, "4"}}}, 2, "more than 10"},
		"tier price rising":       {PriceListRow{ProductID: 1, QuantityPrices: []CatalogQuantityPrice{{10, "5"}, {20, "6"}}}, 2, "not be more than 5"},
		"tier bad amount":         {PriceListRow{ProductID: 1, QuantityPrices: []CatalogQuantityPrice{{10, "5.555"}}}, 2, "Price break 1"},
		"over 20 tiers":           {PriceListRow{ProductID: 1, QuantityPrices: twentyOne}, 2, "at most 20"},
		"no identifier":           {PriceListRow{Price: ptr("1")}, 2, "ID or a SKU"},
		"another catalog":         {PriceListRow{ProductID: 1, Catalog: "Retail", Price: ptr("1")}, 2, "Retail"},
		"SKU beyond lookup bound": {PriceListRow{SKU: strings.Repeat("é", 101), Price: ptr("1")}, 2, "longer than 100"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			catalog.CurrencyDecimals = c.decs
			issues := strings.Join(validatePriceRow(c.row, all, catalog), "|")
			if !strings.Contains(issues, c.expect) {
				t.Fatalf("want an issue mentioning %q, got %q", c.expect, issues)
			}
		})
	}
	t.Run("unlisted fields are not validated", func(t *testing.T) {
		catalog.CurrencyDecimals = 2
		row := PriceListRow{ProductID: 1, Price: ptr("bad"), QuantityPrices: []CatalogQuantityPrice{{1, "x"}}}
		if issues := validatePriceRow(row, map[string]bool{PriceFieldCompareAt: true}, catalog); len(issues) != 0 {
			t.Fatalf("got %v", issues)
		}
	})
	t.Run("canonical amounts", func(t *testing.T) {
		for in, want := range map[string]string{"18": "18.00", "18.5": "18.50", "007.10": "7.10", "0": "0.00"} {
			if got, ok := canonicalAmount(in, 2); !ok || got != want {
				t.Errorf("%s: %s %v", in, got, ok)
			}
		}
		if got, ok := canonicalAmount("12", 0); !ok || got != "12" {
			t.Errorf("whole: %s", got)
		}
	})
	t.Run("list shape", func(t *testing.T) {
		for name, list := range map[string]PriceList{
			"no fields":      {Rows: []PriceListRow{{ProductID: 1}}},
			"unknown field":  {Fields: []string{"cost"}, Rows: []PriceListRow{{ProductID: 1}}},
			"repeated field": {Fields: []string{"price", "price"}, Rows: []PriceListRow{{ProductID: 1}}},
			"no rows":        {Fields: []string{"price"}},
		} {
			var invalid *PriceListError
			if err := checkPriceListShape(list); !errors.As(err, &invalid) {
				t.Errorf("%s: %v", name, err)
			}
		}
	})
}
