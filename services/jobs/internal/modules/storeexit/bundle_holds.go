package storeexit

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

// A missing expiry would silently turn a temporary hold into a permanent
// reservation. Require explicit nulls and reject unrecognized private fields.
func validStockHold(row commerceRow, cutoff time.Time) bool {
	var key []uuid.UUID
	var hold struct {
		ID       uuid.UUID  `json:"id"`
		Order    *int64     `json:"order_id"`
		Checkout *uuid.UUID `json:"checkout_id"`
		Owner    int64      `json:"owner_id"`
		Location *int64     `json:"location_id"`
		Quantity int32      `json:"quantity"`
		Created  time.Time  `json:"created_at"`
		Expiry   *time.Time `json:"expires_at"`
	}
	var fields map[string]json.RawMessage
	if cutoff.IsZero() || json.Unmarshal(row.RowKey, &key) != nil || len(key) != 1 || json.Unmarshal(row.Fact, &hold) != nil ||
		json.Unmarshal(row.Fact, &fields) != nil || len(fields) != 8 {
		return false
	}
	for _, k := range []string{"id", "order_id", "checkout_id", "owner_id", "location_id", "quantity", "created_at", "expires_at"} {
		if _, ok := fields[k]; !ok {
			return false
		}
	}
	return hold.ID != uuid.Nil && hold.ID == key[0] && hold.Owner > 0 && hold.Quantity > 0 && !hold.Created.IsZero() &&
		(hold.Order == nil || *hold.Order > 0) && (hold.Checkout == nil || *hold.Checkout != uuid.Nil) &&
		(hold.Location == nil || *hold.Location >= 0) && (hold.Expiry == nil || hold.Expiry.After(cutoff))
}
