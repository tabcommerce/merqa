package forms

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

func TestFormsImportNoAppPackages(t *testing.T) {
	const root = "../../../../../"
	forbidden := regexp.MustCompile(`^tabcommerce\.io/(forms-app(/|$)|[a-z]+/internal/modules/(apps|appruntime|integrations)(/|$)|platform/app[a-z]*(/|$)|cli(/|$))`)
	dirs := []string{
		"services/api/internal/modules/forms", "services/api/internal/http/routes/forms",
		"services/storefront/internal/modules/forms", "services/storefront/internal/http/routes/forms",
		"services/jobs/internal/modules/formmail",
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
	if files == 0 {
		t.Fatal("no form files scanned")
	}
}
