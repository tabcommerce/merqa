package refs

// ShopifyMetafieldValue presents a stored custom-data value the way Shopify
// themes read it. Ratings are stored as {value, scale_min, scale_max}; Shopify's
// rating drop also answers .rating, so themes such as Impact can read
// metafields.reviews.rating.value.rating. Other values pass through unchanged.
func ShopifyMetafieldValue(fieldType string, value interface{}) interface{} {
	if fieldType != "rating" {
		return value
	}
	m, ok := value.(map[string]interface{})
	if !ok {
		return value
	}
	out := make(map[string]interface{}, len(m)+1)
	for k, v := range m {
		out[k] = v
	}
	out["rating"] = m["value"]
	return out
}
