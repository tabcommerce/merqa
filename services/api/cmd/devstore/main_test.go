package main

import (
	"encoding/json"
	"io"
	"os"
	"reflect"
	"strings"
	"testing"

	"tabcommerce.io/platform/sealedbox"
	"tabcommerce.io/starter"
)

// devstore public-key derives the API's STOREFRONT_SEALING_PUBLIC_KEY from the Storefront's SEALING_KEY (key
// rotation, docs/ops/live-environment.md), and refuses something that is not a key.
func TestPublicKeyPrintsThePublicHalf(t *testing.T) {
	key, _ := sealedbox.GenerateKey()
	read, write, _ := os.Pipe()
	stdout := os.Stdout
	os.Stdout = write
	err := publicKey(key.Encode())
	os.Stdout = stdout
	_ = write.Close()
	out, _ := io.ReadAll(read)
	if err != nil || strings.TrimSpace(string(out)) != key.Public().Encode() {
		t.Fatalf("%q %v", out, err)
	}
	if err := publicKey("not-a-key"); err == nil {
		t.Fatal("accepted a malformed key")
	}
}

func TestDemoHomepageWiresCurrentStarterWithoutChangingItsOrder(t *testing.T) {
	files, err := starter.Files()
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(files["templates/index.json"], &doc); err != nil {
		t.Fatal(err)
	}
	order := doc["order"]
	refs := map[string]map[string]any{
		"hero": {"id": "1"}, "story": {"id": "2"}, "apparel": {"id": "3"},
		"home": {"id": "4"}, "accessories": {"id": "5"}, "favorites": {"id": "6"},
	}
	wireDemoHomepage(doc, refs)
	if !reflect.DeepEqual(doc["order"], order) {
		t.Errorf("changed the starter section order from %v to %v", order, doc["order"])
	}
	sections := doc["sections"].(map[string]any)
	for _, tc := range []struct{ section, block, setting, ref string }{
		{"hero", "slide_1", "image", "hero"},
		{"hero", "slide_2", "image", "story"},
		{"collections", "c1", "collection", "apparel"},
		{"collections", "c2", "collection", "home"},
		{"collections", "c3", "collection", "accessories"},
		{"collections", "c4", "collection", "favorites"},
	} {
		block := sections[tc.section].(map[string]any)["blocks"].(map[string]any)[tc.block].(map[string]any)
		setting := block["settings"].(map[string]any)[tc.setting]
		if !reflect.DeepEqual(setting, refs[tc.ref]) {
			t.Errorf("%s.%s.%s is %v, want %v", tc.section, tc.block, tc.setting, setting, refs[tc.ref])
		}
	}
}
