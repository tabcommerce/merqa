package pricing

import (
	"errors"
	"testing"
)

func TestDefinitionReportsInvalidFieldPointer(t *testing.T) {
	for path, raw := range map[string]string{
		"/action/amount_minor":           `{"version":2,"action":{"kind":"bundle","components":[{"variant":1,"quantity":3}]}}`,
		"/action/steps/0/amount":         `{"version":2,"action":{"kind":"tiered","steps":[{"minimum":1}]}}`,
		"/version":                       `{"version":3,"action":{"kind":"free_shipping"}}`,
		"/action/kind":                   `{"version":1,"action":{"kind":"gift_loop","buy":1,"get":1,"gift_variant":1}}`,
		"/action/basis_points":           `{"version":1,"action":{"kind":"percent","basis_points":10001}}`,
		"/action/components/1/variant":   `{"version":2,"action":{"kind":"bundle","amount_minor":0,"components":[{"variant":1,"quantity":1},{"variant":1,"quantity":3}]}}`,
		"/action/steps/0/minimum":        `{"version":2,"action":{"kind":"tiered","steps":[{"minimum":0,"amount":5}]}}`,
		"/action/methods/1":              `{"version":2,"action":{"kind":"shipping_offer","zones":["US"],"methods":["ground"," "]}}`,
		"/action/get":                    `{"version":2,"action":{"kind":"fixed","amount_minor":5,"get":2}}`,
		"/condition/children/0/values/1": `{"version":2,"action":{"kind":"free_shipping"},"condition":{"kind":"all","children":[{"kind":"variant","mode":"any","values":["1","x"]}]}}`,
	} {
		_, err := CompileDefinition([]byte(raw))
		var detail *DefinitionFieldError
		if !errors.Is(err, ErrDefinition) || !errors.As(err, &detail) || detail.Pointer != path {
			t.Errorf("%s: %v", path, err)
		}
	}
}
