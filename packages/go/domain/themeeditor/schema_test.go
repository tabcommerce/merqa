package themeeditor

import (
	"encoding/json"
	"strings"
	"testing"

	"tabcommerce.io/themeproto/client"
	"tabcommerce.io/themeproto/rendertest"
)

func TestBlockSchemaExposesChildBlocksAndPresets(t *testing.T) {
	source := []byte(`{% content_for 'block', type: 'text', id: 'heading' %}{% schema %}{"name":"Group","blocks":[{"type":"@theme"},{"type":"button"}],"presets":[{"name":"Group","blocks":{"heading":{"type":"text","static":true},"g":{"type":"group","blocks":[{"type":"button","settings":{"text":"Go"}}]}},"block_order":["g"]}]}{% endschema %}`)
	built, err := BuildLocalizedContext(client.WithExecutor(t.Context(), rendertest.New(t).Run), []File{
		{Path: "blocks/group.liquid", Content: source},
		{Path: "sections/stack.liquid", Content: []byte(`{% schema %}{"name":"Stack","blocks":[{"type":"local","name":"Local"},{"type":"group"}],"presets":[{"name":"Stack","blocks":[{"type":"group","blocks":[{"type":"button"}]}]}]}{% endschema %}`)},
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	b, ok := built.BlockSchemas["group"]
	body, _ := json.Marshal(b)
	if !ok || len(b.StaticBlocks) != 1 || b.StaticBlocks[0].ID != "heading" || !strings.Contains(string(body), `"accepts_theme_blocks":true`) || !strings.Contains(string(body), `"theme_blocks":["button"]`) || !strings.Contains(string(body), `"static":true`) {
		t.Fatalf("block schema %s", body)
	}
	sec, ok := built.SectionSchemas["stack"]
	body, _ = json.Marshal(sec)
	if !ok || len(sec.Blocks) != 1 || !strings.Contains(string(body), `"theme_blocks":["group"]`) {
		t.Fatalf("section schema %s", body)
	}
}

func TestSettingSchemaExposesColorSchemeDefinition(t *testing.T) {
	source := []byte(`[{"name":"Colors","settings":[{"type":"color_scheme_group","id":"color_schemes","definition":[{"type":"header","content":"Basics"},{"type":"color","id":"background","label":"Background","default":"#ffffff"},{"type":"color","id":"text","label":"Text","default":"#111111"}],"role":{"background":"background","text":"text","links":{"solid":"text"}}}]}]`)
	groups, _ := settingsSchema(source)
	if len(groups) != 1 || len(groups[0].Settings) != 1 {
		t.Fatalf("settings schema %+v", groups)
	}
	group := groups[0].Settings[0]
	if len(group.Definition) != 3 || group.Definition[0].Type != "header" || group.Definition[1].ID != "background" || group.Definition[2].Default != "#111111" {
		t.Fatalf("definition = %+v", group.Definition)
	}
	body, _ := json.Marshal(group)
	var out struct {
		Role map[string]any `json:"role"`
	}
	if err := json.Unmarshal(body, &out); err != nil || out.Role["background"] != "background" || out.Role["text"] != "text" || out.Role["links"].(map[string]any)["solid"] != "text" {
		t.Fatalf("color scheme group %s", body)
	}
}
