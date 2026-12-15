package klaviyo

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
	"time"
)

func TestEventMappingMatchesRecordedAPI(t *testing.T) {
	raw, err := os.ReadFile("testdata/order.json")
	if err != nil {
		t.Fatal(err)
	}
	when, _ := time.Parse(time.RFC3339, "2026-12-10T00:00:00Z")
	path, body, err := Map("order.created", "evt1", "shopper@example.test", 42, when, &OrderFacts{Number: "42", Total: "12.30", Currency: "EUR"})
	var got, want any
	if err != nil || path != "events" || json.Unmarshal(body, &got) != nil || json.Unmarshal(raw, &want) != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("mapping %s %s %v", path, body, err)
	}
}
