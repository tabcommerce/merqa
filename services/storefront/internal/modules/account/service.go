// Package account is the customer account center's business: the shopper's
// session, sign-in with an emailed code and the signed-in account
// (packages/contracts/customer-account-pages.md). Customers, their addresses
// and their orders live in the store's own database; the customer always comes
// from the session and never from the browser.
package account

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/domain/commerce/business"
	"tabcommerce.io/domain/downloads"
	"tabcommerce.io/domain/platformevents"
	"tabcommerce.io/domain/storefront"
	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/storefront/internal/modules/commerceread"
	"tabcommerce.io/storefront/internal/modules/markets"
	"tabcommerce.io/storefront/internal/modules/orders"
	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
	"tabcommerce.io/storefront/internal/storeapi"
)

// ErrSignedOut: the customer cookie names a session that has ended (signed
// out elsewhere, email changed, customer deleted), or there is none.
var ErrSignedOut = errors.New("customer session ended")

// ErrMarket: the market or language the shopper asked for is not the store's.
var ErrMarket = errors.New("unknown market or language")

type Deps struct {
	Native        *Native
	CatalogReader commerceread.Reader
	// Resolve finds the host's store and the market and language the shopper chose.
	Resolve func(ctx context.Context, host, market, locale string) (uuid.UUID, markets.Selection, error)
}

type Service struct{ deps Deps }

func New(d Deps) *Service { return &Service{deps: d} }

// Visit is one browser request: the store host, the market choice, the
// customer and cart cookies, the shopper, and the page origin (scheme and host).
type Visit struct {
	Host, Market, Locale, Origin string
	Session, CartToken           string
	Shopper                      storeapi.Shopper
}

type call struct {
	native *nativeCall
	store  uuid.UUID
	sel    markets.Selection
	mc     data.Context
	// prefix is the market's URL prefix ("" for the primary market's default language).
	prefix string
	// customer is the signed-in customer of a signedIn call.
	customer NativeIdentity
}

func (s *Service) resolve(ctx context.Context, v Visit) (call, error) {
	store, sel, err := s.deps.Resolve(ctx, v.Host, v.Market, v.Locale)
	if err != nil {
		return call{}, err
	}
	b, err := s.deps.Native.For(store)
	if err != nil {
		return call{}, err
	}
	b.market, b.Locale = sel.Market.ID, sel.Locale
	return call{native: b, store: store, sel: sel, mc: sel.Context(), prefix: sel.Prefix}, err
}

// State is the shopper's account state: the signed-in customer, or nil.
type State struct {
	HasDownloads     bool
	Customer         *storeapi.Customer
	CompanyLocations []CompanyLocation
	// Ended: the browser held a customer cookie whose session has ended.
	Ended bool
	// CreatesAccounts: a first sign-in with a new address creates the account.
	CreatesAccounts bool
}

func (s *Service) State(ctx context.Context, v Visit) (State, error) {
	c, err := s.resolve(ctx, v)
	if err != nil {
		return State{}, err
	}
	state, err := c.native.state(ctx, v.Session)
	if err != nil {
		return state, err
	}
	var buyer int64
	if state.Customer != nil {
		buyer = state.Customer.ID
	}
	state.HasDownloads, err = downloads.HasPurchases(ctx, c.native.DB, buyer)
	if err == nil && buyer > 0 {
		state.CompanyLocations, err = companyLocations(ctx, sqlc.New(c.native.DB), buyer)
	}
	return state, err
}

// CompanyLocation describes the current customer's permission at a location.
type CompanyLocation struct {
	ID             string            `json:"id"`
	Company        string            `json:"company"`
	Name           string            `json:"name"`
	Role           string            `json:"role" enum:"ordering,admin"`
	Terms          int               `json:"terms"`
	Review         bool              `json:"review"`
	Flexible       bool              `json:"flexible"`
	DepositPercent int               `json:"deposit_percent,omitempty"`
	Address        map[string]string `json:"address"`
	BillingAddress map[string]string `json:"billing_address,omitempty"`
}

func companyLocations(ctx context.Context, q *sqlc.Queries, customer int64) ([]CompanyLocation, error) {
	key := strconv.FormatInt(customer, 10)
	rows, err := q.BuyerLocations(ctx, key)
	if err != nil {
		return nil, err
	}
	var out []CompanyLocation
	for _, r := range rows {
		var policy business.LocationPolicy
		if err := json.Unmarshal(r.Purchasing, &policy); err != nil {
			return nil, err
		}
		role := policy.Buyers[key]
		if role != "admin" && role != "ordering" {
			continue
		}
		var billing map[string]string
		if err := json.Unmarshal(r.BillingAddress, &billing); err != nil {
			return nil, err
		}
		if policy.Address == nil || !business.ValidCompanyAddress(policy.Address, false) {
			policy.Address = map[string]string{}
		}
		if !business.ValidCompanyAddress(billing, false) {
			billing = nil
		}
		out = append(out, CompanyLocation{
			ID: strconv.FormatInt(r.ID, 10), Company: r.Company, Name: r.Location, Role: role,
			Terms: policy.Terms, Review: policy.RequiresReview(), Flexible: policy.Flexible,
			DepositPercent: policy.DepositPercent, Address: policy.Address, BillingAddress: billing,
		})
	}
	return out, nil
}

// SendCode emails a sign-in code when the address may sign in (the answer is the same for every address).
func (s *Service) SendCode(ctx context.Context, v Visit, email string) (*storeapi.CodeSent, error) {
	c, err := s.resolve(ctx, v)
	if err != nil {
		return nil, err
	}
	return &storeapi.CodeSent{ResendAfter: 60}, c.native.Request(ctx, c.native.scope, email, v.Shopper.IP)
}

// SignIn signs in with the emailed code. The browser keeps its cart.
func (s *Service) SignIn(ctx context.Context, v Visit, email, code string) (*storeapi.SignIn, error) {
	c, err := s.resolve(ctx, v)
	if err != nil {
		return nil, err
	}
	return c.native.signIn(ctx, email, code, v.Shopper.IP)
}

// SendEmailCode emails a code to confirm a new account email.
func (s *Service) SendEmailCode(ctx context.Context, v Visit, email string) (*storeapi.CodeSent, error) {
	c, err := s.resolve(ctx, v)
	if err != nil {
		return nil, err
	}
	if v.Session == "" {
		return nil, ErrSignedOut
	}
	return &storeapi.CodeSent{ResendAfter: 60}, c.native.RequestEmailChange(ctx, c.native.scope, v.Session, email, v.Shopper.IP)
}

// ChangeEmail makes the confirmed address the account's email. Every session
// of the account ends with it: the answer is nobody, and the customer signs in again.
func (s *Service) ChangeEmail(ctx context.Context, v Visit, email, code string) (*storeapi.Customer, error) {
	c, err := s.resolve(ctx, v)
	if err != nil {
		return nil, err
	}
	if v.Session == "" {
		return nil, ErrSignedOut
	}
	return nil, c.native.ConfirmEmailChange(ctx, c.native.scope, v.Session, email, code, v.Shopper.IP)
}

func (s *Service) Logout(ctx context.Context, v Visit) error {
	if v.Session == "" {
		return nil
	}
	c, err := s.resolve(ctx, v)
	if err != nil {
		return err
	}
	return c.native.Logout(ctx, c.native.scope, v.Session)
}

// signedIn runs a call as the session's customer; no session, or an ended one, is ErrSignedOut.
func (s *Service) signedIn(ctx context.Context, v Visit, run func(call) error) error {
	if v.Session == "" {
		return ErrSignedOut
	}
	c, err := s.resolve(ctx, v)
	if err != nil {
		return err
	}
	if c.customer, err = c.native.Resolve(ctx, c.native.scope, v.Session); err != nil {
		return err
	}
	return run(c)
}

// CompanyPayment describes the next amount due under the original agreement.
type CompanyPayment struct {
	Part   string `json:"part"`
	Amount int64  `json:"amount"`
	DueAt  string `json:"due_at,omitempty"`
	PayURL string `json:"pay_url,omitempty"`
}

// Show the agreement at placement, even if the location has since changed.
func companyPayment(p *storeapi.CompanyPurchase, d *storeapi.CompanyDeposit, state, funds string, created time.Time, total int64, link string) *CompanyPayment {
	if p == nil || funds != "unpaid" || total <= 0 || state == "checkout-draft" || state == "cancelled" || state == "refunded" {
		return nil
	}
	due := &CompanyPayment{Part: "full", Amount: total, PayURL: link}
	if p.Terms > 0 {
		due.DueAt = created.UTC().AddDate(0, 0, p.Terms).Format(time.RFC3339)
	}
	if d != nil {
		if d.Settled || d.Amount <= 0 || d.Balance <= 0 || d.Amount >= total || total-d.Amount != d.Balance {
			return nil
		}
		d.BalanceDueAt = due.DueAt
		if !d.Received {
			due.Part, due.Amount, due.DueAt = "deposit", d.Amount, ""
		} else {
			due.Part, due.Amount = "balance", d.Balance
		}
	}
	return due
}

// OrderRow exposes a separate payment link for an eligible instalment.
type OrderRow struct {
	CompanyPayment  *CompanyPayment           `json:"company_payment,omitempty"`
	CompanyPurchase *storeapi.CompanyPurchase `json:"company_purchase,omitempty"`
	CompanyDeposit  *storeapi.CompanyDeposit  `json:"company_deposit,omitempty"`
	ID              string                    `json:"id"`
	Number          string                    `json:"number"`
	CreatedAt       string                    `json:"created_at"`
	// Status is the key the page shows (orders.ShownStatus): refunded once the whole order is refunded.
	// StatusName is its English name, for a page without a translation of the key.
	Status     string `json:"status"`
	StatusName string `json:"status_name"`
	// PaymentState is where the money stands: refunded, partially_refunded, paid, failed or none.
	PaymentState     string `json:"payment_state"`
	Total            int64  `json:"total"`
	Currency         string `json:"currency"`
	CurrencyDecimals int    `json:"currency_decimals"`
	TotalFormatted   string `json:"total_formatted"`
	ItemCount        int    `json:"item_count"`
	LineCount        int    `json:"line_count"`
	NeedsPayment     bool   `json:"needs_payment"`
	PayURL           string `json:"pay_url"`
	// Items are the first line items, for the order list's thumbnails.
	Items []storeapi.OrderPreview `json:"items"`
	// ShipmentState is none, partial or shipped.
	ShipmentState string `json:"shipment_state"`
}

type Orders struct {
	Orders []OrderRow `json:"orders"`
	Page   int        `json:"page"`
	Pages  int        `json:"pages"`
	Total  int        `json:"total"`
}

// ordersPerPage is the order history's page size; previewLines the thumbnails a row shows.
const (
	ordersPerPage = 10
	previewLines  = 4
)

// Orders is a page of the customer's order history, newest first.
func (s *Service) Orders(ctx context.Context, v Visit, page int) (*Orders, error) {
	var out *Orders
	err := s.signedIn(ctx, v, func(c call) error {
		page = min(max(page, 1), 1000)
		q := sqlc.New(c.native.DB)
		rows, err := q.AccountOrders(ctx, sqlc.AccountOrdersParams{CustomerID: c.customer.ID, StartAt: int32((page - 1) * ordersPerPage), PageSize: ordersPerPage})
		if err != nil {
			return err
		}
		out = &Orders{Orders: make([]OrderRow, 0, len(rows)), Page: page}
		ids := make([]int64, 0, len(rows))
		for _, r := range rows {
			ids = append(ids, r.ID)
			out.Total = int(r.Total)
		}
		out.Pages = (out.Total + ordersPerPage - 1) / ordersPerPage
		lines, err := q.NativeOrderLines(ctx, ids)
		if err != nil {
			return err
		}
		if err := orders.TranslateLines(ctx, c.native.DB, c.sel, lines); err != nil {
			return err
		}
		items := map[int64][]storeapi.OrderPreview{}
		lineCounts := make(map[int64]int, len(rows))
		for _, l := range lines {
			lineCounts[l.OrderID]++
			if len(items[l.OrderID]) < previewLines {
				items[l.OrderID] = append(items[l.OrderID], storeapi.OrderPreview{Name: l.Title, Quantity: int(l.Quantity), Image: l.ImageUrl})
			}
		}
		for _, r := range rows {
			id, total := strconv.FormatInt(r.ID, 10), orders.Minor(r.TotalAmount, int(r.PriceDecimals))
			status := orders.ShownStatus(r.OrderState, r.FundsState)
			row := OrderRow{ID: id, Number: r.Number, CreatedAt: r.CreatedAt.UTC().Format(time.RFC3339), Status: status, StatusName: orders.StatusName(status),
				PaymentState: orders.BuyerPaymentState(r.OrderState, r.FundsState, r.Disputed, r.Confirming),
				Total:        total, Currency: r.Currency, CurrencyDecimals: int(r.PriceDecimals), TotalFormatted: orders.Format(total, r.Currency, int(r.PriceDecimals), c.sel.Locale),
				ItemCount: int(r.ItemCount), LineCount: lineCounts[r.ID], Items: list(items[r.ID]), ShipmentState: "none"}
			row.CompanyPurchase, row.CompanyDeposit = orders.CompanyDetails(r.BusinessPurchase, int(r.PriceDecimals), r.Settled)
			if r.Shipped {
				row.ShipmentState = "shipped"
			}
			if r.Owned && !r.Confirming && !r.Disputed && !r.HasDeposit && r.FundsState == "unpaid" && (r.OrderState == "pending" || r.OrderState == "failed") {
				row.NeedsPayment, row.PayURL = true, PayURL(c.prefix, r.OrderKey)
			}
			if !r.Disputed && !r.Confirming {
				link := row.PayURL
				if r.Owned && r.CompanyCardEligible {
					link = PayURL(c.prefix, r.OrderKey)
				}
				row.CompanyPayment = companyPayment(row.CompanyPurchase, row.CompanyDeposit, r.OrderState, r.FundsState, r.CreatedAt, total, link)
			}
			out.Orders = append(out.Orders, row)
		}
		return nil
	})
	return out, err
}

// Fields are the customer's own fields the merchant made visible.
func (s *Service) Fields(ctx context.Context, v Visit) ([]storeapi.CustomerField, error) {
	var out []storeapi.CustomerField
	err := s.signedIn(ctx, v, func(c call) error {
		var err error
		out, err = c.native.fields(ctx, c.customer.ID)
		return err
	})
	return out, err
}

// wishlistImage is the card's photo width: the smallest size at least this wide.
const wishlistImage = 400

// WishlistItem is a saved product as the account center shows it; prices are
// minor units in the wishlist's currency.
type WishlistItem struct {
	ProductID         int64                   `json:"product_id"`
	Title             string                  `json:"title"`
	URL               string                  `json:"url"`
	Image             string                  `json:"image"`
	Price             int64                   `json:"price"`
	PriceVaries       bool                    `json:"price_varies"`
	TaxShippingNotice *data.TaxShippingNotice `json:"tax_shipping_notice,omitempty"`
	DeliveryTime      *data.DeliveryTime      `json:"delivery_time,omitempty"`
	UnitPrice         *data.UnitPrice         `json:"unit_price,omitempty"`
	LowestPriorPrice  *int64                  `json:"lowest_prior_price,omitempty"`
	CompareAt         *int64                  `json:"compare_at"`
	InStock           bool                    `json:"in_stock"`
	// VariantID adds the product to the cart in one step: its only variant, or 0 when the shopper chooses options on the product page.
	VariantID int64 `json:"variant_id"`
}

// Wishlist is the signed-in customer's saved products, newest first; products
// no longer published are left out.
type Wishlist struct {
	Items            []WishlistItem `json:"items"`
	Full             bool           `json:"full"`
	Currency         string         `json:"currency"`
	CurrencyDecimals int            `json:"currency_decimals"`
}

// Wishlist reads the account's saved ids, then the products in the request's
// market and language, as the theme's wishlist page.
func (s *Service) Wishlist(ctx context.Context, v Visit) (*Wishlist, error) {
	out := &Wishlist{Items: []WishlistItem{}}
	err := s.signedIn(ctx, v, func(c call) error {
		saved, err := c.native.saved(ctx, v.Session, nil, 0)
		if err != nil {
			return err
		}
		out.Full = saved.Full
		if len(saved.ProductIDs) == 0 {
			return nil
		}
		refs := make([]data.Ref, 0, len(saved.ProductIDs))
		for _, id := range saved.ProductIDs {
			refs = append(refs, data.Ref{Kind: "product", ID: strconv.FormatInt(id, 10), Full: true})
		}
		page, err := s.deps.CatalogReader.Page(ctx, c.store, c.mc, data.PageDataRequest{Route: data.Route{Kind: "index", Page: 1}, Refs: refs,
			CollectionProducts: storefront.CollectionProducts, PerPage: storefront.PerPage})
		if err != nil {
			return err
		}
		out.Currency, out.CurrencyDecimals = page.Shop.Currency, page.Shop.CurrencyDecimals
		out.Items = wishlistItems(saved.ProductIDs, page.Resources.Products)
		return nil
	})
	return out, err
}

func wishlistItems(ids []int64, products []data.Product) []WishlistItem {
	byID := map[string]data.Product{}
	for _, p := range products {
		byID[p.ID] = p
	}
	items := []WishlistItem{}
	for _, id := range ids {
		p, ok := byID[strconv.FormatInt(id, 10)]
		if !ok {
			continue
		}
		item := WishlistItem{ProductID: id, Title: p.Title, URL: p.URL, Price: p.PriceMin, PriceVaries: p.PriceMax > p.PriceMin, CompareAt: p.CompareAtMin, TaxShippingNotice: p.TaxShippingNotice, DeliveryTime: p.DeliveryTime, UnitPrice: p.UnitPrice, LowestPriorPrice: p.LowestPriorPrice, InStock: p.InStock}
		if len(p.Images) > 0 {
			item.Image = imageSrc(p.Images[0], wishlistImage)
		}
		if len(p.Variants) == 1 {
			item.VariantID, _ = strconv.ParseInt(p.Variants[0].ID, 10, 64)
		}
		items = append(items, item)
	}
	return items
}

// imageSrc is the smallest of the image's sizes at least width wide, else the original.
func imageSrc(img data.Image, width int) string {
	best, bestWidth := img.Src, img.Width
	for _, size := range img.Sizes {
		if size.Src != "" && size.Width >= width && (bestWidth == 0 || size.Width < bestWidth) {
			best, bestWidth = size.Src, size.Width
		}
	}
	return best
}

// Order is one of the customer's orders as the customer sees it: the order,
// what happened to it since (shipments, refunds) and the help the customer can ask for.
type Order struct {
	CompanyPayment *CompanyPayment `json:"company_payment,omitempty"`
	storeapi.ReceivedOrder
	LineItems       []storeapi.AccountLine        `json:"line_items"`
	Shipments       []storeapi.Shipment           `json:"shipments"`
	Returns         []storeapi.OrderReturn        `json:"returns"`
	Refunds         []storeapi.OrderRefund        `json:"refunds"`
	ReplacementFor  *storeapi.OrderLink           `json:"replacement_for"`
	Updates         []storeapi.OrderUpdate        `json:"updates"`
	ServiceRequests storeapi.OrderServiceRequests `json:"service_requests"`
	PayURL          string                        `json:"pay_url"`
}

// list is a JSON array even when there is nothing.
func list[T any](v []T) []T {
	if v == nil {
		return []T{}
	}
	return v
}

// ErrNoOrder: not one of this customer's orders (another's, a guest's, missing).
var ErrNoOrder = errors.New("no such order")

// Order is a customer's order by the number they see (order-numbers.md).
func (s *Service) Order(ctx context.Context, v Visit, id string) (*Order, error) {
	var out *Order
	err := s.signedIn(ctx, v, func(c call) error {
		var err error
		out, err = s.order(ctx, c, id)
		return err
	})
	return out, err
}

// lineQuantities reads the units of order lines a fulfilment or refund names
// ([{"line_id": 1, "quantity": 2}]); anything else names none.
func lineQuantities(raw []byte) []storeapi.LineQuantity {
	out := []storeapi.LineQuantity{}
	_ = json.Unmarshal(raw, &out)
	return slices.DeleteFunc(out, func(l storeapi.LineQuantity) bool { return l.LineID <= 0 || l.Quantity <= 0 })
}

// cancellable mirrors what orders.Cancel accepts: unpaid and not yet closed.
func cancellable(o *orders.Order) bool {
	if p := business.Snapshot(o.BusinessPurchase); p != nil && p.DepositReceived {
		return false
	}
	return o.FundsState == "unpaid" && slices.Contains([]string{"pending", "on-hold", "processing"}, o.OrderState)
}

func (s *Service) order(ctx context.Context, c call, raw string) (*Order, error) {
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return nil, ErrNoOrder
	}
	q := sqlc.New(c.native.DB)
	o, err := orders.Read(ctx, q, c.store, id, "")
	if errors.Is(err, orders.ErrNotFound) {
		return nil, ErrNoOrder
	}
	if err != nil {
		return nil, err
	}
	own := o.CustomerID == c.customer.ID
	if !own {
		allowed, e := q.CanReviewCompanyOrder(ctx, sqlc.CanReviewCompanyOrderParams{OrderID: o.ID, Buyer: strconv.FormatInt(c.customer.ID, 10)})
		if e != nil {
			return nil, e
		}
		if !allowed {
			return nil, ErrNoOrder
		}
	}
	if err := o.Translate(ctx, c.native.DB, c.sel); err != nil {
		return nil, err
	}
	out := &Order{ReceivedOrder: o.Received(c.sel.Locale), LineItems: []storeapi.AccountLine{}, Shipments: []storeapi.Shipment{}, Returns: []storeapi.OrderReturn{},
		Refunds: []storeapi.OrderRefund{}, Updates: []storeapi.OrderUpdate{},
		ServiceRequests: storeapi.OrderServiceRequests{CanCancel: own && cancellable(o), Requests: []storeapi.OrderServiceRequest{}}}
	out.NeedsPayment = own && out.CompanyDeposit == nil && o.NeedsPayment() && !o.Disputed && !o.Confirming
	if out.NeedsPayment {
		out.PayURL = PayURL(c.prefix, o.OrderKey)
	}
	if !o.Disputed && !o.Confirming {
		link := out.PayURL
		if own && o.CompanyCardEligible {
			link = PayURL(c.prefix, o.OrderKey)
		}
		out.CompanyPayment = companyPayment(out.CompanyPurchase, out.CompanyDeposit, o.OrderState, o.FundsState, o.CreatedAt, out.Totals.Total, link)
	}
	// A completed order's products take a review: write, or edit the one written.
	reviewed := map[int64]string{}
	if own && o.OrderState == "completed" {
		purchases, err := q.ReviewablePurchases(ctx, sqlc.ReviewablePurchasesParams{OrderID: o.ID})
		if err != nil {
			return nil, err
		}
		for _, p := range purchases {
			var items []struct {
				ProductID int64  `json:"product_id"`
				Published bool   `json:"published"`
				ReviewID  *int64 `json:"review_id"`
			}
			if err := json.Unmarshal(p.Items, &items); err != nil {
				return nil, err
			}
			for _, i := range items {
				switch {
				case i.ReviewID != nil:
					reviewed[i.ProductID] = "edit"
				case i.Published:
					reviewed[i.ProductID] = "write"
				}
			}
		}
	}
	for _, l := range o.Lines {
		line := storeapi.AccountLine{OrderLine: o.Line(l), ID: l.ID, RefundedQuantity: int(l.RefundedQty), Review: "none"}
		if entry := reviewed[l.ProductID]; entry != "" {
			line.Review = entry
		}
		out.LineItems = append(out.LineItems, line)
	}
	fulfillments, err := q.NativeOrderFulfillments(ctx, o.ID)
	if err != nil {
		return nil, err
	}
	for _, f := range fulfillments {
		status := "preparing"
		if f.TrackingNumber != "" || f.Status == "shipped" || f.Status == "fulfilled" || f.Status == "delivered" {
			status = "shipped"
		}
		out.Shipments = append(out.Shipments, storeapi.Shipment{ID: f.ID.String(), Status: status, Carrier: f.TrackingCompany, TrackingNumber: f.TrackingNumber,
			TrackingURL: safeURL(f.TrackingUrl), ShippedAt: f.CreatedAt.UTC().Format(time.RFC3339), Items: lineQuantities(f.Items)})
	}
	refunds, err := q.NativeOrderRefunds(ctx, o.ID)
	if err != nil {
		return nil, err
	}
	for _, r := range refunds {
		out.Refunds = append(out.Refunds, storeapi.OrderRefund{ID: strconv.FormatInt(r.ID, 10), Amount: orders.Minor(r.Amount, int(o.PriceDecimals)), Reason: r.Reason,
			CreatedAt: r.CreatedAt.UTC().Format(time.RFC3339), Items: lineQuantities(r.Lines)})
	}
	events, err := q.NativeOrderEvents(ctx, o.ID)
	if err != nil {
		return nil, err
	}
	for _, e := range events {
		out.Updates = append(out.Updates, orderUpdate(e))
	}
	// The browser names the order by its number; the internal id stays here.
	out.ID = ""
	return out, nil
}

// eventParams are the parameters each of Merqa's own customer-visible events carries to the page.
var eventParams = map[string][]string{
	"order_placed": nil, "cancelled": {"reason"}, "shipment_created": {"count", "carrier", "tracking"}, "shipment_updated": {"count", "carrier", "tracking"},
}

// orderUpdate is a timeline line; Merqa's own events also name their kind and parameters, so the page
// writes them in the shopper's language (a merchant's note stays as written).
func orderUpdate(e sqlc.NativeOrderEventsRow) storeapi.OrderUpdate {
	out := storeapi.OrderUpdate{Date: e.CreatedAt.UTC().Format(time.RFC3339), Text: e.Body}
	keys, known := eventParams[e.Kind]
	if e.AuthorKind != "system" || !known {
		return out
	}
	out.Kind = e.Kind
	var raw map[string]any
	_ = json.Unmarshal(e.Params, &raw)
	for _, k := range keys {
		if v, ok := raw[k].(string); ok && v != "" {
			if out.Params == nil {
				out.Params = map[string]string{}
			}
			out.Params[k] = v
		}
	}
	return out
}

// safeURL keeps a tracking link only when it is a web address.
func safeURL(raw string) string {
	if u, err := url.Parse(raw); err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" {
		return raw
	}
	return ""
}

// RequestService cancels an order that is still unpaid, then answers the
// order. A return is arranged with the merchant: the store takes no return
// requests here.
func (s *Service) RequestService(ctx context.Context, v Visit, id string, kind, _, _ string) (*Order, error) {
	var out *Order
	err := s.signedIn(ctx, v, func(c call) error {
		number, err := strconv.ParseInt(id, 10, 64)
		if err != nil || number <= 0 {
			return ErrNoOrder
		}
		if kind != "cancel" {
			return &storeapi.Error{Status: http.StatusConflict, Code: "request_unavailable", Message: "This request can't be made for this order."}
		}
		err = pgx.BeginFunc(ctx, c.native.DB, func(tx pgx.Tx) error {
			return orders.Cancel(ctx, tx, c.store, number, c.customer.ID, c.native.now())
		})
		switch {
		case errors.Is(err, orders.ErrNotFound):
			return ErrNoOrder
		case errors.Is(err, orders.ErrNotCancellable):
			return &storeapi.Error{Status: http.StatusConflict, Code: "order_not_cancellable", Message: "This order can no longer be cancelled."}
		case err != nil:
			return err
		}
		out, err = s.order(ctx, c, id)
		return err
	})
	return out, err
}

func (s *Service) addresses(ctx context.Context, q *sqlc.Queries, c call) (*storeapi.CustomerAddresses, error) {
	customer, err := q.CustomerByID(ctx, c.customer.ID)
	if err != nil {
		return nil, err
	}
	rows, err := q.CustomerDefaultAddresses(ctx, c.customer.ID)
	if err != nil {
		return nil, err
	}
	out := &storeapi.CustomerAddresses{}
	for _, r := range rows {
		a := storeapi.CustomerAddress{FirstName: r.FirstName, LastName: r.LastName, Company: r.Company, Address1: r.Address1, Address2: r.Address2, City: r.City,
			State: r.State, Postcode: r.Postcode, Country: r.CountryCode, Phone: r.Phone}
		if r.ID == customer.DefaultBillingAddressID {
			out.Billing = a
		}
		if r.ID == customer.DefaultShippingAddressID {
			out.Shipping = a
		}
	}
	out.Billing.Email = customer.Email
	countries := []storeapi.AddressCountry{}
	for _, code := range markets.Countries(c.sel) {
		countries = append(countries, storeapi.AddressCountry{Code: code, Name: markets.CountryName(code, c.sel.Locale), States: []struct {
			Code string `json:"code"`
			Name string `json:"name"`
		}{}})
	}
	slices.SortFunc(countries, func(a, b storeapi.AddressCountry) int { return strings.Compare(a.Name, b.Name) })
	out.Countries.Billing, out.Countries.Shipping = countries, countries
	return out, nil
}

func (s *Service) Addresses(ctx context.Context, v Visit) (*storeapi.CustomerAddresses, error) {
	var out *storeapi.CustomerAddresses
	err := s.signedIn(ctx, v, func(c call) error {
		var err error
		out, err = s.addresses(ctx, sqlc.New(c.native.DB), c)
		return err
	})
	return out, err
}

func refusedField(code, field, message string) error {
	return &storeapi.Error{Status: http.StatusBadRequest, Code: code, Message: message, Errors: []storeapi.FieldError{{Field: field, Message: message}}}
}

// SaveAddress saves the billing or shipping address, then answers both. The
// account's email changes only through a confirmed code, never with an address.
func (s *Service) SaveAddress(ctx context.Context, v Visit, kind string, a storeapi.CustomerAddress) (*storeapi.CustomerAddresses, error) {
	var out *storeapi.CustomerAddresses
	err := s.signedIn(ctx, v, func(c call) error {
		if kind != "billing" && kind != "shipping" {
			return refusedField("invalid_address", "type", "Choose the billing or the shipping address.")
		}
		a.Country = strings.ToUpper(a.Country)
		if !slices.Contains(markets.Countries(c.sel), a.Country) {
			return refusedField("invalid_address", "country", "Select a country.")
		}
		for _, value := range []string{a.FirstName, a.LastName, a.Company, a.Address1, a.Address2, a.City, a.State, a.Postcode, a.Phone} {
			if len(value) > 200 {
				return refusedField("invalid_address", kind, "Shorten the address.")
			}
		}
		return pgx.BeginFunc(ctx, c.native.DB, func(tx pgx.Tx) error {
			q := sqlc.New(tx)
			if err := q.LockStoreCustomers(ctx); err != nil {
				return err
			}
			customer, err := q.CustomerByID(ctx, c.customer.ID)
			if err != nil {
				return err
			}
			// One address row per kind: saving billing never rewrites a shipping address that shares its row.
			id, other := customer.DefaultBillingAddressID, customer.DefaultShippingAddressID
			if kind == "shipping" {
				id, other = other, id
			}
			var saved int64
			if id > 0 && id != other {
				saved, err = q.UpdateCustomerAddress(ctx, sqlc.UpdateCustomerAddressParams{CustomerID: c.customer.ID, ID: id, FirstName: a.FirstName, LastName: a.LastName,
					Company: a.Company, Address1: a.Address1, Address2: a.Address2, City: a.City, State: a.State, Postcode: a.Postcode, CountryCode: a.Country, Phone: a.Phone})
				if err != nil {
					return err
				}
			}
			if saved == 0 {
				id, err = q.CreateCustomerAddress(ctx, sqlc.CreateCustomerAddressParams{CustomerID: c.customer.ID, Kind: kind, FirstName: a.FirstName, LastName: a.LastName,
					Company: a.Company, Address1: a.Address1, Address2: a.Address2, City: a.City, State: a.State, Postcode: a.Postcode, CountryCode: a.Country, Phone: a.Phone})
				if err != nil {
					return err
				}
				if err := q.SetCustomerDefaultAddress(ctx, sqlc.SetCustomerDefaultAddressParams{CustomerID: c.customer.ID, Kind: kind, AddressID: id}); err != nil {
					return err
				}
			}
			out, err = s.addresses(ctx, q, c)
			if err != nil {
				return err
			}
			return platformevents.PublishCustomers(ctx, tx, c.store, "customer.updated", c.native.customerHook, c.customer.ID)
		})
	})
	return out, err
}

// SaveProfile saves the name; the display name is the name itself.
func (s *Service) SaveProfile(ctx context.Context, v Visit, in storeapi.ProfileRequest) (*storeapi.Customer, error) {
	var out *storeapi.Customer
	err := s.signedIn(ctx, v, func(c call) error {
		if len(in.FirstName) > 100 || len(in.LastName) > 100 {
			return refusedField("invalid_profile", "first_name", "Shorten the name.")
		}
		return pgx.BeginFunc(ctx, c.native.DB, func(tx pgx.Tx) error {
			n, err := sqlc.New(tx).UpdateCustomerProfile(ctx, sqlc.UpdateCustomerProfileParams{ID: c.customer.ID, FirstName: in.FirstName, LastName: in.LastName})
			if err != nil {
				return err
			}
			if n == 0 {
				return ErrSignedOut
			}
			profile := identityOf(c.customer.ID, c.customer.Email, in.FirstName, in.LastName).Profile
			out = &profile
			return platformevents.PublishCustomers(ctx, tx, c.store, "customer.updated", c.native.customerHook, c.customer.ID)
		})
	})
	return out, err
}

// PayURL is the order's pay page on the store domain while the order needs payment.
func PayURL(prefix, key string) string {
	if key == "" {
		return ""
	}
	return prefix + "/checkouts/pay?key=" + url.QueryEscape(key)
}

// SupportCustomer checks the session against the already resolved storefront.
// A support request needs no second host or market lookup.
func (s *Service) SupportCustomer(ctx context.Context, store uuid.UUID, session string) (int64, error) {
	customer, err := s.deps.Native.Customer(ctx, store, session)
	if err != nil || customer == nil {
		return 0, err
	}
	return customer.ID, nil
}
