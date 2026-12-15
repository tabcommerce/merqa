package woocompat_test

import (
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
)

func TestWooCompatUsesServicesOnly(t *testing.T) {
	for _, dir := range []string{".", "../../http/routes/woocompat"} {
		paths, err := filepath.Glob(dir + "/*.go")
		if err != nil || len(paths) == 0 {
			t.Fatal(dir, err)
		}
		for _, p := range paths {
			f, err := parser.ParseFile(token.NewFileSet(), p, nil, parser.ImportsOnly)
			if err != nil {
				t.Fatal(err)
			}
			for _, i := range f.Imports {
				if strings.Contains(i.Path.Value, "persistence/postgres") {
					t.Error(p, i.Path.Value)
				}
			}
		}
	}
}
