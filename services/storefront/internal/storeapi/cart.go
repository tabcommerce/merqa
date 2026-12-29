// Package storeapi holds the wire shapes of the storefront's own HTTP API (storefront-api.openapi.yaml):
// what routes answer and modules build. Nothing here talks to anything.
package storeapi

import (
	"context"
	"fmt"

	"tabcommerce.io/domain/storefront/data"
)

// CartCompanyLocation is the purchase choice shown in themes. Addresses
// and the revision used to place the order belong to checkout only.
type CartCompanyLocation struct {
	ID             string `json:"id"`
	Company        string `json:"company"`
	Name           string `json:"name"`
	Terms          int    `json:"terms"`
	Review         bool   `json:"review"`
	Flexible       bool   `json:"flexible"`
	DepositPercent int    `json:"deposit_percent,omitempty"`
}

type Cart struct {
	Locations        []CartCompanyLocation `json:"company_locations,omitempty"`
	LocationID       string                `json:"company_location_id,omitempty"`
	DiscountDisplay  *DiscountDisplay      `json:"discount_display,omitempty"`
	Items            []Item                `json:"items"`
	Discounts        []Discount            `json:"discounts"`
	Currency         string                `json:"currency"`
	CurrencyDecimals int                   `json:"currency_decimals"`
	Subtotal         int64                 `json:"subtotal"`
	DiscountTotal    int64                 `json:"discount_total"`
	ShippingTotal    int64                 `json:"shipping_total"`
	TaxIncluded      bool                  `json:"tax_included"`
	TaxTotal         int64                 `json:"tax_total"`
	Total            int64                 `json:"total"`
	NeedsShipping    bool                  `json:"needs_shipping"`
	// Note is the order note written in the cart ; the order gets it
	// when the checkout sends none.
	Note string `json:"note"`
	// Problems are what is wrong with the cart now (an item sold out).
	Problems []Problem `json:"problems"`
}

type CustomizationValue struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Value string `json:"value"`
}

// LineItemProperty is a shopper's input from a theme's line item property field
// (Shopify's properties[Name]); it is kept with the cart line and the order line.
type LineItemProperty struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// ItemOption is one of a variation's attributes ("Color": "Black").
type ItemOption struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// SubscriptionSchedule is a subscription line's schedule; the store's own cart sells none.
type SubscriptionSchedule struct {
	BillingPeriod   string `json:"billing_period"`
	BillingInterval int    `json:"billing_interval"`
	Length          *int   `json:"subscription_length"`
	TrialPeriod     string `json:"trial_period,omitempty"`
	TrialLength     int    `json:"trial_length,omitempty"`
}

type Item struct {
	Characteristics string                `json:"characteristics,omitempty"`
	Subscription    *SubscriptionSchedule `json:"subscription,omitempty"`
	Customization   []CustomizationValue  `json:"customization,omitempty"`
	Properties      []LineItemProperty    `json:"properties,omitempty"`
	IsGift          bool                  `json:"is_gift"`
	FeedIDs         map[string]string     `json:"feed_ids,omitempty"`
	GiftValue       *int64                `json:"gift_value,omitempty"`
	GiftTitle       string                `json:"gift_title"`
	Key             string                `json:"key"`
	ID              int64                 `json:"id"`
	Title           string                `json:"title"`
	Quantity        int                   `json:"quantity"`
	Image           string                `json:"image,omitempty"`
	// URL is the product page on the storefront: its path in the
	// shopper's market, with ?variant= for a variant.
	URL      string       `json:"url,omitempty"`
	Options  []ItemOption `json:"options,omitempty"`
	Subtotal int64        `json:"subtotal"`
	// CompareAtSubtotal is the line at the regular price (the struck-through original), on
	// Subtotal's tax basis; nil when the regular price is charged, and for gifts.
	PriorRequired     bool                    `json:"prior_required,omitempty"`
	TaxShippingNotice *data.TaxShippingNotice `json:"tax_shipping_notice,omitempty"`
	DeliveryTime      *data.DeliveryTime      `json:"delivery_time,omitempty"`
	UnitPrice         *data.UnitPrice         `json:"unit_price,omitempty"`
	LowestPriorPrice  *int64                  `json:"lowest_prior_price,omitempty"`
	CompareAtSubtotal *int64                  `json:"compare_at_subtotal,omitempty"`
	Total             int64                   `json:"total"`
	// MaxQuantity is the most this line can hold (stock, "sold
	// individually", a per-order cap); 0 when there is no limit.
	MaxQuantity int `json:"max_quantity,omitempty"`
}

type Discount struct {
	GiftValue *int64 `json:"gift_value,omitempty"`
	Code      string `json:"code"`
	Method    string `json:"method"`
	Title     string `json:"title"`
	// Amount is what the offer takes off the merchandise, on the basis the cart shows.
	Amount int64 `json:"amount"`
	// ShippingAmount is what the offer takes off delivery, on the same basis. shipping_total already has
	// it taken off, so a summary names it and never subtracts it again.
	ShippingAmount int64 `json:"shipping_amount,omitempty"`
}

type challengeKey struct{}

const (
	ChallengeVerified = "verified"
	ChallengeNone     = "none"
)

// WithChallenge records the edge guard's challenge verdict for the request. Only the guard sets it: the
// value never comes from a client header.
func WithChallenge(ctx context.Context, state string) context.Context {
	return context.WithValue(ctx, challengeKey{}, state)
}

// ChallengeFrom is the verdict WithChallenge recorded, or "".
func ChallengeFrom(ctx context.Context) string {
	state, _ := ctx.Value(challengeKey{}).(string)
	return state
}

type CheckoutFee struct {
	Name  string `json:"name"`
	Total int64  `json:"total"`
	Tax   int64  `json:"tax"`
}

// BuyerLocation includes only the location details available to this buyer.
type BuyerLocation struct {
	BillingAddress map[string]string `json:"billing_address,omitempty"`
	DepositPercent int               `json:"deposit_percent,omitempty"`
	ID             string            `json:"id"`
	Company        string            `json:"company"`
	Name           string            `json:"name"`
	Terms          int               `json:"terms"`
	Review         bool              `json:"review"`
	Flexible       bool              `json:"flexible"`
	Address        map[string]string `json:"address"`
	Revision       string            `json:"revision"`
}

// CompanyDeposit amounts use the same minor units as the cart and order.
type CompanyDeposit struct {
	BalanceDueAt string `json:"balance_due_at,omitempty"`
	Percent      int    `json:"percent"`
	Amount       int64  `json:"amount"`
	Balance      int64  `json:"balance"`
	Terms        int    `json:"terms"`
	Received     bool   `json:"received,omitempty"`
	Settled      bool   `json:"settled,omitempty"`
}

// Checkout contains the cart and the information needed for placement.
type Checkout struct {
	CompanyDeposit       *CompanyDeposit           `json:"company_deposit,omitempty"`
	CompanyTaxExempt     bool                      `json:"company_tax_exempt,omitempty"`
	CompanyReverseCharge bool                      `json:"company_reverse_charge,omitempty"`
	Locations            []BuyerLocation           `json:"company_locations,omitempty"`
	LocationID           string                    `json:"company_location_id,omitempty"`
	DigitalOnly          bool                      `json:"digital_only,omitempty"`
	CalculatedShipping   bool                      `json:"-"`
	ShowFinalSummary     bool                      `json:"show_final_summary,omitempty"`
	Fees                 []CheckoutFee             `json:"fees,omitempty"`
	PolicyLinks          []data.Policy             `json:"policy_links,omitempty"`
	PolicyIntroduction   string                    `json:"policy_introduction,omitempty"`
	Acknowledgements     []CheckoutAcknowledgement `json:"acknowledgements,omitempty"`
	OrderButtonLabel     string                    `json:"order_button_label,omitempty"`
	Cart                 Cart                      `json:"cart"`
	BillingAddress       map[string]any            `json:"billing_address"`
	ShippingAddress      map[string]any            `json:"shipping_address"`
	NeedsShipping        bool                      `json:"needs_shipping"`
	NeedsPayment         bool                      `json:"needs_payment"`
	ShippingPackages     []ShippingPackage         `json:"shipping_packages"`
	PaymentMethods       []string                  `json:"payment_methods"`
	// MollieMethods are the Mollie methods this cart can pay with (asked of Mollie with the cart's amount, currency and billing country; payments-mollie.md).
	MollieMethods []MollieOffer `json:"mollie_methods,omitempty"`
	Problems      []Problem     `json:"problems"`
}

type ShippingPackage struct {
	PackageID string         `json:"package_id"`
	Name      string         `json:"name"`
	Items     []PackageItem  `json:"items"`
	Rates     []ShippingRate `json:"rates"`
}

type PackageItem struct {
	Key      string `json:"key"`
	Name     string `json:"name"`
	Quantity int    `json:"quantity"`
}

// ShippingRate is one delivery rate on offer. It also carries its transit
// time and the shipments of a split order (shipping.md "Presentation"): a flat
// or order amount rate charges one shipment and marks the others included.
type ShippingRate struct {
	RateID       string         `json:"rate_id"`
	Name         string         `json:"name"`
	Description  string         `json:"description"`
	DeliveryTime string         `json:"delivery_time"`
	TransitTime  *TransitTime   `json:"transit_time"`
	Shipments    []RateShipment `json:"shipments"`
	Price        int64          `json:"price"`
	Taxes        int64          `json:"taxes"`
	Selected     bool           `json:"selected"`
	// Pickup is set on a pickup option's rate (pickup-points.md "Shopper-facing Storefront API").
	Pickup *RatePickup `json:"pickup,omitempty"`
}

// PickupCarrier is a carrier that can take this package to a pickup point.
type PickupCarrier struct {
	Code string `json:"code"`
	Name string `json:"name"`
}

// SelectedPoint is the point chosen for a pickup rate, as the cart session keeps it, with the post number the
// shopper gave.
type SelectedPoint struct {
	ID              string `json:"id"`
	Carrier         string `json:"carrier"`
	CarrierName     string `json:"carrier_name"`
	Name            string `json:"name"`
	Type            string `json:"type"`
	Street          string `json:"street"`
	HouseNumber     string `json:"house_number"`
	Postcode        string `json:"postcode"`
	City            string `json:"city"`
	Country         string `json:"country"`
	PostNumber      string `json:"post_number"`
	PostNumberValue string `json:"post_number_value"`
}

// RatePickup is a pickup rate's carriers and chosen point. Grams is the package's weight, for the point
// search; it never reaches the browser. Parcels is how many parcels the package goes to the point in (one per stock
// location; 1 when unknown): lockers take one, so a rate of several offers no locker.
type RatePickup struct {
	Carriers []PickupCarrier `json:"carriers"`
	Point    *SelectedPoint  `json:"point"`
	Parcels  int             `json:"parcels"`
	Grams    int             `json:"-"`
}

// TransitTime is business days in transit.
type TransitTime struct {
	Minimum int `json:"minimum"`
	Maximum int `json:"maximum"`
}

type RateShipment struct {
	Items       []ShipmentItem `json:"items"`
	Price       int64          `json:"price"`
	Included    bool           `json:"included"`
	TransitTime *TransitTime   `json:"transit_time"`
}

type ShipmentItem struct {
	Key      string `json:"key"`
	Quantity int    `json:"quantity"`
}

type ShortfallValue struct {
	AmountMinor      int64  `json:"amount_minor"`
	Currency         string `json:"currency"`
	CurrencyDecimals int    `json:"currency_decimals"`
}
type Problem struct {
	Params  *ShortfallValue `json:"params,omitempty"`
	Code    string          `json:"code"`
	Message string          `json:"message"`
}

// CustomerInput sets the cart's addresses; nil keeps an address.
type CustomerInput struct {
	LocationID      *string        `json:"company_location_id,omitempty"`
	BillingAddress  map[string]any `json:"billing_address,omitempty"`
	ShippingAddress map[string]any `json:"shipping_address,omitempty"`
}

type KeyValue struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// SubmitInput is a checkout submit (storefront-api.openapi.yaml, CheckoutSubmit).
type SubmitInput struct {
	LocationID, LocationRevision, PO string
	MarketingExpires                 int64
	AcceptedAcknowledgements         []string
	BillingAddress                   map[string]any
	ShippingAddress                  map[string]any
	CustomerNote                     string
	AdditionalFields                 map[string]any
	PaymentMethod                    string
	PaymentData                      []KeyValue
	ExpectedTotal                    int64
	Marketing                        *Marketing
	Attribution                      *Attribution
	// Session is the storefront session the order converts (analytics.md "Converted sessions").
	Session *Session
}

type Result struct {
	WithdrawalCookie string      `json:"-"`
	Order            ResultOrder `json:"order"`
	Payment          Payment     `json:"payment"`
}

type ResultOrder struct {
	// ID is the order's internal id: the server uses it, the browser never gets it (order-numbers.md).
	ID     string `json:"-"`
	Number string `json:"number"`
	Status string `json:"status"`
	// ReceivedURL is the order-received address; the order key reaches the
	// browser only inside it (storefront-api CheckoutResult.order.received_url).
	ReceivedURL string `json:"received_url"`
	Key         string `json:"-"`
}

type Payment struct {
	Status      string      `json:"status"`
	RedirectURL string      `json:"redirect_url"`
	NextAction  *NextAction `json:"next_action,omitempty"`
}

// NextAction is what the shopper must do before payment completes,
// provider-neutral (storefront-api CheckoutResult.payment.next_action).
type NextAction struct {
	Type     string            `json:"type"`
	Provider string            `json:"provider"`
	Data     map[string]string `json:"data"`
}

// CheckoutError is a checkout failure in the contract's terms
// (storefront-api.openapi.yaml, CheckoutError).
type CheckoutError struct {
	Status  int
	Code    string
	Message string
	Fields  []FieldError
	// SessionEnded: the customer's session has ended; the platform
	// drops the customer cookie too.
	SessionEnded bool
	// RetryAfter is how long, in seconds, a refused new payment or a limited pickup point request waits (1–3600; 0
	// when not given); RetryField names its detail ("payment" when empty, "pickup").
	RetryAfter int
	RetryField string
}

func (e *CheckoutError) Error() string { return fmt.Sprintf("checkout %d %s", e.Status, e.Code) }
