package products

import (
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestCSVPreviewPreservesExplicitFieldsAndRejectsUnsafeInput(t *testing.T) {
	preview, err := PreviewCSV("id,name,sale_price\n12,Updated,\n,New product,\n")
	if err != nil || !preview.Valid || len(preview.Rows) != 2 {
		t.Fatalf("%+v %v", preview, err)
	}
	first := preview.Rows[0]
	if first.ID != 12 || first.Product.Name == nil || *first.Product.Name != "Updated" || first.Product.SalePrice == nil || *first.Product.SalePrice != "" || first.Product.RegularPrice != nil {
		t.Fatalf("patch=%+v", first)
	}
	if preview.Rows[1].Product.Status == nil || *preview.Rows[1].Product.Status != "draft" {
		t.Fatal("creates must default to draft")
	}
	for _, input := range []string{"id,stock_quantity\n12,4", "id,regular_price\n12,-1", "id,name\n12,A\n12,B", "id,name\n,", "id,featured\n12,yes", "id,status\n12,trash", "id,slug\n12,Bad slug", "id,regular_price\n12,1.1234567", "id,seo_title\n12," + strings.Repeat("A", 201)} {
		p, e := PreviewCSV(input)
		if e == nil && p.Valid {
			t.Fatalf("accepted %q", input)
		}
	}
}
func TestCSVExportRoundTripsSpreadsheetEscaping(t *testing.T) {
	input := []Product{{ID: 12, Name: "=SUM(A1)", SKU: "'literal", Status: "draft", CatalogVisibility: "visible", TaxStatus: "taxable"}}
	text, err := ExportCSV(input)
	if err != nil || !strings.Contains(text, "'=SUM(A1)") {
		t.Fatalf("%q %v", text, err)
	}
	p, err := PreviewCSV(text)
	if err != nil || !p.Valid || *p.Rows[0].Product.Name != input[0].Name || *p.Rows[0].Product.SKU != input[0].SKU {
		t.Fatalf("%+v %v", p, err)
	}
	p, err = PreviewCSV("id,name\n12,'=literal")
	if err != nil || *p.Rows[0].Product.Name != "'=literal" {
		t.Fatal("external CSV apostrophe changed")
	}
}
func TestCSVApplyUsesStableBatchIdentity(t *testing.T) {
	s, a := catalogFixture(t)
	key := uuid.NewString()
	text := "name,sku\nMug,one\nSecond,one"
	out, e := s.ApplyCSV(t.Context(), a, key, text)
	if e != nil || len(out) != 2 || out[0].Status != "saved" || out[1].Status != "failed" {
		t.Fatal(out, e)
	}
	replay, e := s.ApplyCSV(t.Context(), a, key, text)
	if e != nil || replay[0] != out[0] || replay[1] != out[1] {
		t.Fatal(replay, e)
	}
	if _, err := s.ApplyCSV(t.Context(), a, key, "name\nOther"); err == nil {
		t.Fatal("changed key reuse accepted")
	}
}
func TestCSVOrganizationPublicationRoundTrip(t *testing.T) {
	input := Product{ID: 12, Name: "Archived shirt", Publication: ProductPublication{Status: "archived", OnlineStore: true}, Vendor: "Northwind", ProductType: "Shirts", TaxStatus: "taxable"}
	text, err := ExportCSV([]Product{input})
	if err != nil || !strings.HasPrefix(text, "#merqa-products-v2\n") {
		t.Fatalf("%q %v", text, err)
	}
	p, err := PreviewCSV(text)
	if err != nil || !p.Valid {
		t.Fatalf("%+v %v", p, err)
	}
	got := p.Rows[0].Product
	if got.Publication == nil || *got.Publication != input.Publication || got.Status != nil || got.Vendor == nil || *got.Vendor != input.Vendor || got.ProductType == nil || *got.ProductType != input.ProductType {
		t.Fatalf("%+v", got)
	}
	for _, invalid := range []string{"status\nactive", "online_store\ntrue", "status,online_store\npublish,true", "status,online_store,catalog_visibility\nactive,true,hidden", "category\naa", "vendor\n" + strings.Repeat("a", 201)} {
		result, e := PreviewCSV("#merqa-products-v2\nid," + strings.Replace(invalid, "\n", "\n12,", 1))
		if e == nil && result.Valid {
			t.Fatalf("accepted %q", invalid)
		}
	}
	p, err = PreviewCSV("#merqa-products-v2\nid,vendor,product_type\n12,,Shirts")
	if err != nil || !p.Valid || p.Rows[0].Product.Publication != nil || *p.Rows[0].Product.Vendor != "" || *p.Rows[0].Product.ProductType != "Shirts" {
		t.Fatalf("%+v %v", p, err)
	}
	p, err = PreviewCSV("#merqa-products-v1\nid,status,catalog_visibility,featured\n12,private,hidden,true")
	if err != nil || !p.Valid || p.Rows[0].Product.Publication != nil || *p.Rows[0].Product.Status != "private" {
		t.Fatalf("legacy %+v %v", p, err)
	}
}
