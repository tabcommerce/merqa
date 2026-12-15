package modules_test

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// bridgePackages are the clients and wire helpers of the archived Woo form: the Bridge and Woo clients, the
// Bridge wire contract, its request signing and its key rotation. A native Admin module reads and writes
// PostgreSQL and imports none of them.
var bridgePackages = []string{
	"tabcommerce.io/api/internal/integrations/bridge",
	"tabcommerce.io/api/internal/integrations/woo",
	"tabcommerce.io/domain/commerce/bridge",
	"tabcommerce.io/domain/bridgerotation",
	"tabcommerce.io/platform/bridgesign",
}

// otherLanes are the paths under internal/modules whose Woo and Bridge imports belong to another lane of the
// unified plan (docs/plan/2026-12-10-unified-plan.md stage 2): Admin orders, the native payment ledger, the
// category removal (products and the collection files of content), the migration pages (imports), the App
// platform removal (apps) and the discount chain (every discount file but platform_validation.go). The
// assembly in services.go is the integration lane's. Every other file under internal/modules is this
// boundary's: it must not import a Bridge or Woo package.
var otherLanes = []string{
	"orders/", "paymentledger/", "products/", "imports/", "apps/",
	"content/collection_publications.go", "content/collection_publications_test.go",
	"content/collection_rules.go", "content/collection_rules_test.go",
	"discounts/",
	"services.go",
}

// nativeDiscountFiles are the discount files this boundary does cover: the save-time validation.
var nativeDiscountFiles = []string{"discounts/platform_validation.go", "discounts/validate_native_test.go"}

func TestAdminModulesImportNoWooOrBridgePackage(t *testing.T) {
	offenders := []string{}
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") {
			return err
		}
		path = filepath.ToSlash(path)
		if !slices.Contains(nativeDiscountFiles, path) && slices.ContainsFunc(otherLanes, func(prefix string) bool { return strings.HasPrefix(path, prefix) }) {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, spec := range file.Imports {
			name, _ := strconv.Unquote(spec.Path.Value)
			if slices.ContainsFunc(bridgePackages, func(pkg string) bool { return name == pkg || strings.HasPrefix(name, pkg+"/") }) {
				offenders = append(offenders, path)
				break
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range offenders {
		t.Errorf("%s imports a Bridge or Woo package", path)
	}
}
