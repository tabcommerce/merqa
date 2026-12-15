package account

import (
	"reflect"
	"testing"

	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
)

// s6 regression follow-up: Merqa's own timeline events carry their kind and parameters, so the account
// page writes them in the shopper's language; a merchant's note is passed on as written.
func TestOrderUpdatesNameMerqaEvents(t *testing.T) {
	for _, c := range []struct {
		row    sqlc.NativeOrderEventsRow
		kind   string
		params map[string]string
	}{
		{sqlc.NativeOrderEventsRow{Body: "Order placed.", Kind: "order_placed", AuthorKind: "system", Params: []byte(`{}`)}, "order_placed", nil},
		{sqlc.NativeOrderEventsRow{Body: "Shipment created: 2 item(s) with DHL, tracking 00340.", Kind: "shipment_created", AuthorKind: "system",
			Params: []byte(`{"count":"2","carrier":"DHL","tracking":"00340","internal":"x"}`)}, "shipment_created", map[string]string{"count": "2", "carrier": "DHL", "tracking": "00340"}},
		{sqlc.NativeOrderEventsRow{Body: "Order cancelled.", Kind: "cancelled", AuthorKind: "system", Params: []byte(`{"reason":""}`)}, "cancelled", nil},
		{sqlc.NativeOrderEventsRow{Body: "Danke für Ihre Geduld!", Kind: "", AuthorKind: "staff"}, "", nil},
		{sqlc.NativeOrderEventsRow{Body: "Order placed.", Kind: "order_placed", AuthorKind: "staff"}, "", nil},
		{sqlc.NativeOrderEventsRow{Body: "Refund recorded", Kind: "refund_settled", AuthorKind: "system"}, "", nil},
	} {
		got := orderUpdate(c.row)
		if got.Text != c.row.Body || got.Kind != c.kind || !reflect.DeepEqual(got.Params, c.params) {
			t.Errorf("%q: got kind %q params %v, want %q %v", c.row.Body, got.Kind, got.Params, c.kind, c.params)
		}
	}
}
