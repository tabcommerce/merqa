package starter_test

import (
	"encoding/json"
	"strings"
	"testing"

	"tabcommerce.io/starter"
	"tabcommerce.io/themeproto"
	"tabcommerce.io/themeproto/client"
	"tabcommerce.io/themeproto/refs"
)

func TestOptionalMetaobjectContent(t *testing.T) {
	files, err := starter.Files()
	if err != nil {
		t.Fatal(err)
	}
	reader := themeproto.OverlayReader{Base: themeproto.NoopReader{}, Files: files}
	ctx := workerContext(t)
	prepared, err := client.Prepare(ctx, reader, "product", nil)
	plan := prepared.Plan
	if err != nil {
		t.Fatal(err)
	}
	if plan != nil {
		t.Fatal("default product template imposes custom data dependencies")
	}

	for _, contextual := range []bool{false, true} {
		root := map[string]any{"kind": "metaobject", "id": "20"}
		path := []any{map[string]any{"key": "copy"}}
		if contextual {
			root = map[string]any{"kind": "product", "id": "current"}
			path = []any{map[string]any{"namespace": "merchant", "key": "guide"}, map[string]any{"key": "copy"}}
		}
		binding := map[string]any{"kind": "custom_data", "version": 1, "root": root, "path": path, "fallback": "Do not leak disconnected fallback"}
		var template map[string]any
		if err := json.Unmarshal(files["templates/product.json"], &template); err != nil {
			t.Fatal(err)
		}
		section := template["sections"].(map[string]any)["main"].(map[string]any)
		section["blocks"].(map[string]any)["merchant_copy"] = map[string]any{"type": "text", "settings": map[string]any{"text": binding}}
		section["block_order"] = append(section["block_order"].([]any), "merchant_copy")
		files["templates/product.json"], _ = json.Marshal(template)
		prepared, err = client.Prepare(ctx, reader, "product", nil)
		plan = prepared.Plan
		if err != nil || plan == nil || len(plan.Selections) != 1 {
			t.Fatalf("optional plan: %+v %v", plan, err)
		}
		target, productRoot := "metaobject:20", "product:10"
		text := func(s string) map[string]any {
			return map[string]any{"type": "paragraph", "content": []any{map[string]any{"type": "text", "text": s}}}
		}
		graph := &refs.DataGraph{Version: 1, CachePolicy: "no-store", Roots: map[string]*string{"metaobject:20": &target, "product:current": &productRoot}, Nodes: map[string]refs.DataNode{
			productRoot: {Kind: "product", ID: "10", Fields: map[string]refs.DataField{"merchant.guide": {Type: "metaobject_reference", Value: map[string]any{"kind": "metaobject", "id": "20"}}}},
			target:      {Kind: "metaobject", ID: "20", System: map[string]any{"type": "merchant_guide"}, Fields: map[string]refs.DataField{"copy": {Type: "rich_text_field", Value: map[string]any{"type": "doc", "content": []any{text("Care & fit <script>"), map[string]any{"type": "table", "content": []any{map[string]any{"type": "tableRow", "content": []any{map[string]any{"type": "tableCell", "content": []any{text("Chest 92 cm")}}}}}}}}}}},
		}}
		render := func() string {
			t.Helper()
			globals := bindings()
			if err := refs.ApplyDataGraph(globals, plan, graph); err != nil {
				t.Fatal(err)
			}
			out, err := client.RenderPage(ctx, reader, "product", globals)
			if err != nil {
				t.Fatal(err)
			}
			return string(out)
		}
		out := render()
		if !strings.Contains(out, "Care &amp; fit &lt;script&gt;") || !strings.Contains(out, "Chest 92 cm") || !strings.Contains(out, "<table") {
			t.Fatal("existing Text binding did not render safe shared richtext/table")
		}
		delete(graph.Nodes, target)
		out = render()
		if strings.Contains(out, "Chest 92 cm") || strings.Contains(out, "Do not leak") {
			t.Fatal("withdrawn target leaked content or fallback")
		}
	}
}
