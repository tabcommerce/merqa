package serverruntime

import (
	"tabcommerce.io/domain/commerce/replenishment"
	"tabcommerce.io/storefront/internal/modules/cart"
)

// Renewal lets the worker use the storefront's catalog, tax, routing and order transaction.
var Renewal replenishment.Renewal = cart.Renewal
