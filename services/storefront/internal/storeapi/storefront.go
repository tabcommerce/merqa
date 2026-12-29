package storeapi

import (
	"tabcommerce.io/domain/storefront/data"
)

type AccountOrders struct {
	Orders []AccountOrder `json:"orders"`
	Page   int            `json:"page"`
	Pages  int            `json:"pages"`
	Total  int            `json:"total"`
}

// AccountOrder is an order history row; Total is minor units in Currency.
type AccountOrder struct {
	ID               string `json:"id"`
	Number           string `json:"number"`
	CreatedAt        string `json:"created_at"`
	Status           string `json:"status"`
	StatusName       string `json:"status_name"`
	Total            int64  `json:"total"`
	Currency         string `json:"currency"`
	CurrencyDecimals int    `json:"currency_decimals"`
	TotalFormatted   string `json:"total_formatted"`
	ItemCount        int    `json:"item_count"`
	NeedsPayment     bool   `json:"needs_payment"`
	// OrderKey opens the pay page while the order needs payment ("" otherwise).
	OrderKey string `json:"order_key"`
	// Items are the first line items (at most 4) as the order list shows them.
	Items []OrderPreview `json:"items"`
	// ShipmentState is none, partial or shipped (fulfillments against what is left to ship).
	ShipmentState string `json:"shipment_state"`
}

// OrderPreview is a line item in the order list: name, quantity, thumbnail ("" without one).
type OrderPreview struct {
	Name     string `json:"name"`
	Quantity int    `json:"quantity"`
	Image    string `json:"image"`
}

// CustomerField is one of the customer's own fields the merchant made visible (custom-data.md).
type CustomerField struct {
	Namespace string `json:"namespace"`
	Key       string `json:"key"`
	Name      string `json:"name"`
	Type      string `json:"type"`
	// Value is a string, or a bool for boolean fields.
	Value any `json:"value"`
}

// AccountOrderDetail is the order-received order plus what happened to it
// since: the notes the customer may see, shipments, returns, refunds and an
// exchange's source order. LineItems replaces the embedded lines with ids.
type AccountOrderDetail struct {
	ReceivedOrder
	LineItems       []AccountLine        `json:"line_items"`
	Shipments       []Shipment           `json:"shipments"`
	Returns         []OrderReturn        `json:"returns"`
	Refunds         []OrderRefund        `json:"refunds"`
	ReplacementFor  *OrderLink           `json:"replacement_for"`
	ServiceRequests OrderServiceRequests `json:"service_requests"`
	Updates         []OrderUpdate        `json:"updates"`
	OrderKey        string               `json:"order_key"`
}

// AccountLine is an order line with its line id, the units refunded or returned (received)
// and the review it can take: write, edit or none (customer-account-pages.md "Product review entry").
type AccountLine struct {
	OrderLine
	ID               int64  `json:"id"`
	RefundedQuantity int    `json:"refunded_quantity"`
	ReturnedQuantity int    `json:"returned_quantity"`
	Review           string `json:"review"`
}

// LineQuantity is a number of units of one order line.
type LineQuantity struct {
	LineID   int64 `json:"line_id"`
	Quantity int   `json:"quantity"`
}

// Shipment is a fulfillment: shipped (with carrier and tracking) or preparing.
type Shipment struct {
	ID             string         `json:"id"`
	Status         string         `json:"status"`
	Carrier        string         `json:"carrier"`
	TrackingNumber string         `json:"tracking_number"`
	TrackingURL    string         `json:"tracking_url"`
	ShippedAt      string         `json:"shipped_at"`
	Items          []LineQuantity `json:"items"`
}

// OrderReturn is a return the merchant authorized: open, partially_received, received, closed or cancelled.
type OrderReturn struct {
	ID          string       `json:"id"`
	Status      string       `json:"status"`
	CreatedAt   string       `json:"created_at"`
	Items       []ReturnLine `json:"items"`
	Replacement *OrderLink   `json:"replacement"`
}

type ReturnLine struct {
	LineID   int64 `json:"line_id"`
	Quantity int   `json:"quantity"`
	Received int   `json:"received"`
}

// OrderRefund is a refund: amount in minor units, its reason and the refunded lines.
type OrderRefund struct {
	ID        string         `json:"id"`
	Amount    int64          `json:"amount"`
	Reason    string         `json:"reason"`
	CreatedAt string         `json:"created_at"`
	Items     []LineQuantity `json:"items"`
}

// OrderLink is another order of the same customer; Status and StatusName are set for replacements.
type OrderLink struct {
	ID         string `json:"id"`
	Number     string `json:"number"`
	Status     string `json:"status,omitempty"`
	StatusName string `json:"status_name,omitempty"`
}

// OrderUpdate is a line of the order's timeline. Text is as it was written (English for Merqa's own
// events, the merchant's words for a note); Kind and Params name Merqa's own events so a page writes
// them in the shopper's language: order_placed, cancelled {reason}, shipment_created and
// shipment_updated {count, carrier, tracking}.
type OrderUpdate struct {
	Date   string            `json:"date"`
	Text   string            `json:"text"`
	Kind   string            `json:"kind,omitempty"`
	Params map[string]string `json:"params,omitempty"`
}

// CustomerAddress uses the checkout's field names; Email is billing only.
type CustomerAddress struct {
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
	Company   string `json:"company"`
	Address1  string `json:"address_1"`
	Address2  string `json:"address_2"`
	City      string `json:"city"`
	State     string `json:"state"`
	Postcode  string `json:"postcode"`
	Country   string `json:"country"`
	Phone     string `json:"phone"`
	Email     string `json:"email,omitempty"`
}

type AddressCountry struct {
	Code   string `json:"code"`
	Name   string `json:"name"`
	States []struct {
		Code string `json:"code"`
		Name string `json:"name"`
	} `json:"states"`
	// StateLabel and PostcodeLabel are the country's labels (State, Province, County…; ZIP Code, Postcode…); "" when the country has none.
	StateLabel    string `json:"state_label"`
	PostcodeLabel string `json:"postcode_label"`
}

type CustomerAddresses struct {
	Billing   CustomerAddress `json:"billing"`
	Shipping  CustomerAddress `json:"shipping"`
	Countries struct {
		Billing  []AddressCountry `json:"billing"`
		Shipping []AddressCountry `json:"shipping"`
	} `json:"countries"`
}

type ProfileRequest struct {
	FirstName   string `json:"first_name"`
	LastName    string `json:"last_name"`
	DisplayName string `json:"display_name"`
}

// Wishlist is the customer's wishlist: product ids newest first; Full at the
// limit (50).
type Wishlist struct {
	ProductIDs []int64 `json:"product_ids"`
	Full       bool    `json:"full"`
}

// OrderServiceRequests is what the customer may ask of the order, and what they asked before.
type OrderServiceRequests struct {
	CanReturn bool                  `json:"can_return"`
	CanCancel bool                  `json:"can_cancel"`
	Requests  []OrderServiceRequest `json:"requests"`
}

type OrderServiceRequest struct {
	Response  string `json:"response"`
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Reason    string `json:"reason"`
	CreatedAt string `json:"created_at"`
	Status    string `json:"status"`
}

// Attribution is bounded browser source context; never an identity or payment credential.
type Attribution struct {
	Version int   `json:"v"`
	First   Touch `json:"first"`
	Last    Touch `json:"last"`
}

type Touch struct {
	Time     int64  `json:"t"`
	Path     string `json:"p"`
	Referrer string `json:"r"`
	Source   string `json:"us"`
	Medium   string `json:"um"`
	Campaign string `json:"uc"`
}

// Session is the storefront session a checkout belongs to: its start and the
// dimensions its session beacon was counted under, so the order can be counted
// converted once (packages/contracts/analytics.md "Converted sessions").
// Never a visitor identity.
type Session struct {
	Start int64 `json:"s"`
	// Nonce is the runtime's random per-session id (GA4's session id); the order keeps
	// only its hash as the once-per-session marker. Absent for older visits.
	Nonce   string `json:"n,omitempty"`
	Channel string `json:"channel"`
	Source  string `json:"source"`
	Landing string `json:"landing"`
	Device  string `json:"device"`
	Country string `json:"country"`
}

// CheckoutField is one input of the checkout form (storefront-api CheckoutField).
type CheckoutField struct {
	Key           string        `json:"key"`
	Label         string        `json:"label"`
	OptionalLabel string        `json:"optional_label,omitempty"`
	Type          string        `json:"type"`
	Required      bool          `json:"required"`
	Hidden        bool          `json:"hidden"`
	Conditional   bool          `json:"conditional,omitempty"`
	Autocomplete  string        `json:"autocomplete,omitempty"`
	Options       []FieldOption `json:"options,omitempty"`
	Index         int           `json:"index"`
}

type FieldOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

type Country struct {
	Code   string  `json:"code"`
	Name   string  `json:"name"`
	States []State `json:"states"`
}

type State struct {
	Code string `json:"code"`
	Name string `json:"name"`
}

type LocaleRule struct {
	Pattern  string  `json:"pattern,omitempty"`
	Label    *string `json:"label,omitempty"`
	Required *bool   `json:"required,omitempty"`
	Hidden   *bool   `json:"hidden,omitempty"`
	Index    *int    `json:"index,omitempty"`
}

type PaymentMethod struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description"`
	// HasFields: the method renders inputs of its own on a checkout page.
	HasFields bool `json:"has_fields"`
	// Component and Config: Project W gateways name the checkout page
	// component that collects the payment, with its public configuration.
	Component string         `json:"component,omitempty"`
	Config    map[string]any `json:"config,omitempty"`
}

// CheckoutForm is what a checkout page needs to render its inputs
// (storefront-api checkout/form).
type CheckoutAcknowledgement struct {
	ID       string        `json:"id"`
	Text     string        `json:"text"`
	Required bool          `json:"required"`
	Links    []data.Policy `json:"links"`
	Proof    string        `json:"proof"`
}

type CheckoutForm struct {
	Acknowledgements []CheckoutAcknowledgement `json:"acknowledgements,omitempty"`
	Fields           struct {
		Contact []CheckoutField `json:"contact"`
		Address []CheckoutField `json:"address"`
		Order   []CheckoutField `json:"order"`
	} `json:"fields"`
	Countries         []Country                        `json:"countries"`
	ShippingCountries []string                         `json:"shipping_countries"`
	AddressLocale     map[string]map[string]LocaleRule `json:"address_locale"`
	PaymentMethods    []PaymentMethod                  `json:"payment_methods"`
}

// SupportedGateway is the list of checkout integrations Merqa can complete.
// The enabled methods are further restricted by store, cart, order and market.
func SupportedGateway(id string) bool {
	switch id {
	case "cod", "bacs", "cheque", "merqa_test", "merqa_paypal", "merqa_stripe", "merqa_mollie":
		return true
	default:
		return false
	}
}

// CheckoutStatus is where a cart's checkout stands (storefront-api
// /storefront/checkout/status). OrderKey stays on the platform.
type CheckoutStatus struct {
	State string `json:"state"`
	Order *struct {
		ID              string `json:"id"`
		Number          string `json:"number"`
		Status          string `json:"status"`
		NeedsPayment    bool   `json:"needs_payment"`
		AwaitingPayment bool   `json:"awaiting_payment"`
		OrderKey        string `json:"order_key"`
		Total           int64  `json:"total"`
		Currency        string `json:"currency"`
		// Created is when the order was created (Unix seconds); 0 when unknown.
		Created int64 `json:"created"`
		// PaymentFailure "code": Stripe refused the order's one-time code (BLIK).
		PaymentFailure string `json:"payment_failure,omitempty"`
		// PaymentFailureAt is when the payment failed (Unix seconds): a cart's failed order may be placed again, so Created says nothing.
		PaymentFailureAt int64 `json:"payment_failure_at,omitempty"`
	} `json:"order"`
}

// PaymentCompletion is the cart's order after the payment provider was asked
// (storefront-api checkout/payment).
type PaymentAction struct {
	Type     string            `json:"type"`
	Provider string            `json:"provider"`
	Data     map[string]string `json:"data"`
}

type PaymentCompletion struct {
	NextAction  *PaymentAction `json:"next_action,omitempty"`
	OrderID     string         `json:"order_id"`
	OrderNumber string         `json:"order_number"`
	OrderKey    string         `json:"order_key"`
	Status      string         `json:"status"`
	Payment     string         `json:"payment"`
	Message     string         `json:"message"`
	// Reason "code_declined": Stripe refused the attempt's one-time code (BLIK).
	Reason string `json:"reason,omitempty"`
}

// MarketingShopper identifies a confirmed subscription without disclosing its address.
type MarketingShopper struct {
	Known          bool  `json:"known"`
	SubscriptionID int64 `json:"subscription_id"`
}

type Customer struct {
	ID          int64  `json:"id"`
	Email       string `json:"email"`
	FirstName   string `json:"first_name"`
	LastName    string `json:"last_name"`
	DisplayName string `json:"display_name"`
}

type CustomerSession struct {
	Customer *Customer `json:"customer"`
	// CreatesAccounts: a first sign-in with a new address creates the account
	// (the store's own customers accept every address).
	CreatesAccounts bool `json:"creates_accounts"`
}

// SignIn is a new session.
type SignIn struct {
	Customer  Customer `json:"customer"`
	Session   string   `json:"session"`
	Expires   int64    `json:"expires"`
	CartToken string   `json:"cart_token"`
}

// CodeSent says when another code may be asked for (seconds).
type CodeSent struct {
	ResendAfter int `json:"resend_after"`
}

type DiscoveryEvent struct {
	ID       string `json:"id" format:"uuid"`
	Kind     string `json:"kind" enum:"search,recommendation_impression,recommendation_click"`
	Query    string `json:"query,omitempty" minLength:"2" maxLength:"100"`
	SourceID int64  `json:"source_id,omitempty" minimum:"1"`
	TargetID int64  `json:"target_id,omitempty" minimum:"1"`
	Group    string `json:"group,omitempty" enum:"related,complementary"`
}

type DiscoveryResult struct {
	Accepted bool `json:"accepted"`
}

type CommentInput struct {
	ArticleID int64  `json:"article_id" minimum:"1"`
	Name      string `json:"name" minLength:"1" maxLength:"100"`
	Email     string `json:"email" format:"email" maxLength:"254"`
	Text      string `json:"text" minLength:"1" maxLength:"5000"`
	Key       string `json:"idempotency_key" pattern:"^[A-Za-z0-9_-]{16,100}$"`
}

type CommentQuery struct {
	ArticleID int64 `json:"article_id" minimum:"1"`
	Page      int   `json:"page,omitempty" minimum:"1" maximum:"10000" default:"1"`
}

type Comment struct {
	ID        int64  `json:"id"`
	Author    string `json:"author"`
	Text      string `json:"text"`
	CreatedAt string `json:"created_at"`
}

type CommentList struct {
	Items        []Comment `json:"items"`
	Total        int       `json:"total"`
	Page         int       `json:"page"`
	Pages        int       `json:"pages"`
	CommentsOpen bool      `json:"comments_open"`
}

type FormReceipt struct {
	BrowserToken string `json:"-"`
	Notification string `json:"notification,omitempty"`
	ID           int64  `json:"id"`
	State        string `json:"state"`
}

type ContactInput struct {
	Name   string            `json:"name" minLength:"1" maxLength:"100"`
	Email  string            `json:"email" format:"email" maxLength:"254"`
	Text   string            `json:"text" minLength:"1" maxLength:"5000"`
	Fields map[string]string `json:"fields,omitempty" maxProperties:"20"`
	Key    string            `json:"idempotency_key" pattern:"^[A-Za-z0-9_-]{16,100}$"`
}

type SubscribeInput struct {
	Email   string `json:"email" format:"email" maxLength:"254"`
	Consent bool   `json:"consent"`
	Key     string `json:"idempotency_key" pattern:"^[A-Za-z0-9_-]{16,100}$"`
	Origin  string `json:"origin"`
}

type SubscriptionInput struct {
	Action string `json:"action" enum:"confirm,unsubscribe"`
	Token  string `json:"token" pattern:"^[a-f0-9]{64}$"`
}

type Marketing struct {
	FBP            string `json:"fbp,omitempty"`
	FBC            string `json:"fbc,omitempty"`
	EventSourceURL string `json:"event_source_url"`
}

// OrderReceivedRequest asks for the order-received page's order
// (storefront-api orders/receipt). The order key is the shopper's
// capability; CartToken is their cart and Email what they typed into
// the verification form, all optional.
type OrderReceivedRequest struct {
	Customer *Customer `json:"-"`
	// OrderID is set only for an address issued before key-only links; the key alone names the order.
	OrderID   int64  `json:"order_id,omitempty"`
	Key       string `json:"key"`
	CartToken string `json:"cart_token,omitempty"`
	Email     string `json:"email,omitempty"`
	// CustomerSession is the signed-in shopper's session: their own orders open.
	CustomerSession string `json:"customer_session,omitempty"`
}

// OrderReceived is the order, or what the shopper must do first: State is
// order, verify_email or login_required. A missing order or wrong key is a
// 404 *Error with code merqa_no_order.
type OrderReceived struct {
	State  string         `json:"state"`
	Failed bool           `json:"failed"`
	Order  *ReceivedOrder `json:"order"`
}

// ReceivedOrder amounts are integers in the order currency's minor units.
type DisplayDiscount struct {
	GiftValue *int64 `json:"gift_value,omitempty"`
	Code      string `json:"code"`
	Method    string `json:"method"`
	Title     string `json:"title"`
	Amount    int64  `json:"amount"`
}

// DiscountDisplay contains presentation amounts. Accounting line totals include all allocated discounts.
type DiscountDisplay struct {
	Subtotal  int64                        `json:"subtotal"`
	Lines     map[string][]DisplayDiscount `json:"lines"`
	Discounts []DisplayDiscount            `json:"discounts"`
}

// CompanyPurchase is the agreement recorded at checkout, without internal
// catalog identifiers or policy revisions.
type CompanyPurchase struct {
	LocationID    string `json:"location_id"`
	Company       string `json:"company"`
	Location      string `json:"location"`
	PO            string `json:"po"`
	Terms         int    `json:"terms"`
	Review        bool   `json:"review"`
	TaxExempt     bool   `json:"tax_exempt,omitempty"`
	ReverseCharge bool   `json:"reverse_charge,omitempty"`
}

type ReceivedOrder struct {
	CompanyPurchase  *CompanyPurchase `json:"company_purchase,omitempty"`
	CompanyDeposit   *CompanyDeposit  `json:"company_deposit,omitempty"`
	ConfirmationSent bool             `json:"confirmation_sent,omitempty"`
	WithdrawalURL    string           `json:"withdrawal_url,omitempty"`
	DiscountDisplay  *DiscountDisplay `json:"discount_display,omitempty"`
	// ID is the order's internal id, for the server (paying an order); cleared before an answer reaches the browser.
	ID                  string        `json:"id,omitempty"`
	Number              string        `json:"number"`
	Status              string        `json:"status"`
	StatusName          string        `json:"status_name"`
	CreatedAt           string        `json:"created_at"`
	Currency            string        `json:"currency"`
	CurrencyDecimals    int           `json:"currency_decimals"`
	CurrencySymbol      string        `json:"currency_symbol"`
	Email               string        `json:"email"`
	CustomerNote        string        `json:"customer_note"`
	PaymentMethod       string        `json:"payment_method"`
	PaymentMethodTitle  string        `json:"payment_method_title"`
	ShippingMethods     []string      `json:"shipping_methods"`
	NeedsPayment        bool          `json:"needs_payment"`
	PaymentInstructions string        `json:"payment_instructions"`
	BankAccounts        []BankAccount `json:"bank_accounts"`
	Totals              OrderTotals   `json:"totals"`
	// TaxIncluded: the lines, subtotal, discount and shipping carry their tax, as the checkout showed them;
	// Totals.Tax is then held in the total, never added to it.
	TaxIncluded     bool         `json:"tax_included"`
	LineItems       []OrderLine  `json:"line_items"`
	BillingAddress  OrderAddress `json:"billing_address"`
	ShippingAddress OrderAddress `json:"shipping_address"`
	// PaymentState is where the money stands (paid, processing, awaiting_action, failed, disputed,
	// refunded, none); empty when unknown, and then absent from the answer.
	PaymentState string `json:"payment_state,omitempty"`
	// BankTransfer is what the shopper types into a banking app for an awaiting provider bank transfer (Mollie): the
	// page labels each value in the shopper's language (order-received-page.md "Bank transfer"); absent otherwise.
	BankTransfer *BankTransfer `json:"bank_transfer,omitempty"`
	// PickupPoint names where a pickup order is collected (its shipping address is the point); nil for any other order
	// and when unknown, and then absent (pickup-points.md "Public order read").
	PickupPoint *ReceivedPickupPoint `json:"pickup_point,omitempty"`
}

// BankTransfer is an awaiting transfer's details; Amount is in the order currency's minor units.
type BankTransfer struct {
	Reference     string `json:"reference"`
	Amount        int64  `json:"amount"`
	Currency      string `json:"currency"`
	AccountHolder string `json:"account_holder"`
	IBAN          string `json:"iban"`
	BIC           string `json:"bic"`
}

// ReceivedPickupPoint is the point as the shopper's pages show it: no post number, provider ID or typed recipient.
type ReceivedPickupPoint struct {
	CarrierName string `json:"carrier_name"`
	Name        string `json:"name"`
	Type        string `json:"type"`
	Street      string `json:"street"`
	HouseNumber string `json:"house_number"`
	Postcode    string `json:"postcode"`
	City        string `json:"city"`
	Country     string `json:"country"`
}

type BankAccount struct {
	AccountName   string `json:"account_name"`
	BankName      string `json:"bank_name"`
	AccountNumber string `json:"account_number"`
	SortCode      string `json:"sort_code"`
	IBAN          string `json:"iban"`
	BIC           string `json:"bic"`
}

type OrderTotals struct {
	Subtotal int64 `json:"subtotal"`
	Discount int64 `json:"discount"`
	Shipping int64 `json:"shipping"`
	Tax      int64 `json:"tax"`
	Total    int64 `json:"total"`
	Refunded int64 `json:"refunded"`
}

type OrderLine struct {
	Customization []CustomizationValue `json:"customization,omitempty"`
	Virtual       bool                 `json:"virtual,omitempty"`
	Digital       bool                 `json:"digital,omitempty"`
	FeedIDs       map[string]string    `json:"feed_ids,omitempty"`
	ProductID     int64                `json:"product_id"`
	VariationID   int64                `json:"variation_id"`
	Name          string               `json:"name"`
	SKU           string               `json:"sku"`
	Quantity      int                  `json:"quantity"`
	Subtotal      int64                `json:"subtotal"`
	Total         int64                `json:"total"`
	Image         string               `json:"image"`
	Attributes    []OrderAttribute     `json:"attributes"`
}

type OrderAttribute struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// OrderAddress is empty (all fields "") when the order has none.
type OrderAddress struct {
	FirstName   string `json:"first_name"`
	LastName    string `json:"last_name"`
	Company     string `json:"company"`
	Address1    string `json:"address_1"`
	Address2    string `json:"address_2"`
	City        string `json:"city"`
	State       string `json:"state"`
	StateCode   string `json:"state_code"`
	Postcode    string `json:"postcode"`
	Country     string `json:"country"`
	CountryCode string `json:"country_code"`
	Phone       string `json:"phone"`
}

// OrderPayRequest asks what the pay page of an existing order may show
// (storefront-api "Order payment"), under the order-pay access rules.
type OrderPayRequest struct {
	OrderID         int64  `json:"order_id,omitempty"`
	Key             string `json:"key"`
	CartToken       string `json:"cart_token,omitempty"`
	Email           string `json:"email,omitempty"`
	CustomerSession string `json:"customer_session,omitempty"`
}

// MollieOffer is one Mollie method a payment can use (payments-mollie.md "Checkout data").
type MollieOffer struct {
	ID       string  `json:"id"`
	Title    string  `json:"title"`
	Delayed  bool    `json:"delayed"`
	Minimum  string  `json:"minimum"`
	Maximum  *string `json:"maximum"`
	Currency string  `json:"currency"`
}

// OrderPay: State is pay, paid, verify_email or login_required. Order,
// BillingEmail and PaymentMethods come only with pay.
type OrderPay struct {
	PaymentPart      string                    `json:"payment_part,omitempty"`
	AmountDue        int64                     `json:"amount_due,omitempty"`
	Acknowledgements []CheckoutAcknowledgement `json:"acknowledgements,omitempty"`
	State            string                    `json:"state"`
	Failed           bool                      `json:"failed"`
	Order            *ReceivedOrder            `json:"order"`
	BillingEmail     string                    `json:"billing_email"`
	PaymentMethods   []PaymentMethod           `json:"payment_methods"`
	// MollieMethods: the Mollie methods for this order's total, currency and billing country.
	MollieMethods []MollieOffer `json:"mollie_methods,omitempty"`
	// AdditionalFields and BillingAdditional are the order's stored checkout field values, sent back when paying.
	AdditionalFields  map[string]any `json:"additional_fields"`
	BillingAdditional map[string]any `json:"billing_additional"`
}

type SitemapSummary struct {
	PageSize int            `json:"page_size"`
	Counts   map[string]int `json:"counts"`
}

type SitemapEntry struct {
	URL string `json:"url"`
	// UpdatedAt is UTC (RFC 3339); nil when unknown.
	UpdatedAt *string `json:"updated_at"`
}

type WithdrawalStatement struct {
	Name           string `json:"name" minLength:"1" maxLength:"100"`
	OrderReference string `json:"order_reference" minLength:"1" maxLength:"160"`
	Email          string `json:"email" format:"email" maxLength:"254"`
	Part           string `json:"part" required:"false" maxLength:"2000"`
}

type WithdrawalInput struct {
	WithdrawalStatement
	Key          string `json:"idempotency_key" pattern:"^[A-Za-z0-9_-]{16,100}$"`
	Confirmation string `json:"confirmation,omitempty" pattern:"^[a-f0-9]{64}$"`
}

type WithdrawalResult struct {
	Statement    WithdrawalStatement `json:"statement"`
	Confirmation string              `json:"confirmation,omitempty"`
	ReceivedAt   string              `json:"received_at,omitempty"`
}
