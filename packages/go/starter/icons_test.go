package starter_test

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"tabcommerce.io/starter"
)

type iconSchema struct {
	Settings []struct {
		Type    string `json:"type"`
		ID      string `json:"id"`
		Options []struct {
			Value string `json:"value"`
		} `json:"options"`
	} `json:"settings"`
}

func schemaOfFile(t *testing.T, body []byte) (s iconSchema) {
	t.Helper()
	_, rest, ok := strings.Cut(string(body), "{% schema %}")
	if !ok {
		return
	}
	raw, _, _ := strings.Cut(rest, "{% endschema %}")
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		t.Fatalf("schema: %v", err)
	}
	return
}

// Shopify has no icon setting type, so every block that offers an icon uses a
// select plus an image_picker (Horizon's icon and _accordion-row). All of them
// share one list (blocks/icon.liquid's, after Horizon's), every value in it is
// drawn locally by snippets/icon.liquid, and the names of the earlier list
// are gone.
func TestStarterIconSelectsShareOneList(t *testing.T) {
	files, err := starter.Files()
	if err != nil {
		t.Fatal(err)
	}
	values := func(s iconSchema) []string {
		for _, setting := range s.Settings {
			if setting.Type == "select" && setting.ID == "icon" {
				out := make([]string, 0, len(setting.Options))
				for _, o := range setting.Options {
					out = append(out, o.Value)
				}
				return out
			}
		}
		return nil
	}
	shared := values(schemaOfFile(t, files["blocks/icon.liquid"]))
	if len(shared) < 55 {
		t.Fatalf("shared icon list has %d entries, want about 60", len(shared))
	}

	drawn := map[string]bool{}
	for _, m := range regexp.MustCompile(`\{%- when (.*?) -%\}`).FindAllStringSubmatch(string(files["snippets/icon.liquid"]), -1) {
		for _, v := range regexp.MustCompile(`'([^']+)'`).FindAllStringSubmatch(m[1], -1) {
			drawn[v[1]] = true
		}
	}
	for _, v := range shared {
		if v != "none" && !drawn[v] {
			t.Errorf("icon %q is offered but snippets/icon.liquid does not draw it", v)
		}
	}
	for _, old := range []string{"chat", "pin", "timer", "twitter", "wifi", "coffee", "support", "smile", "badge-check", "bluetooth", "music", "headphones", "camera", "smartphone"} {
		if drawn[old] {
			t.Errorf("icon %q of the earlier list still draws", old)
		}
	}

	users := 0
	for path, body := range files {
		if !strings.HasSuffix(path, ".liquid") || !(strings.HasPrefix(path, "blocks/") || strings.HasPrefix(path, "sections/")) {
			continue
		}
		s := schemaOfFile(t, body)
		got := values(s)
		if got == nil {
			continue
		}
		users++
		if strings.Join(got, ",") != strings.Join(shared, ",") {
			t.Errorf("%s: its icon select differs from the shared list in blocks/icon.liquid", path)
		}
		hasUpload := false
		for _, setting := range s.Settings {
			hasUpload = hasUpload || (setting.Type == "image_picker" && setting.ID == "image_upload")
		}
		if !hasUpload {
			t.Errorf("%s: offers icons without an image_upload alternative", path)
		}
	}
	if users < 2 {
		t.Errorf("found %d blocks with an icon select, want icon and accordion at least", users)
	}
}

// The merged icon block: icon or uploaded image, width, colour and an
// optional link with an accessible label; "none" without an image renders nothing.
func TestStarterIconBlockRenders(t *testing.T) {
	tpl := `{"sections":{"s":{"type":"custom-section","blocks":{
		"a":{"type":"icon","settings":{"icon":"truck","width":40,"icon_color":"#ff0000","link":"/shipping/","link_label":"Shipping"}},
		"b":{"type":"icon","settings":{"icon":"none"}},
		"c":{"type":"icon","settings":{"icon":"chat_bubble"}}},
		"block_order":["a","b","c"]}},"order":["s"]}`
	html := renderWith(t, map[string][]byte{"templates/index.json": []byte(tpl)}, "index", bindings())
	for _, want := range []string{`--icon-size: 40px; --icon-color: #ff0000;`, `href="/shipping/"`, `aria-label="Shipping"`, `data-merqa-block-id="c"`} {
		if !strings.Contains(html, want) {
			t.Errorf("icon block output lacks %s", want)
		}
	}
	if strings.Contains(html, `data-merqa-block-id="b"`) {
		t.Error("an icon block set to none without an image still renders")
	}
}
