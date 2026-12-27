package storeexit

import "encoding/json"

// Check the merchant-controlled order fields on both export and restore.
// Pointers distinguish false and empty values from absent or null fields.
// The restore query also checks the complete row against the target schema.
func validCommerceRow(row commerceRow) bool {
	if row.Section != "orders" {
		return row.Section != ""
	}
	var key []int64
	var order struct {
		ID       int64                      `json:"id"`
		Archived *bool                      `json:"archived"`
		Tags     []*string                  `json:"tags"`
		Guest    *bool                      `json:"guest_checkout"`
		Business map[string]json.RawMessage `json:"business_purchase"`
	}
	if json.Unmarshal(row.RowKey, &key) != nil || len(key) != 1 || json.Unmarshal(row.Fact, &order) != nil ||
		order.ID <= 0 || key[0] != order.ID || order.Archived == nil || order.Tags == nil || order.Guest == nil || order.Business == nil {
		return false
	}
	for _, tag := range order.Tags {
		if tag == nil {
			return false
		}
	}
	return true
}
