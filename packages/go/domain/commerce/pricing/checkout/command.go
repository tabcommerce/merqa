// Package checkout defines the native checkout command and receipt shared by the engine services.
package checkout

import (
	"crypto/sha256"
	"encoding/json"
	"slices"
	"time"
)

type PolicyPage struct {
	ID              int64    `json:"id"`
	NativeTitle     string   `json:"native_title"`
	NativePath      string   `json:"native_path"`
	NativeDigest    string   `json:"native_digest"`
	LocalizedDigest string   `json:"localized_digest"`
	Title           string   `json:"title"`
	URL             string   `json:"url"`
	Revisions       []string `json:"revisions"`
}

type CheckoutPolicy struct {
	Market   string                `json:"market"`
	Locale   string                `json:"locale"`
	Pages    map[string]PolicyPage `json:"pages"`
	Accepted []string              `json:"accepted"`
}

type CheckoutReview struct {
	Actor   string
	Receipt string
	Holds   []string
}

type CheckoutProjection struct {
	Review                                 *CheckoutReview `json:",omitempty"`
	Store, Site, Signer, Checkout, Command string
	Operation                              string
	ReadOnly                               bool
	Revision, Attempt, Order, Version      int64
	Generation                             int64
	Quote                                  PrepareQuote
	Fingerprint                            string
	Expires                                time.Time
	Reference                              string
	Owners                                 map[int64]int64
}

type CheckoutLineIDs struct {
	Items    []int64 `json:"items"`
	Shipping []int64 `json:"shipping"`
}

type CheckoutWitness struct {
	Checkout                       string          `json:",omitempty"`
	Revision, Attempt              int64           `json:",omitempty"`
	Reservations                   json.RawMessage `json:",omitempty"`
	DisplayNumber, PrivateOrderKey string
	Refused                        bool
	OriginalLines                  CheckoutLineIDs
	Command                        string
	Order, Version                 int64
	Stock, Projection              string
	Holds                          []string
	Paid, Renewed                  bool
	Until                          time.Time
}

const CheckoutRelayPath = "/internal/payments/checkout-native"

func CheckoutRelayDigest(nonce string, body []byte) [32]byte {
	h := sha256.New()
	h.Write([]byte("merqa-checkout-relay-v1\x00" + nonce + "\x00"))
	h.Write(body)
	return [32]byte(h.Sum(nil))
}

func ValidHoldReasons(reasons []string) bool {
	if reasons == nil || len(reasons) > 4 {
		return false
	}
	slices.Sort(reasons)
	for i, reason := range reasons {
		if i > 0 && reason == reasons[i-1] {
			return false
		}
		switch reason {
		case "dispute", "manual_review", "stock_shortfall", "unconfirmed_transfer":
		default:
			return false
		}
	}
	return true
}

type CaptureComparison struct {
	Result   string   `json:"result" enum:"source_unavailable,not_found,identity_mismatch,in_progress,native_mismatch,capture_mismatch,refund_mismatch,stock_shortfall,stock_unverified,hold_pending,hold,refund_pending,matches"`
	Version  int64    `json:"native_version,omitempty"`
	Reasons  []string `json:"native_holds,omitempty"`
	Received *int64   `json:"native_received_minor,omitempty"`
	Refunded *int64   `json:"native_refunded_minor,omitempty"`
	Paid     *bool    `json:"native_paid_marker,omitempty"`
	Deducted *bool    `json:"native_stock_deducted,omitempty"`
}

// Money is decimal text at the precision observed by the quote engine.
type CheckoutCustomer struct {
	ID    int64  `json:"id"`
	Email string `json:"email"`
}
type CheckoutOrderInputs struct {
	TotalMinor  int64                     `json:"total_minor"`
	TaxMinor    int64                     `json:"tax_minor"`
	Scale       int                       `json:"scale"`
	SessionHash string                    `json:"session_hash,omitempty"`
	Customer    *CheckoutCustomer         `json:"customer,omitempty"`
	Note        string                    `json:"note,omitempty"`
	Fields      map[string]map[string]any `json:"fields,omitempty"`
}

type PrepareQuote struct {
	PaymentPart      string              `json:"payment_part,omitempty"`
	Inputs           CheckoutOrderInputs `json:"inputs,omitzero"`
	Policy           *CheckoutPolicy     `json:"policy,omitempty"`
	Currency         string              `json:"currency"`
	ExchangeRate     string              `json:"exchange_rate"`
	PricesIncludeTax bool                `json:"prices_include_tax"`
	PaymentMethod    string              `json:"payment_method"`
	Billing          map[string]string   `json:"billing_address"`
	ShippingAddress  map[string]string   `json:"shipping_address,omitempty"`
	Totals           map[string]string   `json:"totals"`
	Items            []PrepareItem       `json:"items"`
	Shipping         []PrepareShipping   `json:"shipping"`
	Taxes            []PrepareTax        `json:"taxes"`
	Coupons          []PrepareCoupon     `json:"coupons"`
}
type PrepareAmount struct {
	Rate   int64  `json:"rate_id"`
	Amount string `json:"amount"`
}
type PrepareItem struct {
	Product       int64           `json:"product_id"`
	Variant       int64           `json:"variation_id,omitempty"`
	Quantity      int64           `json:"quantity"`
	Subtotal      string          `json:"subtotal"`
	Total         string          `json:"total"`
	Taxes         []PrepareAmount `json:"taxes"`
	SubtotalTaxes []PrepareAmount `json:"subtotal_taxes"`
}
type PrepareShipping struct {
	Rate  string          `json:"rate_id"`
	Total string          `json:"total"`
	Taxes []PrepareAmount `json:"taxes"`
}
type PrepareTax struct {
	Rate     int64  `json:"rate_id"`
	Item     string `json:"item"`
	Shipping string `json:"shipping"`
}
type PrepareCoupon struct {
	ID       int64  `json:"id"`
	Code     string `json:"code"`
	Discount string `json:"discount"`
	Tax      string `json:"discount_tax"`
}

// RefundWitness is Jobs' attestation of the verified native receipt, not a funds decision.
type RefundWitness struct {
	Command            string `json:"command_id"`
	Order              int64  `json:"order_id"`
	Refund             int64  `json:"refund_id"`
	PriorRefundsSHA256 string `json:"prior_refunds_sha256"` // Sorted decimal native IDs excluding Refund, comma separated.
	Version            int64  `json:"version"`              // Frozen command's committed receipt version.
	ObservedVersion    int64  `json:"observed_version"`     // Current version at which its native funds evidence was verified.
}

type HoldWitness struct {
	Command         string   `json:"command_id"`
	Order           int64    `json:"order_id"`
	Version         int64    `json:"version"`
	ObservedVersion int64    `json:"observed_version"`
	Reasons         []string `json:"hold_reasons"`
	Retained        bool     `json:"dispute_retained,omitempty"`
}

// HoldPermit is a one-use decision made after Jobs reads the order journal.
type HoldPermit struct {
	Policy string `json:"policy"` // post_original or retain_dispute
	Wake   string `json:"wake"`
}
