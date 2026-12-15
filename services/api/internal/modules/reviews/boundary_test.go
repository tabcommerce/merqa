package reviews

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// Reviews are part of the store, not an installed app: no review package of any service (tests
// included) imports the Reviews App, the app platform or its extension machinery, no service module
// requires the Reviews App module, and no review query reads an installation, a grant or an
// integration token to decide what a member or buyer may do.
func TestReviewsImportNoAppPlatformPackage(t *testing.T) {
	const root = "../../../../../"
	forbidden := regexp.MustCompile(`^tabcommerce\.io/(reviews-app(/|$)|[a-z]+/internal/modules/(apps|appruntime|integrations)(/|$)|platform/app[a-z]*(/|$)|cli(/|$))`)
	dirs := []string{
		"services/api/internal/modules/reviews", "services/api/internal/http/routes/reviews",
		"services/storefront/internal/modules/reviews", "services/storefront/internal/http/routes/reviews",
		"services/jobs/internal/modules/reviews",
		"packages/go/domain/reviews", "packages/go/platform/reviewtoken",
	}
	files := 0
	for _, dir := range dirs {
		err := filepath.WalkDir(root+dir, func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") {
				return err
			}
			f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
			if err != nil {
				return err
			}
			files++
			for _, spec := range f.Imports {
				if name, _ := strconv.Unquote(spec.Path.Value); forbidden.MatchString(name) {
					t.Errorf("%s imports %s", strings.TrimPrefix(path, root), name)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("%s: %v", dir, err)
		}
	}
	if files < 40 {
		t.Fatalf("only %d review files were read; the package list no longer matches the repository", files)
	}

	for _, module := range []string{"services/api/go.mod", "services/server/go.mod", "services/storefront/go.mod", "services/jobs/go.mod"} {
		b, err := os.ReadFile(root + module)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "reviews-app") || strings.Contains(string(b), "apps/reviews") {
			t.Errorf("%s still requires the Reviews App module", module)
		}
	}

	authority := regexp.MustCompile(`\b(app_installations|app_grants|app_sessions|integration_tokens)\b`)
	queries := 0
	for _, pattern := range []string{"services/*/internal/persistence/postgres/queries/review*.sql", "services/jobs/internal/modules/reviews/offline/*.sql"} {
		paths, err := filepath.Glob(root + pattern)
		if err != nil {
			t.Fatal(err)
		}
		for _, path := range paths {
			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			queries++
			if found := authority.FindString(string(b)); found != "" {
				t.Errorf("%s reads %s", strings.TrimPrefix(path, root), found)
			}
		}
	}
	if queries < 8 {
		t.Fatalf("only %d review query files were read", queries)
	}
}
