package shippinglabels

import (
	"context"
	"net/http"
	"time"
)

type Address struct {
	Name    string `json:"name"`
	Company string `json:"company,omitempty"`
	Street1 string `json:"street1"`
	Street2 string `json:"street2"`
	City    string `json:"city"`
	State   string `json:"state"`
	Zip     string `json:"zip"`
	Country string `json:"country"`
	Phone   string `json:"phone"`
	Email   string `json:"email"`
}

type Parcel struct {
	Length       string `json:"length"`
	Width        string `json:"width"`
	Height       string `json:"height"`
	Weight       string `json:"weight"`
	DistanceUnit string `json:"distance_unit"`
	MassUnit     string `json:"mass_unit"`
}

type Rate struct {
	ID            string `json:"id"`
	Carrier       string `json:"carrier"`
	Service       string `json:"service"`
	Amount        string `json:"amount"`
	Currency      string `json:"currency"`
	EstimatedDays int    `json:"estimated_days,omitempty"`
}

type CustomsItem struct {
	LineItemID    int64  `json:"line_item_id"`
	Description   string `json:"description"`
	Quantity      int    `json:"quantity"`
	NetWeight     string `json:"net_weight" doc:"The whole line: quantity × unit weight"`
	MassUnit      string `json:"mass_unit"`
	ValueAmount   string `json:"value_amount" doc:"The whole line: quantity × unit value"`
	ValueCurrency string `json:"value_currency"`
	OriginCountry string `json:"origin_country"`
	TariffNumber  string `json:"tariff_number"`
}

type Customs struct {
	ContentsType        string        `json:"contents_type"`
	ContentsExplanation string        `json:"contents_explanation,omitempty"`
	NonDeliveryOption   string        `json:"non_delivery_option"`
	Incoterm            string        `json:"incoterm"`
	EELPFC              string        `json:"eel_pfc,omitempty"`
	AESITN              string        `json:"aes_itn,omitempty"`
	Signer              string        `json:"signer"`
	Items               []CustomsItem `json:"items"`
}

type ServicePoint struct {
	ID         string `json:"id"`
	Carrier    string `json:"carrier"`
	PostNumber string `json:"post_number,omitempty"`
}

type Shipment struct {
	From, To Address
	Point    *Address
}

type Receipt struct {
	ClientKey      string `json:"client_key,omitempty"`
	QuoteDigest    string `json:"quote_digest,omitempty"`
	CredentialID   string `json:"credential_id,omitempty"`
	RequestID      string `json:"request_id"`
	OrderID        int64  `json:"order_id"`
	State          string `json:"state"`
	Mode           string `json:"mode"`
	RateID         string `json:"rate_id,omitempty"`
	Carrier        string `json:"carrier,omitempty"`
	TransactionID  string `json:"transaction_id,omitempty"`
	LabelURL       string `json:"label_url,omitempty"`
	TrackingNumber string `json:"tracking_number,omitempty"`
	TrackingURL    string `json:"tracking_url,omitempty"`
	TrackingStatus string `json:"tracking_status,omitempty"`
	Reason         string `json:"reason,omitempty"`

	RefundID      string            `json:"refund_id,omitempty"`
	RefundState   string            `json:"refund_state,omitempty"`
	ServicePoint  *ServicePoint     `json:"service_point,omitempty"`
	Rates         []Rate            `json:"rates,omitempty"`
	Parcel        Parcel            `json:"parcel,omitempty"`
	Sender        *Address          `json:"sender,omitempty"`
	Recipient     *Address          `json:"recipient,omitempty"`
	Customs       *Customs          `json:"customs,omitempty"`
	DeclarationID string            `json:"declaration_id,omitempty"`
	Messages      []string          `json:"messages,omitempty"`
	Extra         map[string]string `json:"extra,omitempty"`
}

// Point types and post-number requirements (pickup-points.md "Point").
const (
	TypeLocker     = "locker"
	TypeShop       = "shop"
	TypePostOffice = "post_office"
	TypeDepot      = "depot"

	PostNumberRequired = "required"
	PostNumberOptional = "optional"
	PostNumberNone     = "none"
)

type Search struct {
	Op          string   `json:"op"`
	ID          string   `json:"id,omitempty"`
	Country     string   `json:"country"`
	Postcode    string   `json:"postcode,omitempty"`
	City        string   `json:"city,omitempty"`
	Carriers    []string `json:"carriers"`
	WeightGrams int      `json:"weight_grams"`
	Locale      string   `json:"locale,omitempty"`
	Limit       int      `json:"limit,omitempty"`
}

// OpeningHours is one opening span on a weekday (1 Monday … 7 Sunday).
type OpeningHours struct {
	Day   int    `json:"day"`
	Open  string `json:"open"`
	Close string `json:"close"`
}

// Point is a carrier parcel shop or locker returned by a carrier.
type Point struct {
	ID           string         `json:"id"`
	Carrier      string         `json:"carrier"`
	CarrierName  string         `json:"carrier_name"`
	Name         string         `json:"name"`
	Type         string         `json:"type"`
	Street       string         `json:"street"`
	HouseNumber  string         `json:"house_number"`
	Postcode     string         `json:"postcode"`
	City         string         `json:"city"`
	Country      string         `json:"country"`
	Latitude     *float64       `json:"latitude"`
	Longitude    *float64       `json:"longitude"`
	DistanceM    *int           `json:"distance_m"`
	OpeningHours []OpeningHours `json:"opening_hours"`
	PostNumber   string         `json:"post_number"`
}

type Problem struct {
	Status        int
	Code, Message string
	Details       []string
}

func (p *Problem) Error() string { return p.Message }

// PickupLookup is the storefront's credential-free view of the store's carrier integration.
type PickupLookup interface {
	PickupConnected(context.Context) (bool, error)
	SearchPickupPoints(context.Context, Search) ([]Point, error)
	CheckPickupPoint(context.Context, Search) (Point, error)
}

type Provider interface {
	ValidateKey(context.Context, string, string) *Problem
	Quote(context.Context, string, Shipment, *Receipt) *Problem
	Buy(context.Context, string, *Receipt)
	Recover(context.Context, string, *Receipt) (bool, error)
	Void(context.Context, string, *Receipt)
	FollowVoid(context.Context, string, *Receipt) error
	Document(context.Context, string, Receipt) ([]byte, error)
	SearchPoints(context.Context, string, Search) ([]Point, error)
}

func HTTPClient() *http.Client {
	return &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}
