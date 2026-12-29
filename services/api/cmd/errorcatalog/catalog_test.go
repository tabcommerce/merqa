package main

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestCheckedInErrorCatalog(t *testing.T) {
	root := filepath.Join("..", "..", "..", "..")
	data, err := generate(root)
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(filepath.Join(root, catalogPath))
	if err != nil || !bytes.Equal(want, data) {
		t.Fatal("error catalog is stale: run go run ./services/api/cmd/errorcatalog")
	}
}

// Under -trimpath (the repository default) the binary carries no Go root, and GOROOT is not exported in every
// shell: the status table must still find the standard library's source.
func TestGoRootWithoutBuildRootOrEnvironment(t *testing.T) {
	root := goRoot("")
	if _, err := os.Stat(filepath.Join(root, "src/net/http/status.go")); err != nil {
		t.Fatalf("goRoot(\"\") = %q: %v", root, err)
	}
}

func TestScansTypedAndGenericErrors(t *testing.T) {
	source := `package example
import (
 http "net/http"
 h "github.com/danielgtaylor/huma/v2"
 api "tabcommerce.io/platform/http"
)
func serve(){
 api.NewHumaError(http.StatusConflict, "record_changed","changed")
 refuse(422, "bcc_not_allowed", "check the address")
 h.Error403Forbidden("refused")
 h.WriteErr(nil,nil,http.StatusBadRequest,"invalid")
 for _,m:=range map[int]mapping{1:{429,"locked","wait"}}{api.NewHumaError(m.status,m.code,m.message)}
}`
	entries, err := scan("test.go", source, "api")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []entry{{"bcc_not_allowed", 422, "api"}, {"record_changed", 409, "api"}, {"forbidden", 403, "api"}, {"bad_request", 400, "api"}, {"locked", 429, "api"}} {
		if !slices.Contains(entries, want) {
			t.Errorf("missing %+v", want)
		}
	}
}

func TestUnknownComputedCodeRequiresDeclaration(t *testing.T) {
	const source = `package example
import api "tabcommerce.io/platform/http"
func fail(codeFromConfig string) { api.NewHumaError(403, codeFromConfig, "forbidden") }`
	if _, err := scan("example.go", source, "api"); err == nil {
		t.Fatal("unregistered dynamic code was silently omitted")
	}
}
