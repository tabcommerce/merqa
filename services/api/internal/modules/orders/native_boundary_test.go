package orders

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The orders module and its routes work the store's own tables: nothing in them may reach WordPress,
// WooCommerce or the Bridge. Tests are held to the same rule, so no fake of them can come back.
func TestOrdersImportNoWooOrBridgePackage(t *testing.T) {
	forbidden := []string{"/integrations/woo", "/integrations/bridge", "/http/wooerr", "domain/commerce/bridge", "platform/bridgesign"}
	check := func(path string) {
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, spec := range file.Imports {
			for _, bad := range forbidden {
				if strings.Contains(spec.Path.Value, bad) {
					t.Errorf("%s imports %s", path, spec.Path.Value)
				}
			}
		}
		// A call through a Woo or Bridge client would name it.
		source, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, call := range []string{"deps.Woo", "woo.Request", "woo.Error", "bridge.Client", "bridge.With", "wooerr."} {
			if strings.Contains(string(source), call) {
				t.Errorf("%s uses %s", path, call)
			}
		}
	}
	for _, dir := range []string{".", "../../http/routes/orders"} {
		files, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil || len(files) == 0 {
			t.Fatalf("%s: %d files, %v", dir, len(files), err)
		}
		for _, path := range files {
			if filepath.Base(path) != "native_boundary_test.go" {
				check(path)
			}
		}
	}
	// The public API's order and shipment routes share a package with routes other lanes still migrate.
	for _, name := range []string{"orders.go", "shipments_test.go"} {
		check(filepath.Join("../../http/routes/publicapi", name))
	}
}
