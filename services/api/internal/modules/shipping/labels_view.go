package shipping

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"strconv"
	"time"

	"github.com/google/uuid"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	labels "tabcommerce.io/platform/shippinglabels"
)

type LabelParcel struct {
	WeightGrams int64 `json:"weight_grams" minimum:"1" maximum:"1000000"`
	LengthMM    int64 `json:"length_mm" minimum:"1" maximum:"10000"`
	WidthMM     int64 `json:"width_mm" minimum:"1" maximum:"10000"`
	HeightMM    int64 `json:"height_mm" minimum:"1" maximum:"10000"`
}

type RatesInput struct {
	Provider      string          `json:"provider" enum:"shippo"`
	FulfillmentID *int64          `json:"fulfillment_id"`
	Parcel        LabelParcel     `json:"parcel"`
	Customs       *labels.Customs `json:"customs,omitempty"`
}

type BuyInput struct {
	RatesInput
	RateID         string `json:"rate_id" minLength:"1" maxLength:"131072"`
	IdempotencyKey string `json:"idempotency_key" minLength:"1" maxLength:"200"`
}

type LabelRate struct {
	RateID        string `json:"rate_id"`
	Carrier       string `json:"carrier"`
	Service       string `json:"service"`
	AmountMinor   int64  `json:"amount_minor"`
	Currency      string `json:"currency"`
	EstimatedDays *int   `json:"estimated_days"`
}

type Label struct {
	ID             string    `json:"id"`
	OrderID        int64     `json:"order_id"`
	FulfillmentID  *int64    `json:"fulfillment_id"`
	Provider       string    `json:"provider" enum:"shippo,sendcloud"`
	Status         string    `json:"status" enum:"requested,purchased,failed,void_requested,voided"`
	Carrier        string    `json:"carrier"`
	Service        string    `json:"service"`
	TrackingNumber *string   `json:"tracking_number"`
	TrackingURL    *string   `json:"tracking_url"`
	AmountMinor    *int64    `json:"amount_minor"`
	Currency       *string   `json:"currency"`
	Failure        *string   `json:"failure"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

func publicFulfillment(id uuid.UUID) int64 {
	sum := sha256.Sum256(id[:])
	return int64(binary.BigEndian.Uint64(sum[:8])>>11) | 1
}

func textPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func labelView(row sqlc.CommerceShippingLabel) Label {
	l := Label{ID: strconv.FormatInt(row.ID, 10), OrderID: row.OrderID, Provider: row.Provider, Status: row.Status, Carrier: row.Carrier, Service: row.Service, TrackingNumber: textPtr(row.TrackingNumber.String), Currency: textPtr(row.Currency.String), Failure: textPtr(row.Failure.String), CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt}
	if row.AmountMinor.Valid {
		l.AmountMinor = &row.AmountMinor.Int64
	}
	if row.FulfillmentID.Valid {
		id := publicFulfillment(row.FulfillmentID.Bytes)
		l.FulfillmentID = &id
	}
	var rec labels.Receipt
	if json.Unmarshal(row.Receipt, &rec) == nil {
		l.TrackingURL = textPtr(rec.TrackingURL)
	}
	return l
}

func (s *LabelService) ListLabels(ctx context.Context, order int64) ([]Label, error) {
	rows, err := s.q.ListOrderLabels(ctx, order)
	if err != nil {
		return nil, err
	}
	out := make([]Label, 0, len(rows))
	for _, row := range rows {
		out = append(out, labelView(row))
	}
	return out, nil
}
