package orders

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/commerce/business"
	"tabcommerce.io/domain/commerce/catalogstock"
	"tabcommerce.io/domain/commerce/inventory"
	"tabcommerce.io/domain/commerce/pricing"
	"tabcommerce.io/domain/commerce/shipping"
	"tabcommerce.io/domain/downloads"
	"tabcommerce.io/domain/platformevents"
	"tabcommerce.io/platform/db"
)

// A manual order is one the merchant writes in the Admin: a draft
// (checkout-draft, which takes no stock and can be rewritten) or a pending
// order, which is priced by the store's own tax rules, takes its stock the way
// checkout does and waits for payment. It is written whole in one transaction
// with its receipt, so one key makes one order.

var ErrManualInvalid = errors.New("choose products, an unpaid order status and a valid operation key; reload an existing draft before saving")

type ManualLine struct {
	ProductID   int64 `json:"product_id" minimum:"1"`
	VariationID int64 `json:"variation_id" minimum:"0"`
	Quantity    int   `json:"quantity" minimum:"1" maximum:"10000"`
}
type ManualCoupon struct {
	Code string `json:"code" minLength:"1" maxLength:"100"`
}

var manualMoney = regexp.MustCompile(`^[0-9]{1,10}(\.[0-9]{1,4})?$`)

type ManualShippingLine struct {
	MethodTitle string `json:"method_title" minLength:"1" maxLength:"200"`
	Amount      string `json:"amount" pattern:"^[0-9]{1,10}([.][0-9]{1,4})?$" doc:"Shipping charge before tax in order currency"`
	Tax         string `json:"tax,omitempty" pattern:"^[0-9]{1,10}([.][0-9]{1,4})?$" doc:"Absolute shipping tax in order currency. Omit it and the charge is taxed by the store's shipping tax rates for the order's tax address, as the checkout taxes shipping; a stated tax is kept unless the company is exempt."`
}

// ManualShippingQuote asks what tax a shipping charge would carry on the order being written.
type ManualShippingQuote struct {
	LocationID string       `json:"company_location_id,omitempty" pattern:"^[1-9][0-9]{0,18}$"`
	CustomerID string       `json:"customer_id,omitempty" pattern:"^[1-9][0-9]{0,18}$"`
	Amount     string       `json:"amount" pattern:"^[0-9]{1,10}([.][0-9]{1,4})?$" doc:"Shipping charge before tax in the store currency"`
	Billing    OrderAddress `json:"billing"`
	Shipping   OrderAddress `json:"shipping"`
	LineItems  []ManualLine `json:"line_items" maxItems:"100" doc:"The order's items so far; their tax class decides the shipping class when the store inherits it"`
}

// ManualShippingTax is the tax a manual shipping charge carries.
type ManualShippingTax struct {
	Currency string                  `json:"currency"`
	Amount   string                  `json:"amount" doc:"The charge before tax"`
	Tax      string                  `json:"tax" doc:"The shipping tax the order will record for this charge"`
	Total    string                  `json:"total" doc:"The charge with its tax"`
	Rates    []ManualShippingTaxRate `json:"rates" doc:"The store's shipping tax rates for the order's tax address; empty when the charge is not taxed"`
}
type ManualShippingTaxRate struct {
	Name string `json:"name"`
	Rate string `json:"rate" doc:"Percentage, e.g. 19 or 7.25"`
	Tax  string `json:"tax"`
}

type ManualOrder struct {
	LocationID    string `json:"company_location_id,omitempty" pattern:"^[1-9][0-9]{0,18}$"`
	PO            string `json:"purchase_order,omitempty" maxLength:"100"`
	purchase      *business.BusinessPurchase
	fixedShipping bool
	Status        string                `json:"status" enum:"pending,checkout-draft"`
	CustomerID    int64                 `json:"customer_id" minimum:"0"`
	Billing       OrderAddress          `json:"billing"`
	Shipping      OrderAddress          `json:"shipping"`
	CustomerNote  string                `json:"customer_note" maxLength:"5000"`
	LineItems     []ManualLine          `json:"line_items" minItems:"1" maxItems:"100"`
	ShippingLines *[]ManualShippingLine `json:"shipping_lines,omitempty" maxItems:"20" doc:"Replace shipping lines; omit to keep a draft's charges, taxed again when the save changes the address the store taxes the order by"`
	CouponLines   []ManualCoupon        `json:"coupon_lines" maxItems:"20"`
}
type ManualInput struct {
	Key             string      `json:"key" format:"uuid"`
	ID              int64       `json:"id" minimum:"0"`
	ExpectedVersion string      `json:"expected_version" maxLength:"64"`
	Order           ManualOrder `json:"order"`
}
type ManualOutcome struct {
	ID      int64  `json:"id"`
	Status  string `json:"status" enum:"saved,failed,unknown"`
	Message string `json:"message"`
}
type ManualDraft struct {
	ID      int64       `json:"id"`
	Version string      `json:"version"`
	Order   ManualOrder `json:"order"`
}

// failure is a manual order the store declines: nothing was written and the message says why.
type failure string

func (f failure) Error() string { return string(f) }

// taxRelease names the tax matching rules the store's rate table is read with.
const taxRelease = "11.3.1"

func taxClass(slug string) string {
	if slug == "standard" {
		return ""
	}
	return slug
}

// percentE4 reads a percentage ("7.25") as ten-thousandths of a percent.
func percentE4(rate string) (int64, bool) {
	r, ok := new(big.Rat).SetString(rate)
	if !ok || r.Sign() < 0 {
		return 0, false
	}
	r.Mul(r, big.NewRat(10000, 1))
	if !r.IsInt() || !r.Num().IsInt64() || r.Num().Int64() > 1_000_000 {
		return 0, false
	}
	return r.Num().Int64(), true
}

func patterns(raw string) []string {
	var out []string
	for _, p := range strings.Split(raw, ";") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func taxAddress(a OrderAddress) pricing.TaxAddress {
	return pricing.TaxAddress{Country: strings.ToUpper(a.Country), State: strings.ToUpper(a.State), City: a.City, Postcode: a.Postcode}
}

// item is one line of a manual order as the catalog resolves it.
type item struct {
	row      sqlc.AdminOrderProductsRow
	quantity int64
	unit     int64 // minor units
	rates    []pricing.NativeRate
}

func (it item) name() string {
	if it.row.VariantTitle != "" {
		return it.row.Title + " - " + it.row.VariantTitle
	}
	return it.row.Title
}

// priced is a manual order ready to write.
type priced struct {
	settings sqlc.AdminOrderSettingsRow
	items    []item
	amounts  pricing.NativeAmounts
	taxNames map[int64]string
	// shippingRates tax a shipping charge on this order: the store's shipping rates for its tax address.
	shippingRates []pricing.NativeRate
	// taxedAt is the address the store taxes this order by.
	taxedAt pricing.TaxAddress
}

// taxation reads the store's tax rules and the address it taxes this order by: the billing address, its
// own, or where the order ships.
func (p *priced) taxation(ctx context.Context, q *sqlc.Queries, billing, shipTo OrderAddress) ([]pricing.TaxRule, pricing.TaxAddress, error) {
	taxRows, err := q.AdminOrderTaxRates(ctx)
	if err != nil {
		return nil, pricing.TaxAddress{}, err
	}
	p.taxNames = map[int64]string{}
	rules := make([]pricing.TaxRule, 0, len(taxRows))
	for _, r := range taxRows {
		e4, ok := percentE4(r.Rate)
		if !ok {
			return nil, pricing.TaxAddress{}, failure("Tax rate " + ref(r.ID) + " is not a percentage.")
		}
		rules = append(rules, pricing.TaxRule{Rate: pricing.NativeRate{ID: r.ID, PercentE4: e4, Compound: r.Compound}, Class: taxClass(r.TaxClass), Country: r.CountryCode,
			State: r.StateCode, Priority: max(int(r.Priority), 1), Shipping: r.Shipping, Postcodes: patterns(r.PostcodePattern), Cities: patterns(r.CityPattern)})
		p.taxNames[r.ID] = r.Name
	}
	return rules, p.taxedBy(billing, shipTo), nil
}

// taxedBy is the address the store taxes an order with these addresses by.
func (p *priced) taxedBy(billing, shipTo OrderAddress) pricing.TaxAddress {
	address := pricing.TaxAddress{Country: strings.ToUpper(p.settings.BaseCountry), State: strings.ToUpper(p.settings.BaseState), City: p.settings.BaseCity, Postcode: p.settings.BasePostcode}
	switch p.settings.TaxBasedOn {
	case "billing":
		if a := taxAddress(billing); a.Country != "" {
			address = a
		}
	case "base":
	default:
		if a := taxAddress(shipTo); a.Country != "" {
			address = a
		} else if a := taxAddress(billing); a.Country != "" {
			address = a
		}
	}
	return address
}

// shippingTaxRates are the rates the checkout would tax this order's shipping at (shipping.md "Tax").
func (p *priced) shippingTaxRates(rules []pricing.TaxRule, address pricing.TaxAddress) ([]pricing.NativeRate, error) {
	if len(rules) == 0 {
		return nil, nil
	}
	var classes []string
	for _, it := range p.items {
		if it.row.TaxStatus == "taxable" {
			classes = append(classes, taxClass(it.row.TaxClass))
		}
	}
	return catalogstock.ShippingTaxRates(p.settings.ShippingTaxClass, classes, address, rules)
}

// shownWithTax is the basis the order's customer reads it on (orders.prices_include_tax): the one the store shows a
// cart on, as for an order placed at the checkout. The basis the catalog's prices are entered in only prices it.
func (p priced) shownWithTax() bool {
	return catalogstock.StoreCartShownWithTax(p.settings.CheckoutSettings, p.settings.BaseCountry, p.settings.PricesIncludeTax)
}

// Resolve current availability and stock ownership independently of today's prices.
// Checkout quotes already have a currency, exchange rate and priced lines.
func manualItems(ctx context.Context, q *sqlc.Queries, in ManualOrder, manageStock bool) ([]item, error) {
	type want struct {
		ProductID int64 `json:"product_id"`
		VariantID int64 `json:"variant_id"`
	}
	wanted := make([]want, 0, len(in.LineItems))
	for _, l := range in.LineItems {
		wanted = append(wanted, want{l.ProductID, l.VariationID})
	}
	raw, err := json.Marshal(wanted)
	if err != nil {
		return nil, err
	}
	rows, err := q.AdminOrderProducts(ctx, raw)
	if err != nil {
		return nil, err
	}
	catalog := map[want]sqlc.AdminOrderProductsRow{}
	for _, r := range rows {
		catalog[want{r.WantedProductID, r.WantedVariantID}] = r
	}
	items := make([]item, 0, len(in.LineItems))
	single := make(map[want]bool)
	for _, l := range in.LineItems {
		key := want{l.ProductID, l.VariationID}
		row, found := catalog[key]
		switch {
		case !found:
			return nil, failure("Product " + ref(l.ProductID) + " is not in the catalog.")
		case l.VariationID > 0 && !row.VariantFound:
			return nil, failure(row.Title + " has no such variant.")
		case l.VariationID == 0 && row.ProductKind == "variable":
			return nil, failure("Choose a variant of " + row.Title + ".")
		}
		if !manageStock {
			row.OwnerID = 0
		}
		it := item{row: row, quantity: int64(l.Quantity)}
		if row.Virtual && row.SingleDownload {
			if l.Quantity > 1 || single[key] {
				return nil, failure(it.name() + " is limited to one per order. Set the quantity to 1 and remove duplicate lines.")
			}
			single[key] = true
		}
		items = append(items, it)
	}
	return items, nil
}

// price resolves the order's items from the catalog and prices them with the store's tax rules.
func price(ctx context.Context, q *sqlc.Queries, store uuid.UUID, in ManualOrder) (priced, error) {
	var out priced
	var err error
	if out.settings, err = q.AdminOrderSettings(ctx); err != nil {
		return out, err
	}
	decimals := int(out.settings.PriceDecimals)
	if !pricing.NativeScaleSupported(decimals) {
		return out, failure("This store's currency cannot be priced here.")
	}
	out.items, err = manualItems(ctx, q, in, out.settings.ManageStockEnabled)
	if err != nil {
		return out, err
	}
	var market catalogstock.Market
	if in.purchase != nil && len(in.purchase.CatalogIDs) > 0 {
		current := q.CatalogStock()
		shop, e := current.NativeShop(ctx)
		if e != nil {
			return out, e
		}
		market, _, e = catalogstock.LoadBuyerCatalogs(ctx, current, shop, "", nil, in.purchase.CatalogIDs)
		if e != nil || market.Money.Currency != out.settings.Currency || market.Money.Decimals != decimals {
			return out, failure("The company catalog must be available in the store currency.")
		}
	}
	for i, l := range in.LineItems {
		it := &out.items[i]
		row := it.row
		// A sale price below the regular one is what the item sells for.
		unit := row.RegularPrice
		if row.SalePrice != "" && (unit == "" || rat(row.SalePrice).Cmp(rat(unit)) < 0) {
			unit = row.SalePrice
		}
		if in.purchase != nil && len(in.purchase.CatalogIDs) > 0 {
			offer, e := market.Price(l.ProductID, l.VariationID, row.RegularPrice, row.SalePrice, int64(l.Quantity))
			if e != nil || !offer.Visible {
				return out, failure("The selected product is not available to this location.")
			}
			unit = decimal(scaled(offer.Unit, decimals))
		}
		whole := false
		if it.unit, whole = minor(unit, decimals); unit == "" || !whole || it.unit < 0 {
			return out, failure(it.name() + " has no price in " + out.settings.Currency + ".")
		}
	}

	rules, address, err := out.taxation(ctx, q, in.Billing, in.Shipping)
	if err != nil {
		return out, err
	}
	if in.purchase.Exempt() {
		rules = nil
	}
	taxed := len(rules) > 0
	cart := pricing.NativeCart{MarketDecimals: &decimals, Inclusive: taxed && out.settings.PricesIncludeTax}
	for i := range out.items {
		it := &out.items[i]
		if taxed && it.row.TaxStatus == "taxable" {
			if it.rates, err = pricing.MatchNativeTaxRates(taxRelease, address, taxClass(it.row.TaxClass), rules, false); err != nil {
				return out, err
			}
		}
		cart.Lines = append(cart.Lines, pricing.NativeLine{UnitMinor: it.unit, Quantity: it.quantity, Rates: it.rates})
	}
	out.taxedAt = address
	if out.shippingRates, err = out.shippingTaxRates(rules, address); err != nil {
		return out, err
	}
	if out.amounts, err = pricing.PriceNative(cart); err != nil {
		return out, failure("These items cannot be priced: " + err.Error())
	}
	return out, nil
}

type plannedRow struct {
	Position   int   `json:"position"`
	LineID     int64 `json:"line_id"`
	OwnerID    int64 `json:"owner_id"`
	LocationID int64 `json:"location_id"`
	Quantity   int64 `json:"quantity"`
	Backorder  bool  `json:"backorder"`
	line       int
}

// reserve takes the order's tracked stock the way checkout does: the balances are locked, routed over
// the store's locations in rank order and decremented conditionally. It answers the fulfilment plan
// (by line position), what each line took out of stock and the balance changes to journal.
func (s *Service) reserve(ctx context.Context, tx pgx.Tx, q *sqlc.Queries, items []item) ([]plannedRow, map[int]int64, []movement, error) {
	deducted := map[int]int64{}
	var plan []plannedRow
	var tracked []inventory.RouteLine
	var ids []int64
	for i, it := range items {
		if it.row.OwnerID > 0 {
			tracked = append(tracked, inventory.RouteLine{Key: strconv.Itoa(i), OwnerID: it.row.OwnerID, Quantity: it.quantity, Backorders: it.row.Backorders != "no"})
			ids = append(ids, it.row.OwnerID)
		}
	}
	var moves []movement
	if len(tracked) > 0 {
		if err := lockInventoryForWrite(ctx, q); err != nil {
			return nil, nil, nil, err
		}
		stocks, candidates, active, err := catalogstock.New(tx).ReadStock(ctx, ids, shipping.NativeRequest{}, s.now(), uuid.Nil, true)
		if err != nil {
			return nil, nil, nil, err
		}
		routed, ok := inventory.Route(tracked, stocks, candidates, active)
		if !ok {
			return nil, nil, nil, failure("There is not enough stock for these items.")
		}
		var wanted []units
		for _, shipment := range routed {
			for _, l := range shipment.Lines {
				i, _ := strconv.Atoi(l.Key)
				plan = append(plan, plannedRow{OwnerID: l.OwnerID, LocationID: shipment.LocationID, Quantity: l.Quantity, Backorder: l.Backorder, line: i})
				if l.Backorder {
					continue
				}
				if shipment.LocationID <= 0 {
					return nil, nil, nil, failure("There is not enough stock at the store's locations for these items.")
				}
				wanted = add(wanted, l.OwnerID, shipment.LocationID, l.Quantity)
				deducted[i] += l.Quantity
			}
		}
		if len(wanted) > 0 {
			raw, err := json.Marshal(wanted)
			if err != nil {
				return nil, nil, nil, err
			}
			rows, err := q.AdminDecrementStock(ctx, raw)
			if platformdb.Raised(err, "named stock belongs to an active checkout") {
				return nil, nil, nil, failure("An active checkout holds stock needed for these items.")
			}
			if err != nil {
				return nil, nil, nil, err
			}
			if len(rows) != len(wanted) {
				return nil, nil, nil, failure("There is not enough stock for these items.")
			}
			for _, r := range rows {
				moves = append(moves, movement{Owner: r.OwnerID, Location: r.LocationID, Before: r.BeforeBalance, After: r.AfterBalance, Delta: r.AfterBalance - r.BeforeBalance})
			}
		}
	}
	// Untracked lines have no location yet.
	for i, it := range items {
		if it.row.OwnerID == 0 && !it.row.Virtual {
			plan = append(plan, plannedRow{Quantity: it.quantity, line: i})
		}
	}
	return plan, deducted, moves, nil
}

func validManual(in ManualInput) bool {
	if _, err := uuid.Parse(in.Key); err != nil || in.ID < 0 || (in.ID > 0 && len(in.ExpectedVersion) != 64) || (in.Order.Status != "pending" && in.Order.Status != "checkout-draft") ||
		len(in.Order.LineItems) < 1 || len(in.Order.LineItems) > 100 || utf8.RuneCountInString(in.Order.CustomerNote) > 5000 || in.Order.CustomerID < 0 {
		return false
	}
	for _, item := range in.Order.LineItems {
		if item.ProductID < 1 || item.VariationID < 0 || item.Quantity < 1 || item.Quantity > 10000 {
			return false
		}
	}
	if in.Order.ShippingLines != nil {
		if len(*in.Order.ShippingLines) > 20 {
			return false
		}
		for _, line := range *in.Order.ShippingLines {
			if strings.TrimSpace(line.MethodTitle) == "" || utf8.RuneCountInString(line.MethodTitle) > 200 || !manualMoney.MatchString(line.Amount) || (line.Tax != "" && !manualMoney.MatchString(line.Tax)) {
				return false
			}
		}
	}
	return true
}

const manualSave = "order.manual_save"

// SaveManual writes a manual order or rewrites a draft. A request the store declines answers failed
// with the reason and writes nothing; a repeat of the same key answers the order it made.
func (s *Service) SaveManual(ctx context.Context, actor audit.Actor, in ManualInput) (ManualOutcome, error) {
	if !validManual(in) {
		return ManualOutcome{}, ErrManualInvalid
	}
	out := ManualOutcome{ID: in.ID, Status: "saved"}
	err := pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		id, err := s.saveManual(ctx, tx, actor.StoreID, in)
		out.ID = max(id, in.ID)
		return err
	})
	var declined failure
	var refusal *Refusal
	auditErr := err
	switch {
	case err == nil:
	case errors.As(err, &declined):
		out = ManualOutcome{ID: in.ID, Status: "failed", Message: string(declined)}
	case errors.As(err, &refusal):
		out = ManualOutcome{ID: in.ID, Status: "failed", Message: refusal.Message}
	case errors.Is(err, ErrNotFound):
		out = ManualOutcome{ID: in.ID, Status: "failed", Message: "This draft no longer exists."}
	default:
		out = ManualOutcome{ID: in.ID, Status: "unknown", Message: "The store did not confirm the order. Recheck using the same operation."}
	}
	s.audit(ctx, actor, audit.Write{Action: "order.manual_save", ResourceType: "order", ResourceID: ref(out.ID),
		Request: map[string]any{"operation_key": in.Key, "status": in.Order.Status, "items": len(in.Order.LineItems)}, After: map[string]any{"id": out.ID, "status": out.Status}}, auditErr)
	if errors.Is(err, errInventoryLocked) {
		return ManualOutcome{}, err
	}
	return out, nil
}

func (s *Service) saveManual(ctx context.Context, tx pgx.Tx, store uuid.UUID, in ManualInput) (int64, error) {
	q := sqlc.New(tx)
	key, want := uuid.NewSHA1(keySpace, []byte(manualSave+"\x00"+in.Key)), digest(in)
	first, err := q.AdminOrderReceipt(ctx, key)
	if err == nil {
		if string(first.IntentDigest) != string(want) {
			return 0, errKeyReused()
		}
		return first.OrderID, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return 0, err
	}
	var draft *record
	if in.ID > 0 {
		if _, err := q.AdminLockOrder(ctx, in.ID); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return 0, ErrNotFound
			}
			return 0, err
		}
		if draft, err = load(ctx, q, store, in.ID); err != nil {
			return 0, err
		}
		if !draft.draft() {
			return 0, failure("This order is no longer a draft, so it cannot be rewritten.")
		}
		if draft.token() != in.ExpectedVersion {
			return 0, errStale()
		}
	}
	var quote *business.BusinessPurchase
	if draft != nil && draft.Source == "storefront" {
		quote = business.Snapshot(draft.BusinessPurchase)
		if quote == nil || quote.LocationID != in.Order.LocationID || draft.CustomerID != in.Order.CustomerID {
			return 0, failure("Keep the original company location and buyer on this checkout draft. Create a new order for a different buyer or location.")
		}
	}
	if len(in.Order.CouponLines) > 0 {
		return 0, failure("Discount codes cannot be applied to a manual order yet.")
	}
	customer := pgtype.Int8{Int64: in.Order.CustomerID, Valid: in.Order.CustomerID > 0}
	if customer.Valid {
		found, err := q.AdminOrderCustomer(ctx, in.Order.CustomerID)
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, failure("This customer no longer exists.")
		}
		if err != nil {
			return 0, err
		}
		if in.Order.Billing.Email == "" {
			in.Order.Billing.Email = found.Email
		}
	}
	submittedShipping := in.Order.Shipping
	if err := applyCompanyPolicy(ctx, q, &in.Order, quote); err != nil {
		return 0, err
	}
	if quote != nil {
		return s.saveCompanyQuote(ctx, tx, q, store, draft, in.Order, submittedShipping, key, want)
	}
	p, err := price(ctx, q, store, in.Order)
	if err != nil {
		return 0, err
	}
	decimals := int(p.settings.PriceDecimals)

	// Shipping is what the merchant typed, before tax; an omitted list keeps a draft's own. A charge sent
	// without a tax is taxed as the checkout taxes shipping; a tax the caller states is kept as stated.
	// A draft's own charges keep their tax while the order is taxed at the same address; when the save
	// moves it to another, they are taxed again there, as charges sent without a tax.
	type delivery struct {
		Position    int               `json:"position"`
		MethodTitle string            `json:"method_title"`
		Amount      string            `json:"amount"`
		Tax         string            `json:"tax"`
		TaxesByRate map[string]string `json:"taxes_by_rate"`
	}
	var deliveries []delivery
	var shippingTotal, shippingTax int64
	charge := func(title, amount, tax string, byRate map[string]string) error {
		net, whole := minor(amount, decimals)
		if !whole {
			return failure("A shipping charge has more decimals than " + p.settings.Currency + " has.")
		}
		if in.Order.purchase.Exempt() {
			tax, byRate = "0", nil
		} else if draft != nil && business.Snapshot(draft.BusinessPurchase).Exempt() {
			tax, byRate = "", nil
		}
		var levy int64
		if tax == "" {
			var rates map[int64]int64
			if levy, rates, err = shipping.TaxOnCharge(net, decimals, p.shippingRates); err != nil {
				return failure("This shipping charge cannot be taxed: " + err.Error())
			}
			byRate = map[string]string{}
			for id, n := range rates {
				byRate[strconv.FormatInt(id, 10)] = decimal(scaled(n, decimals))
			}
		} else if levy, whole = minor(tax, decimals); !whole {
			return failure("A shipping charge has more decimals than " + p.settings.Currency + " has.")
		}
		if byRate == nil {
			byRate = map[string]string{}
		}
		shippingTotal += net
		shippingTax += levy
		deliveries = append(deliveries, delivery{Position: len(deliveries), MethodTitle: strings.TrimSpace(title), Amount: decimal(scaled(net, decimals)),
			Tax: decimal(scaled(levy, decimals)), TaxesByRate: byRate})
		return nil
	}
	switch {
	case in.Order.ShippingLines != nil:
		for _, l := range *in.Order.ShippingLines {
			if err := charge(l.MethodTitle, l.Amount, l.Tax, nil); err != nil {
				return 0, err
			}
		}
	case draft != nil:
		moved := p.taxedBy(address(draft.BillingAddress), address(draft.ShippingAddress)) != p.taxedAt
		for _, l := range draft.shipping {
			tax, byRate := l.Tax, map[string]string(nil)
			if moved {
				tax = ""
			} else {
				_ = json.Unmarshal(l.TaxesByRate, &byRate)
			}
			if err := charge(l.MethodTitle, l.Amount, tax, byRate); err != nil {
				return 0, err
			}
		}
	}

	stockState := "none"
	var plan []plannedRow
	deducted := map[int]int64{}
	var moves []movement
	if in.Order.Status == "pending" {
		if plan, deducted, moves, err = s.reserve(ctx, tx, q, p.items); err != nil {
			return 0, err
		}
		if len(moves) > 0 {
			stockState = "reduced"
		}
	}

	type rateTax struct {
		RateID   int64  `json:"rate_id"`
		Name     string `json:"name"`
		Subtotal string `json:"subtotal"`
		Total    string `json:"total"`
	}
	type orderLine struct {
		Position     int             `json:"position"`
		ProductID    int64           `json:"product_id"`
		VariantID    int64           `json:"variant_id"`
		OwnerID      int64           `json:"owner_id"`
		Title        string          `json:"title"`
		VariantTitle string          `json:"variant_title"`
		SKU          string          `json:"sku"`
		ImageURL     string          `json:"image_url"`
		Quantity     int64           `json:"quantity"`
		Virtual      bool            `json:"virtual"`
		Backorders   string          `json:"backorders"`
		UnitPrice    string          `json:"unit_price"`
		SubtotalNet  string          `json:"subtotal_net"`
		TotalNet     string          `json:"total_net"`
		SubtotalTax  string          `json:"subtotal_tax"`
		TotalTax     string          `json:"total_tax"`
		TaxesByRate  json.RawMessage `json:"taxes_by_rate"`
		DeductedQty  int64           `json:"deducted_qty"`
	}
	micro := decimals + 6
	lines := make([]orderLine, 0, len(p.items))
	var subtotal int64
	for i, it := range p.items {
		a := p.amounts.Lines[i]
		var subtotalTax, totalTax int64
		taxes := []rateTax{}
		for _, r := range a.Rates {
			subtotalTax += r.Subtotal
			totalTax += r.Total
			taxes = append(taxes, rateTax{RateID: r.ID, Name: p.taxNames[r.ID], Subtotal: decimal(scaled(r.Subtotal, micro)), Total: decimal(scaled(r.Total, micro))})
		}
		byRate, err := json.Marshal(taxes)
		if err != nil {
			return 0, err
		}
		lines = append(lines, orderLine{Position: i, ProductID: it.row.WantedProductID, VariantID: it.row.WantedVariantID, OwnerID: it.row.OwnerID, Title: it.row.Title,
			VariantTitle: it.row.VariantTitle, SKU: it.row.Sku, ImageURL: it.row.ImageUrl, Quantity: it.quantity, Virtual: it.row.Virtual, Backorders: it.row.Backorders,
			UnitPrice: decimal(scaled(it.unit, decimals)), SubtotalNet: decimal(scaled(a.Subtotal, micro)), TotalNet: decimal(scaled(a.Total, micro)),
			SubtotalTax: decimal(scaled(subtotalTax, micro)), TotalTax: decimal(scaled(totalTax, micro)), TaxesByRate: byRate, DeductedQty: deducted[i]})
		subtotal += a.Subtotal
	}
	billing, err := json.Marshal(in.Order.Billing)
	if err != nil {
		return 0, err
	}
	shipTo, err := json.Marshal(in.Order.Shipping)
	if err != nil {
		return 0, err
	}
	now := stamp(s.now())
	total := p.amounts.Total + shippingTotal + shippingTax
	base := total
	if draft != nil || in.Order.Status == "checkout-draft" {
		base = p.amounts.MerchandiseNet
	}
	in.Order.purchase.FreezeDeposit(total, base, decimals)
	totals := struct{ subtotal, shipping, shippingTax, tax, total string }{
		decimal(scaled(subtotal, micro)), decimal(scaled(shippingTotal, decimals)), decimal(scaled(shippingTax, decimals)),
		decimal(scaled(p.amounts.Tax+shippingTax, decimals)), decimal(scaled(p.amounts.Total+shippingTotal+shippingTax, decimals))}
	id := in.ID
	if draft == nil {
		secret := make([]byte, 16)
		if _, err := rand.Read(secret); err != nil {
			return 0, err
		}
		if id, err = q.AdminInsertOrder(ctx, sqlc.AdminInsertOrderParams{BusinessPurchase: in.Order.purchase.Encode(), OrderKey: hex.EncodeToString(secret), CustomerID: customer, OrderState: in.Order.Status,
			StockState: stockState, Currency: p.settings.Currency, PriceDecimals: int16(decimals), PricesIncludeTax: p.shownWithTax(), BillingAddress: billing,
			ShippingAddress: shipTo, SubtotalAmount: totals.subtotal, ShippingTotal: totals.shipping, ShippingTax: totals.shippingTax, TaxTotal: totals.tax,
			TotalAmount: totals.total, ShopTotalMinor: p.amounts.Total + shippingTotal + shippingTax, CustomerNote: in.Order.CustomerNote, At: now}); err != nil {
			return 0, err
		}
		if err := q.AdminSetOrderNumber(ctx, id); err != nil {
			return 0, err
		}
	} else {
		n, err := q.AdminUpdateDraftOrder(ctx, sqlc.AdminUpdateDraftOrderParams{BusinessPurchase: in.Order.purchase.Encode(), CustomerID: customer, OrderState: in.Order.Status, StockState: stockState, Currency: p.settings.Currency,
			PriceDecimals: int16(decimals), PricesIncludeTax: p.shownWithTax(), BillingAddress: billing, ShippingAddress: shipTo, SubtotalAmount: totals.subtotal,
			ShippingTotal: totals.shipping, ShippingTax: totals.shippingTax, TaxTotal: totals.tax, TotalAmount: totals.total, ShopTotalMinor: p.amounts.Total + shippingTotal + shippingTax, CustomerNote: in.Order.CustomerNote, At: now, ID: id, ExpectedVersion: draft.Version})
		if err != nil {
			return 0, err
		}
		if n != 1 {
			return 0, errStale()
		}
		// A draft is rewritten whole: its plan, lines and shipping are replaced, never patched.
		if err := q.AdminDeleteOrderPlan(ctx, id); err != nil {
			return 0, err
		}
		if err := q.AdminDeleteOrderLines(ctx, id); err != nil {
			return 0, err
		}
		if err := q.AdminDeleteOrderShippingLines(ctx, id); err != nil {
			return 0, err
		}
	}
	raw, err := json.Marshal(lines)
	if err != nil {
		return 0, err
	}
	lineIDs, err := q.AdminInsertOrderLines(ctx, sqlc.AdminInsertOrderLinesParams{OrderID: id, Lines: raw})
	if err != nil {
		return 0, err
	}
	if err := downloads.Snapshot(ctx, tx, id, ""); err != nil {
		return 0, err
	}
	if len(lineIDs) != len(lines) {
		return 0, errors.New("orders: manual order lines were not all written")
	}
	if len(deliveries) > 0 {
		if raw, err = json.Marshal(deliveries); err != nil {
			return 0, err
		}
		if err := q.AdminInsertOrderShippingLines(ctx, sqlc.AdminInsertOrderShippingLinesParams{OrderID: id, Lines: raw}); err != nil {
			return 0, err
		}
	}
	return finishManual(ctx, tx, q, store, id, in.Order.Status, plan, lineIDs, moves, key, want)
}

func finishManual(ctx context.Context, tx pgx.Tx, q *sqlc.Queries, store uuid.UUID, id int64, status string, plan []plannedRow, lineIDs []int64, moves []movement, key uuid.UUID, want []byte) (int64, error) {
	if len(plan) > 0 {
		for i := range plan {
			plan[i].Position, plan[i].LineID = i, lineIDs[plan[i].line]
		}
		raw, err := json.Marshal(plan)
		if err != nil {
			return 0, err
		}
		if err := q.AdminInsertOrderPlan(ctx, sqlc.AdminInsertOrderPlanParams{OrderID: id, Plan: raw}); err != nil {
			return 0, err
		}
	}
	if err := journal(ctx, tx, q, store, "order_placed", id, moves); err != nil {
		return 0, err
	}
	if status == "pending" {
		if err := platformevents.Publish(ctx, tx, "order.created", 0, id); err != nil {
			return 0, err
		}
		if _, err := systemNote(ctx, q, id, false, "Order created by the merchant.", "placed", "merchant_created", nil); err != nil {
			return 0, err
		}
	}
	return id, receipt(ctx, q, store, id, key, manualSave, want, "completed", map[string]any{"id": id})
}

// ManualDraft reads a draft as the form that wrote it.
func (s *Service) ManualDraft(ctx context.Context, store uuid.UUID, id int64) (ManualDraft, error) {
	o, err := load(ctx, sqlc.New(s.deps.DB), store, id)
	if err != nil {
		return ManualDraft{}, err
	}
	if !o.draft() {
		return ManualDraft{}, refuse(409, "not_a_draft", "This order is no longer a draft.")
	}
	return o.manualForm(), nil
}

func (o *record) manualForm() ManualDraft {
	shipping := make([]ManualShippingLine, 0, len(o.shipping))
	for _, l := range o.shipping {
		shipping = append(shipping, ManualShippingLine{MethodTitle: l.MethodTitle, Amount: amount(l.Amount, o.decimals()), Tax: amount(l.Tax, o.decimals())})
	}
	out := ManualDraft{ID: o.ID, Version: o.token(), Order: ManualOrder{Status: o.OrderState, CustomerID: o.CustomerID, Billing: address(o.BillingAddress),
		Shipping: address(o.ShippingAddress), CustomerNote: o.CustomerNote, LineItems: []ManualLine{}, ShippingLines: &shipping, CouponLines: []ManualCoupon{}}}
	if purchase := business.Snapshot(o.BusinessPurchase); purchase != nil {
		out.Order.LocationID = purchase.LocationID
		out.Order.PO = purchase.PO
	}
	for _, l := range o.lines {
		out.Order.LineItems = append(out.Order.LineItems, ManualLine{ProductID: l.ProductID, VariationID: l.VariantID, Quantity: int(l.Quantity)})
	}
	return out
}

// QuoteManualShipping taxes a shipping charge as saving the order would: by the store's shipping tax
// rates for the address it taxes the order by. It writes nothing.
func (s *Service) QuoteManualShipping(ctx context.Context, store uuid.UUID, in ManualShippingQuote) (ManualShippingTax, error) {
	if !manualMoney.MatchString(in.Amount) || len(in.LineItems) > 100 {
		return ManualShippingTax{}, ErrManualInvalid
	}
	var p priced
	err := pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		var err error
		order := ManualOrder{Billing: in.Billing, Shipping: in.Shipping, LineItems: in.LineItems, LocationID: in.LocationID}
		if in.LocationID != "" || in.CustomerID != "" {
			order.CustomerID, err = strconv.ParseInt(in.CustomerID, 10, 64)
			if err != nil || in.LocationID == "" || ref(order.CustomerID) != in.CustomerID {
				return ErrManualInvalid
			}
			if err = applyCompanyPolicy(ctx, q, &order, nil); err != nil {
				return err
			}
		}
		if len(in.LineItems) > 0 {
			p, err = price(ctx, q, store, order)
			return err
		}
		if p.settings, err = q.AdminOrderSettings(ctx); err != nil {
			return err
		}
		if order.purchase.Exempt() {
			return nil
		}
		rules, address, err := p.taxation(ctx, q, order.Billing, order.Shipping)
		if err != nil {
			return err
		}
		p.shippingRates, err = p.shippingTaxRates(rules, address)
		return err
	})
	var declined failure
	if errors.As(err, &declined) {
		return ManualShippingTax{}, fmt.Errorf("%w: %s", ErrManualInvalid, string(declined))
	}
	if err != nil {
		return ManualShippingTax{}, err
	}
	decimals := int(p.settings.PriceDecimals)
	net, whole := minor(in.Amount, decimals)
	if !whole {
		return ManualShippingTax{}, ErrManualInvalid
	}
	tax, byRate, err := shipping.TaxOnCharge(net, decimals, p.shippingRates)
	if err != nil {
		return ManualShippingTax{}, fmt.Errorf("%w: %s", ErrManualInvalid, err)
	}
	places := func(n int64) string { return scaled(n, decimals).FloatString(decimals) }
	out := ManualShippingTax{Currency: p.settings.Currency, Amount: places(net), Tax: places(tax), Total: places(net + tax), Rates: []ManualShippingTaxRate{}}
	if net > 0 {
		for _, r := range p.shippingRates {
			out.Rates = append(out.Rates, ManualShippingTaxRate{Name: p.taxNames[r.ID], Rate: strings.TrimSuffix(strings.TrimRight(scaled(r.PercentE4, 4).FloatString(4), "0"), "."), Tax: places(byRate[r.ID])})
		}
	}
	return out, nil
}
