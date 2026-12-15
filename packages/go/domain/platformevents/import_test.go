package platformevents

import "testing"

// A migration writes catalog objects without producing per-object outbound events.
func TestImportContextSkipsWebhookPublication(t *testing.T) {
	if err := Publish(WithImportContext(t.Context()), nil, "product.changed", 0, 123); err != nil {
		t.Fatal(err)
	}
}
