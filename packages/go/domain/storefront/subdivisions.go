package storefront

import (
	"iter"

	"tabcommerce.io/domain/commerce/postal"
)

// Subdivisions yields postal codes and names in display order.
func Subdivisions(country string) iter.Seq2[string, string] {
	return postal.Subdivisions(country)
}
