package metaconversions

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
)

func (f *fixture) consume(store uuid.UUID) error {
	raw, _ := json.Marshal(map[string]any{"store_id": store, "id": f.event, "type": "order.conversion", "time": f.now, "resource": map[string]string{"kind": "order", "id": "32"}})
	return f.s.Consume(f.ctx, raw)
}
func TestConversionEventsCreateOneDelivery(t *testing.T) {
	f := setup(t)
	other := uuid.New()
	for _, store := range []uuid.UUID{other, f.store, f.store} {
		if err := f.consume(store); err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []string{"SELECT count(*) FROM meta_conversion_deliveries", "SELECT count(*) FROM event_consumptions WHERE consumer='channels'", "SELECT count(*) FROM river_job WHERE kind='meta_purchase'"} {
		var n int
		if err := f.s.DB.QueryRow(f.ctx, q).Scan(&n); err != nil || n != 1 {
			t.Fatalf("%d: %v", n, err)
		}
	}
}
