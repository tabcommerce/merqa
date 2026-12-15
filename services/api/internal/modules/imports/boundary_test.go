package imports

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
)

// The stage adapters call native module writers. The page controller may issue only
// import session/receipt queries and the single cache invalidation on completion.
func TestWriterUsesNativeModuleServicesOnly(t *testing.T) {
	paths, _ := filepath.Glob("stages/*.go")
	batch, _ := filepath.Glob("write*.go")
	paths = append(paths, batch...)
	allowed := map[string]bool{"LockImportSessionPage": true, "FindImportedObject": true, "SaveImportedObject": true, "InvalidateVerificationPages": true, "SuppressImportPagePurge": true, "EnableImportCompletionPurge": true}
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range f.Imports {
			if strings.HasPrefix(path, "stages/") && strings.Contains(imp.Path.Value, "persistence/postgres") {
				t.Errorf("%s imports the database layer", path)
			}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if sel.Sel.Name == "Exec" || sel.Sel.Name == "Query" || sel.Sel.Name == "QueryRow" {
				t.Errorf("%s issues SQL directly", path)
			}
			if id, ok := sel.X.(*ast.Ident); ok && id.Name == "q" && !allowed[sel.Sel.Name] {
				t.Errorf("%s calls %s", path, sel.Sel.Name)
			}
			return true
		})
	}
}
