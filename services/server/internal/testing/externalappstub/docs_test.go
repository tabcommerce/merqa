package externalappstub

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

var (
	sourceSnippet = regexp.MustCompile(`(?s)// snippet: (\w+)\n(.*?)\n// endsnippet`)
	guideSnippet  = regexp.MustCompile("(?s)<!-- snippet: (\\w+) -->\n\n```go\n(.*?)\n```")
)

// The guide shows the sample app's own code. Every Go block in it names a region of these files and is
// that region, word for word, and every region is shown.
func TestDocumentedSnippetsMatchTheStub(t *testing.T) {
	source := map[string]string{}
	files, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if !strings.HasSuffix(f.Name(), ".go") || strings.HasSuffix(f.Name(), "_test.go") {
			continue
		}
		raw, err := os.ReadFile(f.Name())
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range sourceSnippet.FindAllStringSubmatch(string(raw), -1) {
			if _, twice := source[m[1]]; twice {
				t.Errorf("two regions are named %s", m[1])
			}
			source[m[1]] = strings.TrimSpace(m[2])
		}
	}
	raw, err := os.ReadFile("../../../../../docs/api/external-apps.md")
	if err != nil {
		t.Fatal(err)
	}
	shown := guideSnippet.FindAllStringSubmatch(string(raw), -1)
	if len(shown) == 0 || len(shown) != strings.Count(string(raw), "```go\n") {
		t.Fatalf("%d of %d Go blocks name their source", len(shown), strings.Count(string(raw), "```go\n"))
	}
	for _, m := range shown {
		if source[m[1]] != strings.TrimSpace(m[2]) {
			t.Errorf("snippet %s differs from the source", m[1])
		}
		delete(source, m[1])
	}
	for name := range source {
		t.Errorf("region %s is not in the guide", name)
	}
}
