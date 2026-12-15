package pricing

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestDefinitionRoundTripAndRejectsUnknown(t *testing.T) {
	valid := []byte(`{"version":1,"condition":{"kind":"currency","mode":"any","values":["USD"]},"action":{"kind":"percent","basis_points":2500}}`)
	d, err := DecodeDefinition(valid)
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	again, err := DecodeDefinition(b)
	if err != nil || !reflect.DeepEqual(d, again) {
		t.Fatalf("round trip: %v %v", again, err)
	}
	for _, s := range []string{
		`{"version":3,"action":{"kind":"free_shipping"}}`,
		`{"version":1,"condition":{"kind":"all","children":[]},"action":{"kind":"fixed","amount_minor":1}}`,
		`{"version":1,"action":{"kind":"percent","basis_points":10001}}`,
		`{"version":1,"action":{"kind":"fixed","amount_minor":1,"extra":1}}`,
	} {
		if _, err := DecodeDefinition([]byte(s)); err == nil {
			t.Errorf("accepted %s", s)
		}
	}
}
