package pricing

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func hasRetiredField(name string, src []byte) (bool, error) {
	f, err := parser.ParseFile(token.NewFileSet(), name, src, 0)
	if err != nil {
		return false, err
	}
	found := false
	ast.Inspect(f, func(n ast.Node) bool {
		field, ok := n.(*ast.Field)
		if !ok {
			return true
		}
		for _, id := range field.Names {
			if strings.Contains(id.Name, "Categories") || id.Name == "Coupons" || id.Name == "CouponNet" || id.Name == "CouponTax" {
				found = true
			}
		}
		if field.Tag != nil {
			for _, tag := range []string{"product_categories", "coupon_amount", "discount_type", "individual_use"} {
				if strings.Contains(field.Tag.Value, tag) {
					found = true
				}
			}
		}
		return !found
	})
	return found, nil
}
func TestPricingHasNoCategoryOrWooCouponFields(t *testing.T) {
	for _, src := range []string{"package fixture;type Row struct{Categories []int64}", "package fixture;type Row struct{Amount string `json:\"coupon_amount\"`}"} {
		if found, err := hasRetiredField("fixture", []byte(src)); err != nil || !found {
			t.Fatalf("negative fixture accepted: %v", err)
		}
	}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if found, err := hasRetiredField(name, b); err != nil || found {
			t.Errorf("%s contains retired fields or failed to parse: %v", name, err)
		}
	}
}
