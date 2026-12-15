package integrations

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Integrations outlive the app platform: this module and the Jobs module that sends their webhooks
// import none of its packages, so deleting the platform leaves both compiling.
func TestIntegrationsImportNoAppPlatformPackage(t *testing.T) {
	for _, dir := range []string{".", "../../http/routes/integrations", "../../../../jobs/internal/modules/appdelivery"} {
		files, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil || len(files) == 0 {
			t.Fatalf("%s: no Go files (%v)", dir, err)
		}
		for _, file := range files {
			parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.ImportsOnly)
			if err != nil {
				t.Fatal(err)
			}
			for _, spec := range parsed.Imports {
				path, _ := strconv.Unquote(spec.Path.Value)
				if appPlatform(path) {
					t.Errorf("%s imports the app platform package %s", file, path)
				}
			}
		}
	}
	for path, want := range map[string]bool{
		"tabcommerce.io/platform/appevents": true, "tabcommerce.io/platform/appmanifest": true, "tabcommerce.io/platform/app": true,
		"tabcommerce.io/api/internal/modules/apps": true, "tabcommerce.io/jobs/internal/modules/apps": true, "tabcommerce.io/api/internal/modules/apps/catalog": true,
		"tabcommerce.io/platform/sealedbox": false, "tabcommerce.io/platform/publichttp": false, "tabcommerce.io/api/internal/modules/audit": false,
		"tabcommerce.io/jobs/internal/modules/appdelivery": false,
	} {
		if appPlatform(path) != want {
			t.Errorf("appPlatform(%q) = %v", path, !want)
		}
	}
	// The files exist where the walk looks: a moved module must move this test with it.
	if _, err := os.Stat("../../../../jobs/internal/modules/appdelivery/deliver.go"); err != nil {
		t.Fatal(err)
	}
}

// appPlatform says whether an import path is a package of the app platform: packages/go/platform/app*
// and the apps modules of the services.
func appPlatform(path string) bool {
	if rest, ok := strings.CutPrefix(path, "tabcommerce.io/platform/"); ok {
		return strings.HasPrefix(rest, "app")
	}
	for _, module := range []string{"tabcommerce.io/api/internal/modules/apps", "tabcommerce.io/jobs/internal/modules/apps", "tabcommerce.io/storefront/internal/modules/apps"} {
		if path == module || strings.HasPrefix(path, module+"/") {
			return true
		}
	}
	return false
}
