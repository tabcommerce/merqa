package imports

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"tabcommerce.io/api/internal/modules/orders"
)

const shopAddressFields = `first_name: firstName last_name: lastName address_1: address1 address_2: address2 company city state: provinceCode postcode: zip country: countryCodeV2 phone`
const shopCustomerFields = `firstName lastName createdAt defaultEmailAddress { emailAddress marketingState } defaultAddress { ` + shopAddressFields + ` }`

func shopCustomer(raw json.RawMessage) (shopItem, error) {
	var c struct {
		shopRef
		FirstName, LastName string
		CreatedAt           time.Time
		DefaultEmailAddress struct{ EmailAddress, MarketingState string }
		DefaultAddress      json.RawMessage
	}
	if json.Unmarshal(raw, &c) != nil || c.CreatedAt.IsZero() {
		return nil, sourceFailure(SourceInvalid)
	}
	if c.DefaultEmailAddress.EmailAddress == "" {
		return shopItem{"id": c.id("Customer"), "skip": "missing_email"}, nil
	}
	return shopItem{"id": c.id("Customer"), "first_name": c.FirstName, "last_name": c.LastName, "registered_at": c.CreatedAt.UTC().Format(time.DateTime),
		"email": strings.ToLower(c.DefaultEmailAddress.EmailAddress), "accepts_marketing": c.DefaultEmailAddress.MarketingState == "SUBSCRIBED", "billing": c.DefaultAddress, "shipping": c.DefaultAddress}, nil
}

const shopOrderFields = `name createdAt closedAt cancelledAt displayFinancialStatus displayFulfillmentStatus customer { id }
 billingAddress { ` + shopAddressFields + ` } shippingAddress { ` + shopAddressFields + ` }
 totalPriceSet { shopMoney { amount currencyCode } }
 totalTaxSet { shopMoney { amount } } totalShippingPriceSet { shopMoney { amount } }
 totalDiscountsSet { shopMoney { amount } }
 refunds { createdAt totalRefundedSet { shopMoney { amount } } }
 lineItems(first:50) { pageInfo { hasNextPage endCursor } nodes { ` + shopLineFields + ` } }`
const shopLineFields = `name quantity product { id } variant { id }
 originalTotalSet { shopMoney { amount } } discountedTotalSet(withCodeDiscounts:true) { shopMoney { amount } }
 taxLines { priceSet { shopMoney { amount } } }`

type shopMoney struct {
	ShopMoney struct{ Amount, CurrencyCode string }
}

type shopLine struct {
	Name                                 string
	Quantity                             int
	Product, Variant                     shopRef
	OriginalTotalSet, DiscountedTotalSet shopMoney
	TaxLines                             []struct{ PriceSet shopMoney }
}

func shopOrder(raw json.RawMessage) (shopItem, error) {
	var o struct {
		shopRef
		Name, DisplayFinancialStatus, DisplayFulfillmentStatus               string
		CreatedAt, ClosedAt, CancelledAt                                     time.Time
		Customer                                                             shopRef
		BillingAddress, ShippingAddress                                      json.RawMessage
		TotalPriceSet, TotalTaxSet, TotalShippingPriceSet, TotalDiscountsSet shopMoney
		Refunds                                                              []struct {
			CreatedAt        time.Time
			TotalRefundedSet shopMoney
		}
		LineItems shopConnection[shopLine]
	}
	if json.Unmarshal(raw, &o) != nil || o.Name == "" || o.CreatedAt.IsZero() || o.TotalPriceSet.ShopMoney.Amount == "" || !o.LineItems.complete() {
		return nil, sourceFailure(SourceInvalid)
	}
	status, funds := "pending", "unpaid"
	switch o.DisplayFinancialStatus {
	case "PAID", "PARTIALLY_REFUNDED":
		status, funds = "processing", "paid"
		if o.DisplayFulfillmentStatus == "FULFILLED" {
			status = "completed"
		}
		if o.DisplayFinancialStatus == "PARTIALLY_REFUNDED" {
			funds = "partially_refunded"
		}
	case "REFUNDED":
		status, funds = "refunded", "refunded"
	case "PARTIALLY_PAID":
		funds = "partially_paid"
	case "AUTHORIZED":
		funds = "authorized"
	}
	if !o.CancelledAt.IsZero() {
		status = "cancelled"
	}
	total := o.TotalPriceSet.ShopMoney
	item := shopItem{"id": o.id("Order"), "number": o.Name, "customer_id": o.Customer.id("Customer"), "created_at": o.CreatedAt.UTC().Format(time.DateTime),
		"currency": total.CurrencyCode, "total": total.Amount, "status": status, "funds": funds, "billing": o.BillingAddress, "shipping": o.ShippingAddress}
	for key, value := range map[string]shopMoney{"total_tax": o.TotalTaxSet, "shipping_total": o.TotalShippingPriceSet, "discount_total": o.TotalDiscountsSet} {
		if value.ShopMoney.Amount != "" {
			item[key] = value.ShopMoney.Amount
		}
	}
	if status == "completed" && !o.ClosedAt.IsZero() {
		item["completed_at"] = o.ClosedAt.UTC().Format(time.DateTime)
	}
	var lines, refunds []shopItem
	for _, l := range o.LineItems.Nodes {
		if l.Quantity <= 0 || l.OriginalTotalSet.ShopMoney.Amount == "" || l.DiscountedTotalSet.ShopMoney.Amount == "" {
			return nil, sourceFailure(SourceInvalid)
		}
		var taxes []string
		for _, tax := range l.TaxLines {
			taxes = append(taxes, tax.PriceSet.ShopMoney.Amount)
		}
		lines = append(lines, shopItem{"type": "line_item", "name": l.Name, "qty": l.Quantity, "product_id": l.Product.id("Product"), "variation_id": l.Variant.id("ProductVariant"),
			"line_subtotal": l.OriginalTotalSet.ShopMoney.Amount, "line_total": l.DiscountedTotalSet.ShopMoney.Amount, "line_tax": orders.SumDecimal(taxes...)})
	}
	for _, r := range o.Refunds {
		if r.CreatedAt.IsZero() || r.TotalRefundedSet.ShopMoney.Amount == "" {
			return nil, sourceFailure(SourceInvalid)
		}
		refunds = append(refunds, shopItem{"amount": r.TotalRefundedSet.ShopMoney.Amount, "created_at": r.CreatedAt.UTC().Format(time.DateTime)})
	}
	item["items"], item["refunds"] = lines, refunds
	return item, nil
}

func shopContent(raw json.RawMessage) (shopItem, error) {
	var p struct {
		shopRef
		Title, Handle, Body, Summary string
		Blog                         struct {
			shopRef
			Handle string
		}
		IsPublished bool
	}
	if json.Unmarshal(raw, &p) != nil || p.Title == "" || p.Handle == "" {
		return nil, sourceFailure(SourceInvalid)
	}
	if id := p.id("Blog"); id != 0 {
		return shopItem{"id": id, "title": p.Title, "slug": p.Handle, "type": "blog", "post_status": "publish", "path": "/blogs/" + p.Handle}, nil
	}
	item := shopItem{"id": p.id("Page"), "type": "page", "title": p.Title, "slug": p.Handle, "content": p.Body, "post_status": "draft"}
	if id := p.id("Article"); id != 0 {
		if p.Blog.id("Blog") == 0 || p.Blog.Handle == "" {
			return nil, sourceFailure(SourceInvalid)
		}
		item["id"], item["type"], item["parent_id"], item["excerpt"] = id, "post", p.Blog.id("Blog"), p.Summary
		if p.IsPublished {
			item["path"], item["post_status"] = "/blogs/"+p.Blog.Handle+"/"+p.Handle, "publish"
		}
		return item, nil
	}
	if p.IsPublished {
		item["path"], item["post_status"] = "/pages/"+p.Handle, "publish"
	}
	return item, nil
}

func shopRedirect(raw json.RawMessage) (shopItem, error) {
	var r struct {
		shopRef
		Path, Target string
	}
	if json.Unmarshal(raw, &r) != nil || r.Path == "" || r.Target == "" {
		return nil, sourceFailure(SourceInvalid)
	}
	return shopItem{"id": r.id("UrlRedirect"), "from": r.Path, "to": r.Target, "title": r.Path}, nil
}

// Read long orders to the end before committing any part of the order.
func (m sourceReader) completeOrder(ctx context.Context, raw json.RawMessage) (json.RawMessage, error) {
	var partial struct {
		shopRef
		LineItems shopConnection[json.RawMessage]
	}
	if json.Unmarshal(raw, &partial) != nil || partial.id("Order") == 0 {
		return nil, sourceFailure(SourceInvalid)
	}
	lines := partial.LineItems
	if lines.complete() {
		return raw, nil
	}
	size := len(raw)
	for n := 0; !lines.complete(); n++ {
		cursor := lines.PageInfo.EndCursor
		if cursor == "" || n >= 50 || lines.Nodes == nil || lines.PageInfo.HasNextPage == nil {
			return nil, sourceFailure(SourceInvalid)
		}
		var data struct {
			Order struct {
				LineItems shopConnection[json.RawMessage]
			}
		}
		const query = "query MerqaOrderLines($id: ID!, $after: String!) { order(id: $id) { lineItems(first: 50, after: $after) { pageInfo { hasNextPage endCursor } nodes { " + shopLineFields + " } } } }"
		if err := m.shopQuery(ctx, query, map[string]any{"id": partial.ID, "after": cursor}, &data); err != nil {
			return nil, err
		}
		next := data.Order.LineItems
		if len(next.Nodes) == 0 || next.PageInfo.HasNextPage == nil || next.PageInfo.EndCursor == cursor {
			return nil, sourceFailure(SourceInvalid)
		}
		for _, row := range next.Nodes {
			size += len(row)
		}
		if size > sourcePageBytes {
			return nil, sourceFailure(SourceInvalid)
		}
		lines.Nodes = append(lines.Nodes, next.Nodes...)
		lines.PageInfo = next.PageInfo
	}
	var order map[string]json.RawMessage
	if err := json.Unmarshal(raw, &order); err != nil {
		return nil, sourceFailure(SourceInvalid)
	}
	order["lineItems"], _ = json.Marshal(lines)
	return json.Marshal(order)
}
