package values

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestEveryTemplateValueSurvivesTheWire(t *testing.T) {
	input := Bindings{"image": Image{"src": "/x"},
		"color": Color{"hex": "#abcdef"}, "font": Font{"family": "Inter"}, "option": OptionValue{"name": "size"},
		"field": Metafield{"value": json.Number("9007199254740993.001")}, "safe": SafeHTML("<b>"),
		"products": PagedArray{nil, true, 1, 1.5, "x", []any{time.Unix(1, 2).UTC()}},
		"map":      map[string]any{"kind": "safe"}}
	wire, err := Encode(input)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(wire)
	if err != nil {
		t.Fatal(err)
	}
	var got WireValue
	if err = json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	decoded, err := got.Decode()
	if err != nil || !reflect.DeepEqual(decoded, map[string]any(input)) {
		t.Fatalf("%#v: %v", decoded, err)
	}
}

func TestScalarBudgetIncludesSafeHTMLAndNumbers(t *testing.T) {
	for _, v := range []any{SafeHTML(strings.Repeat("x", 16<<20+1)), json.Number("true")} {
		if _, err := Encode(v); err == nil {
			t.Errorf("unbounded or malformed %T", v)
		}
	}
}
