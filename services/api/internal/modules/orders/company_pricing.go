package orders

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/commerce/business"
)

func companyAddress(fixed, contact OrderAddress, company string, quote *business.BusinessPurchase) OrderAddress {
	fixed.Email = contact.Email
	if fixed.Company == "" {
		// Keep checkout's default label while checking the current fixed address.
		if quote != nil {
			company = quote.Company
		}
		fixed.Company = company
	}
	if fixed.FirstName == "" {
		fixed.FirstName = contact.FirstName
	}
	if fixed.LastName == "" {
		fixed.LastName = contact.LastName
	}
	if fixed.Phone == "" {
		fixed.Phone = contact.Phone
	}
	return fixed
}

// Pricing a charge and saving an order must resolve the same buyer, destination and tax rules.
func applyCompanyPolicy(ctx context.Context, q *sqlc.Queries, order *ManualOrder, quote *business.BusinessPurchase) error {
	if order.LocationID == "" {
		if order.PO != "" {
			return ErrManualInvalid
		}
		return nil
	}
	loc, err := strconv.ParseInt(order.LocationID, 10, 64)
	if err != nil || loc <= 0 || ref(loc) != order.LocationID || order.CustomerID <= 0 {
		return failure("Choose an authorized company buyer.")
	}
	location, err := q.BusinessLocation(ctx, sqlc.BusinessLocationParams{Buyer: ref(order.CustomerID), LocationID: loc})
	if errors.Is(err, pgx.ErrNoRows) {
		return failure("This customer cannot purchase for the selected location.")
	}
	if err != nil {
		return err
	}
	var policy business.LocationPolicy
	if err = json.Unmarshal(location.Purchasing, &policy); err != nil {
		return err
	}
	order.fixedShipping = !policy.Flexible
	if !policy.Flexible && len(policy.Address) > 0 {
		addr, _ := json.Marshal(policy.Address)
		order.Shipping = companyAddress(address(addr), order.Shipping, location.Company, quote)
	}
	if billing := address(location.BillingAddress); billing.Country != "" {
		order.Billing = companyAddress(billing, order.Billing, location.Company, quote)
	}
	order.purchase = &business.BusinessPurchase{Company: location.Company, Location: location.Location, LocationID: order.LocationID, Revision: ref(location.Revision), Terms: policy.Terms, Catalog: policy.Catalog, PO: strings.TrimSpace(order.PO), Review: policy.RequiresReview()}
	var origin string
	if policy.ReverseCharge {
		origin, err = q.CatalogStock().OnlineOrigin(ctx)
		if err != nil {
			return err
		}
	}
	policy.ApplyPolicy(order.purchase, origin, order.Shipping.Country)
	return nil
}
