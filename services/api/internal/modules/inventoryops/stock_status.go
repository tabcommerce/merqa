package inventoryops

// TrackedStockStatus derives availability from the stock across all locations.
func TrackedStockStatus(quantity int, backorders string) string {
	if quantity > 0 {
		return "instock"
	}
	if backorders == "yes" || backorders == "notify" {
		return "onbackorder"
	}
	return "outofstock"
}
