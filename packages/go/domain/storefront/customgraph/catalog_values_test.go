package customgraph

import (
	"encoding/json"
	"testing"
)

func TestCatalogFieldLiquidValues(t *testing.T) {
	for _, tc := range []struct{ typ, raw string }{
		{"date_time", `"2026-01-01T08:00:00Z"`}, {"url", `"https://example.com/"`}, {"multi_line_text_field", `"hello\nworld"`}, {"color", `"#abc123"`},
		{"weight", `{"unit":"grams","value":"20.5"}`}, {"link", `{"text":"More","url":"https://example.com/"}`}, {"json", `{"nested":[1,true]}`},
	} {
		v, ok := scalar(tc.typ, json.RawMessage(tc.raw))
		got, err := json.Marshal(v)
		if err != nil || !ok || string(got) != tc.raw {
			t.Errorf("%s: %s, %v", tc.typ, got, err)
		}
	}
}
