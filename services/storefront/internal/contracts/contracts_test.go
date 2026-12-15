// Package contracts checks the hand-written OpenAPI contracts this service
// and the Bridge implement: no generator reads them, so a YAML mistake (an
// unquoted ": " in a description once) would otherwise go unnoticed.
package contracts

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v2"
)

func TestOpenAPIContractsParse(t *testing.T) {
	files, err := filepath.Glob("../../../../packages/contracts/openapi/*.openapi.yaml")
	if err != nil || len(files) < 4 {
		t.Fatalf("contracts: %v %v", files, err)
	}
	for _, file := range files {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var doc struct {
			OpenAPI string                 `yaml:"openapi"`
			Paths   map[string]interface{} `yaml:"paths"`
		}
		if err := yaml.Unmarshal(raw, &doc); err != nil {
			t.Errorf("%s: %v", filepath.Base(file), err)
			continue
		}
		if !strings.HasPrefix(doc.OpenAPI, "3.") || len(doc.Paths) == 0 {
			t.Errorf("%s: openapi %q with %d paths", filepath.Base(file), doc.OpenAPI, len(doc.Paths))
		}
	}
}
