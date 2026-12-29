package cart

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"tabcommerce.io/domain/commerce/business"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"tabcommerce.io/domain/commerce/catalogstock"
	"tabcommerce.io/domain/commerce/inventory"
	"tabcommerce.io/domain/commerce/pricing"
	"tabcommerce.io/domain/commerce/pricing/expr"
	"tabcommerce.io/domain/commerce/shipping"
	"tabcommerce.io/domain/storefront/discovery"
	"tabcommerce.io/storefront/internal/modules/markets"
	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
	"tabcommerce.io/storefront/internal/storeapi"
	"tabcommerce.io/storefront/internal/words"
)

const shippingMethod = catalogstock.ShippingMethodPrefix

// priced is a cart line the store sells now, at its unit price in the market's minor units.
type priced struct {
	custom []customization
	line
	giftRule        int64
	row             catalogstock.CartProductsRow
	unit            int64
	compare         *int64
	compareSubtotal *int64
	// owner is the stock owner the line draws from; 0 when its stock is not tracked.
	owner int64
	// most is how many units the line could hold; 0 when nothing limits it.
	most int64
}

// granted is a promotion the cart earned.
type granted struct {
	rule     pricing.PromotionRule
	version  uuid.UUID
	revision int32
	codeID   int64
	occupied []int64
	offer    pricing.PromotionOffer
	// net is what it takes off the merchandise before tax, in minor units.
	net int64
	// shown is what it takes off the merchandise on the basis the cart shows (displayInclusive);
	// gross is the same with tax. Both add up to what the lines show (discountShares).
	shown, gross int64
	// deliveryNet and deliveryTax are what it takes off delivery before tax and off delivery's tax.
	deliveryNet, deliveryTax int64
}

// quote is a priced cart: every amount Go computed for one selection at one instant.
type quote struct {
	catalogUnavailable bool
	locations          []storeapi.BuyerLocation
	purchase           *business.BusinessPurchase
	deposit            *storeapi.CompanyDeposit
	acceptedText       string
	// locale is the language problems are said in.
	locale         string
	displayChoices map[int64][]discovery.DisplayChoice
	// displayTitles are the translated product titles of the shopper's language, by product; a product
	// without one shows its own title (title). Orders keep the merchant's words.
	displayTitles map[int64]string
	shop          catalogstock.NativeShopRow
	market        catalogstock.Market
	decimals      int
	// inclusive is the catalog entry basis; displayInclusive controls the cart presentation.
	inclusive        bool
	displayInclusive bool
	// state is the selection as priced: what the store cannot sell is taken out, quantities fit the stock.
	pointError error
	state      selection
	changed    bool
	// refused names the lines taken out or cut down, by key, with the reason's code.
	refused    map[string]string
	lines      []priced
	problems   []storeapi.Problem
	amounts    pricing.NativeAmounts
	promos     []granted
	shortfalls map[int64]int64
	taxNames   map[int64]string
	// plan routes the tracked lines to stock locations; routed is false when the stock cannot fill them.
	plan          []inventory.Shipment
	routed        bool
	needsShipping bool
	destination   pricing.TaxAddress
	rates         []shipping.NativeQuote
	delivery      *shipping.NativeQuote
	tax, total    int64
	// deliverySavedNet and deliverySavedTax: what the promotions took off the delivery's cost and tax.
	deliverySavedNet, deliverySavedTax int64
}

type quoteInput struct {
	purchase *PurchasePlan
	pickup   bool
	store    uuid.UUID
	sel      markets.Selection
	state    selection
	customer Customer
	checkout uuid.UUID
	// Only reads may preview an incompatible catalog at market prices.
	allowCatalogPreview bool
	// lockStock takes the stock rows FOR UPDATE: the order transaction's read.
	lockStock bool
	now       time.Time
}

func address(a map[string]any, key string) string {
	s, _ := a[key].(string)
	return strings.TrimSpace(s)
}

func taxAddressOf(a map[string]any) pricing.TaxAddress {
	return pricing.TaxAddress{Country: strings.ToUpper(address(a, "country")), State: strings.ToUpper(address(a, "state")), City: address(a, "city"), Postcode: address(a, "postcode")}
}

// roundMicros rounds millionths of a minor unit to minor units, half up.
func roundMicros(n int64) int64 {
	const micro = 1_000_000
	q, r := n/micro, n%micro
	if r < 0 {
		q, r = q-1, r+micro
	}
	if r*2 >= micro {
		q++
	}
	return q
}

func (qt *quote) problem(code, sentence string, args ...any) {
	qt.problems = append(qt.problems, storeapi.Problem{Code: code, Message: words.Say(qt.locale, sentence, args...)})
}

func (qt *quote) refuse(l line, code, sentence string, args ...any) {
	qt.refused[l.Key] = code
	qt.changed = true
	qt.problem(code, sentence, args...)
}

// price computes a cart. It reads through q only, so the caller chooses the
// snapshot: a plain read for a cart page, the order transaction for a submit.
func price(ctx context.Context, q *sqlc.Queries, in quoteInput) (*quote, error) {
	catalog := q.CatalogStock()
	shop, err := catalog.NativeShop(ctx)
	if err != nil {
		return nil, err
	}
	ids := make([]int64, 0, len(in.state.Lines))
	for _, l := range in.state.Lines {
		if !slices.Contains(ids, l.ID) {
			ids = append(ids, l.ID)
		}
	}
	locations, purchase, err := resolveLocation(ctx, q, &in)
	if err != nil {
		return nil, err
	}
	assigned := ""
	if purchase != nil {
		assigned = purchase.Catalog
	}
	market, rows, err := catalogstock.LoadBuyerMarket(ctx, catalog, shop, in.sel.Market.ID, ids, assigned)
	unavailable := assigned != "" && errors.Is(err, catalogstock.ErrUnavailable)
	if unavailable {
		// Match storefront browsing when the selected catalog is unavailable
		// in this market. Keep the choice visible, but never accept a new
		// invalid selection or place an order at the preview price.
		if !in.allowCatalogPreview {
			return nil, errCompanyCatalog
		}
		market, rows, err = catalogstock.LoadMarket(ctx, catalog, shop, in.sel.Market.ID, ids)
		assigned, purchase = "", nil
	}
	if errors.Is(err, catalogstock.ErrUnavailable) {
		return nil, ErrMarket
	}
	if err != nil {
		return nil, err
	}
	if !pricing.NativeScaleSupported(market.Money.Decimals) {
		return nil, fmt.Errorf("cart: %d currency decimals are not supported", market.Money.Decimals)
	}
	out := &quote{locations: locations, purchase: purchase, locale: in.sel.Locale, shop: shop, market: market, decimals: market.Money.Decimals, state: in.state, refused: map[string]string{}, taxNames: map[int64]string{}}
	out.state.Lines = nil
	out.catalogUnavailable = unavailable

	discounts, err := loadDiscountRules(ctx, q, in, out, rows)
	if err != nil {
		return nil, err
	}
	paidIDs := len(ids)
	for _, gift := range discounts.giftIDs {
		if !slices.Contains(ids, gift) {
			ids = append(ids, gift)
		}
	}
	if len(ids) > paidIDs {
		market, _, err = catalogstock.LoadBuyerMarket(ctx, catalog, shop, market.ID, ids, assigned)
		if err != nil {
			return nil, err
		}
		out.market = market
	}

	products := map[int64]catalogstock.CartProductsRow{}
	if len(ids) > 0 {
		found, err := catalog.CartProducts(ctx, ids)
		if err != nil {
			return nil, err
		}
		for _, row := range found {
			products[row.ConcreteID] = row
		}
	}
	var sellable []priced
	for _, l := range in.state.Lines {
		row, ok := products[l.ID]
		if !ok || row.Status != "active" || !row.OnlineStore || row.NeedsVariant {
			out.refuse(l, "item_unavailable", "An item in your cart is no longer available and was removed.")
			continue
		}
		custom, valid := customValues(row.CustomizationFields, l.Customization)
		if !valid {
			out.refuse(l, "customization_unavailable", "Check the required fields and files for this product.")
			continue
		}
		p := priced{line: l, row: row, custom: custom}
		if shop.ManageStockEnabled {
			p.owner = row.OwnerID
		}
		sellable = append(sellable, p)
	}

	// Delivery destination and the shipping policy come first: they decide which locations can fill the cart.
	destination := taxAddressOf(in.state.Shipping)
	if destination.Country == "" {
		destination = taxAddressOf(in.state.Billing)
	}
	out.destination = destination
	policy, err := catalog.ShippingPolicy(ctx, rows)
	if err != nil {
		return nil, err
	}
	policy.WeightUnit = shop.WeightUnit
	policy.Country, policy.State, policy.Money = destination.Country, destination.State, market.Money
	if invalidUSState(destination.Country, destination.State) {
		// An incomplete destination must not exclude stock locations. Keep
		// the cart intact while withholding rates until the state is valid.
		policy.Country, policy.State = "", ""
		policy.Options = nil
		out.problem("invalid_state", "Select a valid state.")
	}
	if in.pickup {
		for _, o := range policy.Options {
			if o.Delivery == "pickup_point" {
				policy.EligiblePickupCarriers = append(policy.EligiblePickupCarriers, o.Carriers...)
			}
		}
	}

	var owners []int64
	for _, p := range sellable {
		if p.owner > 0 && !slices.Contains(owners, p.owner) {
			owners = append(owners, p.owner)
		}
	}
	if shop.ManageStockEnabled {
		for _, variant := range discounts.giftIDs {
			owner := products[variant].OwnerID
			if owner > 0 && !slices.Contains(owners, owner) {
				owners = append(owners, owner)
			}
		}
	}
	stocks, candidates, active, err := catalog.ReadStock(ctx, owners, policy, in.now, in.checkout, in.lockStock)
	if err != nil {
		return nil, err
	}
	// refuse says what happened to a line in the shopper's language, under the name the page gives the product.
	refuse := func(p priced, code, sentence string, args ...any) error {
		names, err := translatedTitles(ctx, q, in.sel, []int64{p.row.ProductID})
		if err != nil {
			return err
		}
		name := cmp.Or(names[p.row.ProductID], p.row.Title)
		out.refuse(p.line, code, sentence, append([]any{name}, args...)...)
		return nil
	}
	left := map[int64]int64{}
	singles := make(map[int64]bool)
	availableLines := sellable[:0]
	quantities := make([]pricing.CatalogQuantity, 0, len(sellable))
	for _, p := range sellable {
		if p.row.Virtual && p.row.Digital && !p.row.Multiple {
			if p.Quantity > 1 || singles[p.ID] {
				if err := refuse(p, "invalid_quantity", "Only one copy of %[1]s can be purchased per order."); err != nil {
					return nil, err
				}
				if singles[p.ID] {
					continue
				}
			}
			singles[p.ID] = true
			p.Quantity = 1
			p.most = 1
		}
		switch {
		case p.owner == 0:
			if p.row.StockStatus == "outofstock" {
				if err := refuse(p, "out_of_stock", "%[1]s is out of stock and was removed from your cart."); err != nil {
					return nil, err
				}
				continue
			}
		case !p.row.BackordersAllowed():
			available, seen := left[p.owner]
			if !seen {
				for _, location := range candidates {
					available += stocks[p.owner].NamedAvailable(location)
				}
				available = min(available, stocks[p.owner].NativeAvailable())
			}
			if stocks[p.owner].Unassigned() > 0 && available < p.Quantity {
				if destination.Country != "" {
					return nil, fmt.Errorf("stock owner %d has %d eligible units and %d unassigned: %w", p.owner, available, stocks[p.owner].Unassigned(), ErrStockUnassigned)
				}
				if !seen {
					available += max(0, stocks[p.owner].Unassigned()-stocks[p.owner].Held[0])
				}
			}
			if available <= 0 {
				// Earlier lines can consume the same stock pool (e.g. two customizations).
				// In that case the product is still for sale outside this cart.
				if seen {
					if err := refuse(p, "insufficient_stock", "There is not enough stock for %[1]s; your cart was updated."); err != nil {
						return nil, err
					}
					continue
				}
				if err := refuse(p, "out_of_stock", "%[1]s is out of stock and was removed from your cart."); err != nil {
					return nil, err
				}
				continue
			}
			if p.most == 0 {
				p.most = min(available, maxQuantity)
			}
			if p.Quantity > available {
				p.Quantity = available
				if err := refuse(p, "insufficient_stock", "Only %[2]d of %[1]s are left; your cart was updated.", available); err != nil {
					return nil, err
				}
			}
			left[p.owner] = available - p.Quantity
		}
		availableLines = append(availableLines, p)
		quantities = append(quantities, pricing.CatalogQuantity{ConcreteID: p.ID, Quantity: p.Quantity})
	}
	// One quote has one market and buyer catalog. Count each concrete item's
	// paid units across customizations after stock limits and before gifts.
	paid, err := pricing.CatalogPaidQuantities(quantities)
	if err != nil {
		return nil, err
	}
	for _, p := range availableLines {
		offer, err := market.Price(p.row.ProductID, p.row.VariantID, p.row.RegularPrice, p.row.SalePrice, paid[p.ID])
		if err != nil {
			return nil, err
		}
		if !offer.Visible {
			if err := refuse(p, "item_unavailable", "%[1]s is not sold in this market and was removed from your cart."); err != nil {
				return nil, err
			}
			continue
		}
		p.unit, p.compare = offer.Unit, offer.CompareAt
		if in.purchase != nil {
			regular, err := market.Price(p.row.ProductID, p.row.VariantID, p.row.RegularPrice, "", paid[p.ID])
			if err != nil {
				return nil, err
			}
			p.unit = purchaseUnit(regular.Unit, offer.Unit, int64(in.purchase.DiscountBPS))
			if !regular.Visible || p.unit == 0 {
				return nil, errPurchaseUnavailable
			}
		}
		out.lines = append(out.lines, p)
		out.state.Lines = append(out.state.Lines, p.line)
		out.needsShipping = out.needsShipping || !p.row.Virtual
	}

	// Tax: the store's whole rate table, matched in Go for the address the store taxes by.
	rules, names, err := catalog.TaxRules(ctx)
	if err != nil {
		return nil, err
	}
	if purchase.Exempt() {
		rules = nil
	}
	if shop.TaxBasedOn != "base" && shop.TaxBasedOn != "billing" && slices.ContainsFunc(rules, func(r pricing.TaxRule) bool {
		return r.State != "" && (r.Country == "" || r.Country == destination.Country)
	}) {
		policy.EligiblePickupCarriers = nil
	}
	out.taxNames = names
	out.inclusive = len(rules) > 0 && shop.PricesIncludeTax
	out.displayInclusive = len(rules) > 0 && market.DisplayCart
	taxAddress := catalogstock.TaxDestination(shop, destination, taxAddressOf(in.state.Billing))
	if destination.Country == "" && taxAddress.Country == shop.BaseCountry && market.DisplayCountry != shop.BaseCountry && shop.TaxBasedOn != "base" {
		taxAddress = pricing.TaxAddress{Country: market.DisplayCountry}
	}
	if len(out.lines) == 0 {
		return out, nil
	}
	// Existing locations can predate the checkout's destination validation.
	if purchase != nil {
		for _, loc := range locations {
			if loc.ID != purchase.LocationID {
				continue
			}
			invalid := func(a map[string]string) bool { return len(a) > 0 && len(business.FixedAddressErrors(a)) > 0 }
			if invalid(loc.BillingAddress) || out.needsShipping && !loc.Flexible && invalid(loc.Address) {
				out.problem("company_address_invalid", "Ask the store to correct this company address or choose another location.")
			}
			break
		}
	}
	baseProblems := len(out.problems)
	facts := catalogstock.SettlementFacts{
		TaxRules: rules, TaxAddress: taxAddress, ShippingTaxClass: shop.ShippingTaxClass, DisplayIncludesTax: market.DisplayCart, Inclusive: out.inclusive,
		Shipping: policy, MarketID: market.ID, Method: in.state.Method,
		Stocks: stocks, Locations: candidates, Active: active,
	}
	if err := out.settle(facts, pricing.PromotionQuote{}); err != nil {
		return nil, err
	}
	if len(discounts.rules) > 0 {
		cart := pricing.DiscountSnapshot{At: in.now, Market: market.ID, Customer: &expr.Customer{Tags: []string{}}, Currency: market.Money.Currency, CustomerTags: []string{}}
		if in.customer.ID > 0 {
			tags, err := q.DiscountCustomerTags(ctx, in.customer.ID)
			if err != nil {
				return nil, err
			}
			if err = json.Unmarshal(tags, &cart.CustomerTags); err != nil {
				return nil, err
			}
			if slices.ContainsFunc(discounts.rules, func(r pricing.DiscountRule) bool { return r.Expression != nil }) {
				history, err := q.DiscountCustomerHistory(ctx, sqlc.DiscountCustomerHistoryParams{Customer: in.customer.ID, QuoteCurrency: market.Money.Currency, ShopCurrency: shop.Currency, QuoteRate: market.Money.Rate, Decimals: int32(market.Money.Decimals)})
				if err != nil {
					return nil, err
				}
				cart.Customer = nil
				if history.Complete {
					cart.Customer = &expr.Customer{LoggedIn: true, Tags: cart.CustomerTags, OrderCount: history.OrderCount, TotalSpentMinor: history.SpentMinor}
				}
			}
		}
		for _, p := range out.lines {
			cart.Lines = append(cart.Lines, pricing.DiscountLine{ProductID: p.row.ProductID, BaseMinor: p.unit * p.Quantity, Quantity: p.Quantity, Variant: p.row.VariantID, Vendor: p.row.Vendor, ProductTags: p.row.ProductTags})
		}
		cart.ActionFacts.Zone = destination.Country
		if out.delivery != nil {
			cart.ShippingMinor = out.total - out.amounts.Total
			cart.ActionFacts.Method = shippingMethod + strconv.FormatInt(out.delivery.OptionID, 10)
		}
		gifts, err := discountGiftStock(&cart, discounts.giftIDs, products, out, stocks, candidates)
		if err != nil {
			return nil, err
		}
		// Give each alternative a private set of merchandise, promotions, rates
		// and shipments. Only the winning expanded quote becomes checkout state.
		trial := func(action pricing.ActionQuote) (*quote, error) {
			candidate := *out
			candidate.lines = slices.Clone(out.lines)
			candidate.problems = slices.Clone(out.problems[:baseProblems])
			candidate.plan = nil
			for _, l := range action.Cart.Lines[len(cart.Lines):] {
				gift := gifts[l.Variant]
				gift.Quantity = l.Quantity
				candidate.lines = append(candidate.lines, gift)
			}
			for rule, index := range action.GiftLines {
				candidate.lines[index].giftRule = rule
				candidate.lines[index].Key = "gift:" + strconv.FormatInt(rule, 10)
			}
			promotions := pricing.AllocatedPromotions(action.Allocations)
			for i, a := range action.Allocations {
				row := discounts.details[a.RuleID]
				d := row.CommerceDiscount
				offer := promotions.Applied[i]
				var code string
				if len(row.Codes) > 0 {
					code = row.Codes[0]
				}
				version := uuid.NewSHA1(in.store, []byte(fmt.Sprintf("discount/%d/%d", d.ID, d.Revision)))
				candidate.promos = append(candidate.promos, granted{rule: pricing.PromotionRule{PromotionCandidate: pricing.PromotionCandidate{ID: d.ID, Method: d.Method, Currency: cart.Currency}, Title: d.Title, Code: code}, offer: offer, version: version, revision: d.Revision, codeID: row.CodeID, occupied: action.Occupied[d.ID]})
			}
			err := candidate.settle(facts, promotions)
			return &candidate, err
		}
		winner, err := pricing.QuoteDiscountCartContext(ctx, cart, discounts.rules, func(action pricing.ActionQuote) (int64, error) {
			candidate, err := trial(action)
			if err != nil {
				return 0, err
			}
			return candidate.total, nil
		})
		if err != nil {
			return nil, err
		}
		if len(winner.Allocations) > 0 {
			out, err = trial(winner)
			if err != nil {
				return nil, err
			}
		}
		out.shortfalls = winner.Shortfalls
		for _, rule := range discounts.rules {
			if missing := winner.Shortfalls[rule.ID]; missing > 0 {
				unit := gifts[rule.Definition.GiftVariant()].unit
				if unit > 0 && missing > math.MaxInt64/unit {
					return nil, fmt.Errorf("gift shortfall value overflow")
				}
				out.problems = append(out.problems, storeapi.Problem{Code: "gift_shortfall", Message: discounts.details[rule.ID].CommerceDiscount.Title + ": " + words.Say(in.sel.Locale, "There are fewer gifts available than requested. You can still check out."), Params: &storeapi.ShortfallValue{AmountMinor: missing * unit, Currency: cart.Currency, CurrencyDecimals: out.market.Money.Decimals}})
			}
		}
	}
	for i, p := range out.lines {
		if p.compare == nil {
			continue
		}
		was := *p.compare * p.Quantity
		if p.row.TaxStatus == "taxable" && out.inclusive != out.displayInclusive {
			was, err = catalogstock.DisplayAmount(*p.compare, p.Quantity, out.inclusive, out.displayInclusive, out.decimals, taxAddress, p.row.TaxClass, rules)
			if err != nil {
				return nil, err
			}
		}
		out.lines[i].compareSubtotal = &was
	}
	shown, err := out.discountShares(out.displayInclusive)
	if err != nil {
		return nil, err
	}
	gross, err := out.discountShares(true)
	if err != nil {
		return nil, err
	}
	// What the delivery lost goes to the promotions that discount delivery, in the proportion of their offers.
	offers := make([]int64, len(out.promos))
	for i, p := range out.promos {
		offers[i] = p.offer.ShippingMinor
	}
	deliveryNet, err := pricing.ApportionMinor(max(out.deliverySavedNet, 0), offers)
	if err != nil {
		return nil, err
	}
	deliveryTax, err := pricing.ApportionMinor(max(out.deliverySavedTax, 0), offers)
	if err != nil {
		return nil, err
	}
	for i := range out.promos {
		out.promos[i].shown, out.promos[i].gross = shown[i], gross[i]
		out.promos[i].deliveryNet, out.promos[i].deliveryTax = deliveryNet[i], deliveryTax[i]
	}
	method := ""
	if out.delivery != nil {
		method = shippingMethod + strconv.FormatInt(out.delivery.OptionID, 10)
	} else if out.needsShipping && destination.Country != "" && out.routed {
		out.problem("no_shipping", "We can't deliver to this address. Choose another address.")
	}
	if p := out.state.Point; p != nil {
		out.pointError = out.validatePoint(method, p, in.now, rules)
	}
	if out.pointError != nil {
		out.state.Point = nil
		out.changed = true
	}
	if method != out.state.Method {
		out.state.Method, out.changed = method, true
	}
	if purchase != nil && purchase.DepositPercent > 0 {
		base := out.total
		if purchase.Review {
			base = out.amounts.MerchandiseNet
		}
		if amount := purchase.FreezeDeposit(out.total, base, out.decimals); amount > 0 {
			out.deposit = &storeapi.CompanyDeposit{Percent: purchase.DepositPercent, Amount: amount, Balance: out.total - amount, Terms: purchase.Terms}
		}
	}
	return out, nil
}

func (out *quote) settle(f catalogstock.SettlementFacts, promotions pricing.PromotionQuote) error {
	lines := make([]catalogstock.SettlementLine, len(out.lines))
	for i, p := range out.lines {
		lines[i] = catalogstock.SettlementLine{Key: p.Key, Row: p.row, Owner: p.owner, Quantity: p.Quantity, Price: pricing.NativeLine{UnitMinor: p.unit, Quantity: p.Quantity}}
	}
	r, err := f.Settle(lines, promotions)
	if err != nil {
		return err
	}
	out.amounts, out.tax, out.total = r.Amounts, r.Tax, r.Total
	out.plan, out.routed, out.needsShipping = r.Plan, r.Routed, r.NeedsShipping
	out.rates, out.delivery = r.Rates, r.Delivery
	out.deliverySavedNet, out.deliverySavedTax = r.DeliverySavedNet, r.DeliverySavedTax
	if !r.Routed {
		out.problem("out_of_stock", "Some items in your cart can't be delivered from our stock right now.")
	}
	for i := range out.promos {
		out.promos[i].net = r.Net[out.promos[i].rule.ID]
	}
	return nil
}

type discountRules struct {
	rules   []pricing.DiscountRule
	details map[int64]sqlc.NativeDiscountRulesRow
	giftIDs []int64
}

func loadDiscountRules(ctx context.Context, q *sqlc.Queries, in quoteInput, out *quote, rows []markets.Row) (discountRules, error) {
	if in.purchase != nil || len(in.state.Lines) == 0 {
		return discountRules{}, nil
	}
	parents := map[string]string{}
	for _, r := range rows {
		parents[r.ID] = r.ParentID
	}
	var path []string
	for id := out.market.ID; id != "" && len(path) <= len(rows); id = parents[id] {
		path = append(path, id)
	}
	codes := make([]string, len(in.state.Codes))
	for i, code := range in.state.Codes {
		codes[i] = strings.ToLower(code)
	}
	published, err := q.NativeDiscountRules(ctx, sqlc.NativeDiscountRulesParams{At: pgtype.Timestamptz{Time: in.now, Valid: true}, BuyerID: in.customer.ID, BillingEmail: address(in.state.Billing, "email"), MarketPath: path, Codes: codes, Currency: out.market.Money.Currency})
	if err != nil {
		return discountRules{}, err
	}
	if len(published) > 1000 {
		return discountRules{}, pricing.ErrPromotionFacts
	}
	var giftIDs []int64
	known := map[string]bool{}
	details := map[int64]sqlc.NativeDiscountRulesRow{}
	rules := make([]pricing.DiscountRule, 0, len(published))

	for _, row := range published {
		d := row.CommerceDiscount
		plan, err := pricing.CompileDefinition(d.Definition)
		if err != nil {
			return discountRules{}, err
		}
		if id := plan.GiftVariant(); id > 0 && !slices.Contains(giftIDs, id) {
			giftIDs = append(giftIDs, id)
		}
		var expression *string
		if d.Expression.Valid {
			expression = &d.Expression.String
		}
		rules = append(rules, pricing.DiscountRule{Expression: expression, ID: d.ID, Revision: d.Revision, Priority: d.Priority, Method: d.Method, Combinable: d.Combinable, ExclusiveGroup: d.ExclusiveGroup.String, CapMinor: d.CapMinor.Int64, Definition: plan})
		for _, code := range row.Codes {
			known[strings.ToLower(code)] = true
		}
		details[d.ID] = row
	}
	for _, code := range codes {
		if !known[code] {
			out.refused["code:"+code] = "coupon_invalid"
		}
	}
	return discountRules{rules: rules, details: details, giftIDs: giftIDs}, nil
}

// Stock belongs to the inventory owner, which can be a parent shared by several variants.
func discountGiftStock(cart *pricing.DiscountSnapshot, ids []int64, products map[int64]catalogstock.CartProductsRow, out *quote, stocks map[int64]inventory.Stock, locations []int64) (map[int64]priced, error) {
	gifts := make(map[int64]priced, len(ids))
	cart.ActionFacts.Gifts = make(map[int64]pricing.PromotionGiftStock, len(ids))
	cart.ActionFacts.GiftOwners = make(map[int64]int64, len(ids))
	paid := map[int64]int64{}
	for _, p := range out.lines {
		paid[p.owner] += p.Quantity
	}
	for _, id := range ids {
		r := products[id]
		gift, err := catalogstock.ResolveGift(out.market, out.shop.ManageStockEnabled, id, r, stocks, locations, paid)
		if err != nil {
			return nil, err
		}
		cart.ActionFacts.Gifts[id] = gift.Stock
		if gift.Owner != 0 {
			cart.ActionFacts.GiftOwners[id] = gift.Owner
		}
		if gift.Visible {
			gifts[id] = priced{line: line{ID: id}, row: r, unit: gift.Stock.UnitMinor, compare: gift.CompareAt, owner: gift.Owner}
		}
	}
	return gifts, nil
}

func resolveLocation(ctx context.Context, q *sqlc.Queries, in *quoteInput) ([]storeapi.BuyerLocation, *business.BusinessPurchase, error) {
	if in.customer.ID <= 0 {
		if in.state.LocationID != "" {
			return nil, nil, errCompanyLocation
		}
		return nil, nil, nil
	}
	buyer := strconv.FormatInt(in.customer.ID, 10)
	rows, err := q.BuyerLocations(ctx, buyer)
	if err != nil {
		return nil, nil, err
	}
	var options []storeapi.BuyerLocation
	var picked *business.BusinessPurchase
	var selectedPolicy business.LocationPolicy
	for _, r := range rows {
		var policy business.LocationPolicy
		if err := json.Unmarshal(r.Purchasing, &policy); err != nil {
			return nil, nil, err
		}
		if role := policy.Buyers[buyer]; role != "ordering" && role != "admin" {
			continue
		}
		item := storeapi.BuyerLocation{ID: strconv.FormatInt(r.ID, 10), Name: r.Location, Company: r.Company, Revision: strconv.FormatInt(r.Revision, 10), Address: policy.Address, Terms: policy.Terms, Review: policy.RequiresReview(), Flexible: policy.Flexible, DepositPercent: policy.DepositPercent}
		if err := json.Unmarshal(r.BillingAddress, &item.BillingAddress); err != nil {
			return nil, nil, err
		}
		options = append(options, item)
		if item.ID != in.state.LocationID {
			continue
		}
		if in.state.Buyer != 0 && in.state.Buyer != in.customer.ID {
			return nil, nil, errCompanyLocation
		}
		// A choice from the cart carries only the location ID. Start even a
		// flexible location at its own destination, then honor buyer edits.
		useDefaultAddress := in.state.Buyer == 0 && in.state.Shipping == nil
		in.state.Buyer = in.customer.ID
		picked = &business.BusinessPurchase{LocationID: item.ID, Location: item.Name, Revision: item.Revision, Company: item.Company, Terms: item.Terms, Catalog: policy.Catalog, Review: item.Review}
		if len(item.Address) > 0 && (!policy.Flexible || useDefaultAddress) {
			if in.state.Point != nil {
				return nil, nil, errCompanyLocation
			}
			in.state.Shipping = map[string]any{"company": item.Company, "first_name": address(in.state.Shipping, "first_name"), "last_name": address(in.state.Shipping, "last_name"), "phone": address(in.state.Shipping, "phone")}
			for k, v := range policy.Address {
				in.state.Shipping[k] = v
			}
		}
		if len(item.BillingAddress) > 0 {
			billing := map[string]any{"company": item.Company}
			for _, k := range []string{"email", "phone", "first_name", "last_name"} {
				billing[k] = address(in.state.Billing, k)
			}
			for k, v := range item.BillingAddress {
				billing[k] = v
			}
			in.state.Billing = billing
		}
		selectedPolicy = policy
	}
	if picked != nil {
		var origin string
		if selectedPolicy.ReverseCharge {
			origin, err = q.CatalogStock().OnlineOrigin(ctx)
			if err != nil {
				return nil, nil, err
			}
		}
		selectedPolicy.ApplyPolicy(picked, origin, address(in.state.Shipping, "country"))
	}
	if picked == nil && in.state.LocationID != "" {
		if in.lockStock || in.state.Buyer == 0 {
			return nil, nil, errCompanyLocation
		}
		in.state.selectLocation("")
	}
	return options, picked, nil
}
