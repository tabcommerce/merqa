// Command rewrite is the S0a trial of moving tests from a store per test to a
// database per test.
//
//	go run ./pgtest/s0a/rewrite [-write] <dir>...
//
// Without -write it only reports. For every _test.go file under the
// directories it applies the renames that need no judgement:
//
//	pgtest.Pool(t)          -> pgtest.DB(t)        the test's own database
//	pgtest.IsolatedPool(t)  -> pgtest.FreshDB(t)   a further database of its own
//	pgtest.PristinePool(t)  -> pgtest.FreshDB(t)
//	pgtest.DSN()            -> pgtest.DSNFor(t)    where a *testing.T named t is in scope
//
// and counts what is left for a person: see the residue columns in report().
package main

import (
	"bytes"
	"flag"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type counts struct {
	files, changedFiles int
	// mechanical hits
	pool, isolated, pristine, dsn int
	// residue
	store          int // pgtest.Store calls: the id feeds signatures and SQL that S1-S4 change
	multiStore     int // test functions creating two or more stores: cross-store proofs to delete or redesign
	sqlStoreID     int // SQL string literals in tests that name store_id
	storeCleanup   int // t.Cleanup bodies whose SQL names store_id: dead once the database is dropped
	searchPath     int // reads of a pool's search_path: IsolatedPool's schema slots, gone with clones
	dsnNoT         int // pgtest.DSN() with no t in scope
	testMain       int // TestMain: process-wide fixtures a per-test database does not see
	packagePoolVar int // package-level variables holding a pool or store
}

func (c *counts) add(o counts) {
	c.files += o.files
	c.changedFiles += o.changedFiles
	c.pool += o.pool
	c.isolated += o.isolated
	c.pristine += o.pristine
	c.dsn += o.dsn
	c.store += o.store
	c.multiStore += o.multiStore
	c.sqlStoreID += o.sqlStoreID
	c.storeCleanup += o.storeCleanup
	c.searchPath += o.searchPath
	c.dsnNoT += o.dsnNoT
	c.testMain += o.testMain
	c.packagePoolVar += o.packagePoolVar
}

func (c counts) mechanical() int { return c.pool + c.isolated + c.pristine + c.dsn }
func (c counts) residue() int {
	return c.store + c.sqlStoreID + c.searchPath + c.dsnNoT + c.testMain + c.packagePoolVar
}

func main() {
	write := flag.Bool("write", false, "rewrite the files in place")
	perPackage := flag.Bool("packages", false, "print one line per package")
	flag.Parse()
	byPackage := map[string]*counts{}
	var total counts
	for _, root := range flag.Args() {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() && (d.Name() == "node_modules" || d.Name() == ".git" || d.Name() == "tmp") {
				return filepath.SkipDir
			}
			// pgtest's own tests exercise both worlds on purpose.
			if d.IsDir() || !strings.HasSuffix(path, "_test.go") || strings.Contains(filepath.ToSlash(path), "platform/pgtest/") {
				return nil
			}
			c, err := rewriteFile(path, *write)
			if err != nil {
				return fmt.Errorf("%s: %w", path, err)
			}
			if c.mechanical()+c.residue()+c.storeCleanup == 0 {
				return nil
			}
			c.files = 1
			dir := filepath.Dir(path)
			if byPackage[dir] == nil {
				byPackage[dir] = &counts{}
			}
			byPackage[dir].add(c)
			total.add(c)
			return nil
		})
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
	if *perPackage {
		dirs := make([]string, 0, len(byPackage))
		for dir := range byPackage {
			dirs = append(dirs, dir)
		}
		sort.Strings(dirs)
		fmt.Println("package\tfiles\tmechanical\tStore\tmultiStore\tsqlStoreID\tstoreCleanup\tsearchPath\tDSN-no-t\tTestMain\tpkgVar")
		for _, dir := range dirs {
			c := byPackage[dir]
			fmt.Printf("%s\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%d\n", dir, c.files, c.mechanical(), c.store, c.multiStore, c.sqlStoreID, c.storeCleanup, c.searchPath, c.dsnNoT, c.testMain, c.packagePoolVar)
		}
	}
	report(total, len(byPackage), *write)
}

func report(c counts, packages int, wrote bool) {
	verb := "would change"
	if wrote {
		verb = "changed"
	}
	fmt.Printf(`
test files touching pgtest or store_id: %d in %d packages; %s %d files

mechanical (rewritten by this tool)
  pgtest.Pool         -> DB       %5d
  pgtest.IsolatedPool -> FreshDB  %5d
  pgtest.PristinePool -> FreshDB  %5d
  pgtest.DSN()        -> DSNFor   %5d

residue (needs the signature changes of S1-S4, or a person)
  pgtest.Store calls                         %5d
  test functions creating >= 2 stores        %5d
  SQL literals in tests naming store_id      %5d
  ... of them inside t.Cleanup (deletable)   %5d
  reads of a pool's search_path              %5d
  pgtest.DSN() with no t in scope            %5d
  TestMain functions                         %5d
  package-level pool or store variables      %5d
`, c.files, packages, verb, c.changedFiles, c.pool, c.isolated, c.pristine, c.dsn,
		c.store, c.multiStore, c.sqlStoreID, c.storeCleanup, c.searchPath, c.dsnNoT, c.testMain, c.packagePoolVar)
}

func rewriteFile(path string, write bool) (counts, error) {
	var c counts
	src, err := os.ReadFile(path)
	if err != nil {
		return c, err
	}
	if !bytes.Contains(src, []byte("pgtest.")) && !bytes.Contains(src, []byte("store_id")) {
		return c, nil
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, src, parser.ParseComments)
	if err != nil {
		return c, err
	}
	changed := false

	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.GenDecl:
			if d.Tok != token.VAR {
				continue
			}
			for _, spec := range d.Specs {
				v := spec.(*ast.ValueSpec)
				text := nodeText(fset, v)
				if strings.Contains(text, "pgxpool.Pool") || strings.Contains(text, "pgtest.") {
					c.packagePoolVar++
				}
			}
		case *ast.FuncDecl:
			if d.Name.Name == "TestMain" && d.Recv == nil {
				c.testMain++
			}
			if d.Body == nil {
				continue
			}
			stores := 0
			// tNames are the identifiers of type *testing.T (or testing.TB, *testing.B) in scope, outermost first.
			var walk func(n ast.Node, tName string, inCleanup bool)
			walk = func(n ast.Node, tName string, inCleanup bool) {
				ast.Inspect(n, func(n ast.Node) bool {
					switch x := n.(type) {
					case *ast.FuncLit:
						name := tName
						if p := testingParam(x.Type); p != "" {
							name = p
						}
						walk(x.Body, name, inCleanup)
						return false
					case *ast.BasicLit:
						if x.Kind == token.STRING && strings.Contains(x.Value, "store_id") {
							c.sqlStoreID++
							if inCleanup {
								c.storeCleanup++
							}
						}
					case *ast.IndexExpr:
						if lit, ok := x.Index.(*ast.BasicLit); ok && lit.Value == `"search_path"` {
							c.searchPath++
						}
					case *ast.CallExpr:
						sel, ok := x.Fun.(*ast.SelectorExpr)
						if !ok {
							return true
						}
						if sel.Sel.Name == "Cleanup" && len(x.Args) == 1 {
							if lit, ok := x.Args[0].(*ast.FuncLit); ok {
								walk(lit.Body, tName, true)
								return false
							}
						}
						pkg, ok := sel.X.(*ast.Ident)
						if !ok || pkg.Name != "pgtest" {
							return true
						}
						switch sel.Sel.Name {
						case "Pool":
							c.pool++
							sel.Sel.Name, changed = "DB", true
						case "IsolatedPool":
							c.isolated++
							sel.Sel.Name, changed = "FreshDB", true
						case "PristinePool":
							c.pristine++
							sel.Sel.Name, changed = "FreshDB", true
						case "DSN":
							if tName == "" {
								c.dsnNoT++
								break
							}
							c.dsn++
							sel.Sel.Name, changed = "DSNFor", true
							x.Args = []ast.Expr{ast.NewIdent(tName)}
						case "Store":
							c.store++
							stores++
						}
					}
					return true
				})
			}
			walk(d.Body, testingParam(d.Type), false)
			if stores >= 2 {
				c.multiStore++
			}
		}
	}
	if changed {
		c.changedFiles = 1
	}
	if !changed || !write {
		return c, nil
	}
	var out bytes.Buffer
	if err := format.Node(&out, fset, file); err != nil {
		return c, err
	}
	return c, os.WriteFile(path, out.Bytes(), 0o644)
}

// testingParam names the function's *testing.T, *testing.B or testing.TB parameter.
func testingParam(fn *ast.FuncType) string {
	for _, field := range fn.Params.List {
		t := field.Type
		if star, ok := t.(*ast.StarExpr); ok {
			t = star.X
		}
		sel, ok := t.(*ast.SelectorExpr)
		if !ok || len(field.Names) == 0 {
			continue
		}
		if pkg, ok := sel.X.(*ast.Ident); ok && pkg.Name == "testing" && (sel.Sel.Name == "T" || sel.Sel.Name == "TB" || sel.Sel.Name == "B") {
			return field.Names[0].Name
		}
	}
	return ""
}

func nodeText(fset *token.FileSet, n ast.Node) string {
	var b bytes.Buffer
	_ = format.Node(&b, fset, n)
	return b.String()
}
