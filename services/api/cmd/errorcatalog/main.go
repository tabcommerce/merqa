// Command errorcatalog exports the stable, server-declared API and Storefront
// error vocabulary. Run from the repository root.
package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"

	platformhttp "tabcommerce.io/platform/http"
)

const catalogPath = "packages/contracts/errors/codes.json"

type entry struct {
	Code    string `json:"code"`
	Status  int    `json:"status"`
	Service string `json:"service"`
}

func main() {
	check := flag.Bool("check", false, "verify the checked-in catalog without writing")
	flag.Parse()
	data, err := generate(".")
	if *check && err == nil {
		current, err := os.ReadFile(catalogPath)
		if err != nil || !bytes.Equal(data, current) {
			fmt.Fprintln(os.Stderr, "error catalog is stale: go run ./services/api/cmd/errorcatalog")
			os.Exit(1)
		}
		return
	}
	if err == nil {
		err = os.MkdirAll(filepath.Dir(catalogPath), 0755)
	}
	if err == nil {
		err = os.WriteFile(catalogPath, data, 0644)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func generate(root string) ([]byte, error) {
	var all []entry
	for _, service := range []string{"api", "storefront"} {
		// Huma itself emits these for malformed, oversized, slow or invalid
		// input, negotiation failures, and unexpected handler errors.
		for _, status := range []int{400, 406, 408, 413, 415, 422, 500} {
			all = append(all, entry{platformhttp.StatusCodeName(status), status, service})
		}
		dir := filepath.Join(root, "services", service)
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() && (d.Name() == "node_modules" || d.Name() == "vendor" || path == filepath.Join(dir, "cmd", "errorcatalog")) {
				return filepath.SkipDir
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			entries, err := scan(path, nil, service)
			all = append(all, entries...)
			return err
		})
		if err != nil {
			return nil, err
		}
	}
	slices.SortFunc(all, func(a, b entry) int {
		return cmp.Or(cmp.Compare(a.Code, b.Code), cmp.Compare(a.Status, b.Status), cmp.Compare(a.Service, b.Service))
	})
	data, err := json.MarshalIndent(slices.Compact(all), "", "  ")
	return append(data, '\n'), err
}

var httpStatus = func() map[string]int {
	f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(goRoot(runtime.GOROOT()), "src/net/http/status.go"), nil, 0)
	if err != nil {
		panic(err)
	}
	out := map[string]int{}
	ast.Inspect(f, func(n ast.Node) bool {
		if c, ok := n.(*ast.ValueSpec); ok && len(c.Values) == 1 {
			if v, ok := c.Values[0].(*ast.BasicLit); ok {
				out[c.Names[0].Name], _ = strconv.Atoi(v.Value)
			}
		}
		return true
	})
	return out
}()

// goRoot is the Go tree the standard library's source is read from. A binary built with -trimpath (the
// repository default) records none, and GOROOT is exported only in some shells: then the go command says.
func goRoot(known string) string {
	if known != "" {
		return known
	}
	out, err := exec.Command("go", "env", "GOROOT").Output()
	if err != nil {
		panic(fmt.Errorf("go env GOROOT: %w", err))
	}
	return strings.TrimSpace(string(out))
}

var validCode = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
var generic = regexp.MustCompile(`^Error([45][0-9]{2})[A-Z]`)

func name(x ast.Expr) string {
	switch v := x.(type) {
	case *ast.Ident:
		return v.Name
	case *ast.SelectorExpr:
		return v.Sel.Name
	}
	return ""
}

func literal(x ast.Expr) string {
	if s, ok := x.(*ast.BasicLit); ok && s.Kind == token.STRING {
		v, _ := strconv.Unquote(s.Value)
		return v
	}
	if id, ok := x.(*ast.Ident); ok && id.Obj != nil && id.Obj.Kind == ast.Con {
		if spec, ok := id.Obj.Decl.(*ast.ValueSpec); ok && len(spec.Values) == 1 {
			return literal(spec.Values[0])
		}
	}
	return ""
}

func statusOf(x ast.Expr) int {
	if v, ok := x.(*ast.BasicLit); ok {
		s, _ := strconv.Atoi(v.Value)
		return s
	}
	return httpStatus[name(x)]
}

func scan(path string, source any, service string) ([]entry, error) {
	f, err := parser.ParseFile(token.NewFileSet(), path, source, 0)
	if err != nil {
		return nil, err
	}
	pkgs := map[string]string{}
	for _, imp := range f.Imports {
		path := literal(imp.Path)
		alias := filepath.Base(path)
		switch path {
		case "github.com/danielgtaylor/huma/v2":
			alias = "huma"
		case "tabcommerce.io/platform/http":
			alias = "platformhttp"
		}
		if imp.Name != nil {
			alias = imp.Name.Name
		}
		pkgs[alias] = path
	}
	var out []entry
	var unresolved error
	add := func(s int, code string) {
		if s >= 400 && s < 600 && validCode.MatchString(code) {
			out = append(out, entry{code, s, service})
		}
	}
	pair := func(status, code ast.Expr) { add(statusOf(status), literal(code)) }
	ast.Inspect(f, func(n ast.Node) bool {
		switch v := n.(type) {
		case *ast.CallExpr:
			sel, ok := v.Fun.(*ast.SelectorExpr)
			if ok {
				switch pkgs[name(sel.X)] {
				case "tabcommerce.io/platform/http":
					if sel.Sel.Name == "NewHumaError" && len(v.Args) >= 2 {
						pair(v.Args[0], v.Args[1])
						if statusOf(v.Args[0]) == 0 || literal(v.Args[1]) == "" {
							if !dynamicHuma(path, v, add) {
								unresolved = fmt.Errorf("%s: unclassified dynamic NewHumaError status/code; declare its source in errorcatalog", path)
							}
						}
					}
					if sel.Sel.Name == "WriteError" && len(v.Args) >= 3 {
						pair(v.Args[1], v.Args[2])
					}
				case "github.com/danielgtaylor/huma/v2":
					var s int
					switch sel.Sel.Name {
					case "WriteErr":
						if len(v.Args) > 2 {
							s = statusOf(v.Args[2])
						}
					case "NewError":
						s = statusOf(v.Args[0])
					default:
						if m := generic.FindStringSubmatch(sel.Sel.Name); m != nil {
							s, _ = strconv.Atoi(m[1])
						}
					}
					add(s, platformhttp.StatusCodeName(s))
				}
			} else if len(v.Args) >= 3 {
				switch name(v.Fun) {
				case "fail", "refuse":
					pair(v.Args[0], v.Args[1]) // checkout's structured refusals
				case "writeProblem":
					pair(v.Args[1], v.Args[2])
				case "refused":
					for _, s := range v.Args[2:] {
						pair(s, v.Args[1])
					}
				}
			}
		case *ast.CompositeLit:
			// Table-driven m.status/m.code mappings and structured errors.
			if len(v.Elts) >= 2 {
				pair(v.Elts[0], v.Elts[1])
			}
			var status, code ast.Expr
			for _, el := range v.Elts {
				kv, ok := el.(*ast.KeyValueExpr)
				if !ok {
					continue
				}
				switch name(kv.Key) {
				case "Status":
					status = kv.Value
				case "Code":
					code = kv.Value
				}
				if key := literal(kv.Key); key != "" {
					if row, ok := kv.Value.(*ast.CompositeLit); ok && len(row.Elts) >= 1 {
						add(statusOf(row.Elts[0]), key)
					}
					if strings.HasSuffix(path, "/modules/orders/locations.go") && name(kv.Value) == "true" {
						switch key {
						case "idempotency_conflict", "insufficient_stock", "inventory_locked", "below_holds":
							add(409, key)
						default:
							add(422, key)
						}
					}
					if strings.HasPrefix(key, "merqa_") {
						add(statusOf(kv.Value), key)
					}
				}
			}
			// mediaResult forwards the native media module's 422 codes verbatim.
			// Other adminerr producers may be translated by their HTTP handlers.
			if sel, ok := v.Type.(*ast.SelectorExpr); ok && strings.HasSuffix(path, "/internal/modules/media/probe.go") && pkgs[name(sel.X)] == "tabcommerce.io/api/internal/adminerr" && sel.Sel.Name == "Error" {
				pair(status, code)
			}
			switch name(v.Type) {
			case "CheckoutError", "RowsError", "LocationRefusal":
				pair(status, code)
			case "LeftStoreError":
				add(503, literal(code))
			case "ThemeExtensionError":
				s := 409
				if literal(code) == "invalid_theme_extension_blob" {
					s = 422
				}
				add(s, literal(code))
			}
		case *ast.AssignStmt:
			if len(v.Lhs) == 1 && len(v.Rhs) == 1 && name(v.Lhs[0]) == "code" && strings.HasSuffix(path, "/modules/orders/locations.go") {
				if c := literal(v.Rhs[0]); c == "location_invalid" {
					add(422, c)
				} else if c == "location_conflict" {
					add(409, c)
				}
			}
			if len(v.Lhs) >= 2 && len(v.Rhs) == len(v.Lhs) && name(v.Lhs[0]) == "status" && name(v.Lhs[1]) == "code" {
				pair(v.Rhs[0], v.Rhs[1])
			}
		case *ast.CaseClause:
			if len(v.Body) > 0 {
				if a, ok := v.Body[0].(*ast.AssignStmt); ok && len(a.Lhs) >= 2 && len(a.Rhs) >= 2 && name(a.Lhs[0]) == "status" && name(a.Lhs[1]) == "code" && name(a.Rhs[1]) == "Reason" {
					for _, code := range v.List {
						pair(a.Rhs[0], code)
					}
				}
			}
			// Catalog queries whitelist the upstream code only at this status.
			if len(v.Body) == 1 {
				if a, ok := v.Body[0].(*ast.AssignStmt); ok && len(a.Lhs) == 1 && len(a.Rhs) == 1 && name(a.Lhs[0]) == "status" {
					for _, code := range v.List {
						pair(a.Rhs[0], code)
					}
				}
			}
		}
		return true
	})
	return out, unresolved
}
