package shipping

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"golang.org/x/text/currency"

	"tabcommerce.io/api/internal/modules/orders"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	labels "tabcommerce.io/platform/shippinglabels"
	"tabcommerce.io/platform/storeidentity"
)

type quotedRate struct {
	InputDigest [32]byte
	ItemsDigest [32]byte
	Store       uuid.UUID
	Provider    string
	Fulfillment pgtype.UUID
	Attempt     int32
	Version     int64
	Verified    time.Time
	Expiry      time.Time
	Rate        labels.Rate
	Minor       int64
	Receipt     labels.Receipt
}

func (s *LabelService) mac(body []byte) []byte {
	mac := hmac.New(sha256.New, []byte(s.keys.Encode()))
	mac.Write([]byte("shipping-label-rate-v1\x00"))
	mac.Write(body)
	return mac.Sum(nil)
}

func (s *LabelService) sign(q quotedRate) string {
	body, _ := json.Marshal(q)
	enc := base64.RawURLEncoding
	return enc.EncodeToString(body) + "." + enc.EncodeToString(s.mac(body))
}

func (s *LabelService) readQuote(ctx context.Context, token string) (quotedRate, error) {
	var q quotedRate
	body, sig, ok := strings.Cut(token, ".")
	enc := base64.RawURLEncoding
	b, e1 := enc.DecodeString(body)
	m, e2 := enc.DecodeString(sig)
	if !ok || e1 != nil || e2 != nil || !hmac.Equal(m, s.mac(b)) || json.Unmarshal(b, &q) != nil {
		return q, labelProblem(422, "invalid_rate", "Choose a rate from this order")
	}
	if _, err := storeidentity.Load(ctx, s.db, q.Store.String()); err != nil {
		return q, err
	}
	return q, nil
}

func labelAmount(rate labels.Rate) (int64, error) {
	cur, err := currency.ParseISO(rate.Currency)
	if err != nil {
		return 0, err
	}
	scale, _ := currency.Standard.Rounding(cur)
	v, ok := new(big.Rat).SetString(rate.Amount)
	if !ok || v.Sign() < 0 {
		return 0, errors.New("invalid carrier price")
	}
	v.Mul(v, new(big.Rat).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(scale)), nil)))
	if !v.IsInt() || !v.Num().IsInt64() {
		return 0, errors.New("invalid carrier precision")
	}
	return v.Num().Int64(), nil
}

func recipientAddress(a orders.PickupRecipient, email string) labels.Address {
	return labels.Address{Name: strings.TrimSpace(a.FirstName + " " + a.LastName), Company: a.Company, Street1: a.Address1, Street2: a.Address2, City: a.City, State: a.State, Zip: a.Postcode, Country: a.Country, Phone: a.Phone, Email: email}
}

func (s *LabelService) Rates(ctx context.Context, order int64, in RatesInput) ([]LabelRate, error) {
	if in.Provider != "shippo" {
		return nil, labelProblem(422, "invalid_provider", "Choose Shippo to create a shipping label")
	}
	c, verified, err := s.credential(ctx, in.Provider)
	if err != nil {
		return nil, err
	}
	f, err := s.q.LabelShipmentFacts(ctx, order)
	if err != nil {
		return nil, err
	}
	var id pgtype.UUID
	if in.FulfillmentID != nil {
		ids, err := s.q.LabelFulfillments(ctx, order)
		if err != nil {
			return nil, err
		}
		for _, u := range ids {
			if publicFulfillment(u) == *in.FulfillmentID {
				id = pgtype.UUID{Bytes: u, Valid: true}
				break
			}
		}
		if !id.Valid {
			return nil, pgx.ErrNoRows
		}
	}
	attempt, err := s.q.NextLabelAttempt(ctx, sqlc.NextLabelAttemptParams{OrderID: order, FulfillmentID: id})
	if err != nil {
		return nil, err
	}
	var to orders.PickupRecipient
	var billing struct{ Email string }
	_ = json.Unmarshal(f.BillingAddress, &billing)
	if err = json.Unmarshal(f.ShippingAddress, &to); err != nil {
		return nil, labelProblem(422, "invalid_address", "Order needs a shipping address")
	}
	from := labels.Address{Name: f.SenderName, Street1: f.Street, City: f.City, Zip: f.Zip, Country: f.Country, State: f.State}
	parcel := in.Parcel
	mm := func(n int64) string { return strconv.FormatFloat(float64(n)/10, 'f', 1, 64) }
	store, err := storeidentity.Load(ctx, s.db, "")
	if err != nil {
		return nil, err
	}
	rec := labels.Receipt{CredentialID: c.ID(), RequestID: fmt.Sprintf("%s-%d-%x-%d", store, order, id.Bytes, attempt), OrderID: order, Mode: c.Mode, Sender: &from, Parcel: labels.Parcel{Weight: strconv.FormatInt(parcel.WeightGrams, 10), MassUnit: "g", DistanceUnit: "cm", Length: mm(parcel.LengthMM), Width: mm(parcel.WidthMM), Height: mm(parcel.HeightMM)}, Customs: in.Customs}
	shipment := labels.Shipment{From: from, To: recipientAddress(to, billing.Email)}
	// An existing collection address must never be used as a residential destination.
	if len(f.PickupPoint) > 0 && string(f.PickupPoint) != "null" {
		return nil, labelProblem(422, "provider_without_points", "Shipping labels are unavailable for pickup orders")
	}
	if shipment.To.Country == "" || shipment.From.Country == "" {
		return nil, labelProblem(422, "invalid_address", "A sender and recipient address are required")
	}
	// Domestic quotes also bind to the remaining items. A ledger claim
	// changes these quantities without changing the order's version.
	raw, err := s.q.LabelCustomsLines(ctx, sqlc.LabelCustomsLinesParams{OrderID: order, Fulfillment: id})
	if err != nil {
		return nil, err
	}
	var lines []labels.Line
	if err = json.Unmarshal(raw, &lines); err != nil {
		return nil, err
	}
	if len(lines) == 0 {
		return nil, labelProblem(409, "quantity_unavailable", "There are no items left to ship")
	}
	if shipment.From.Country != shipment.To.Country || in.Customs != nil {
		var e error
		rec.Customs, e = labels.CustomsForShipment(in.Customs, lines, shipment.From.Country, shipment.To.Country)
		if e != nil {
			return nil, labelProblem(422, "customs_rejected", e.Error())
		}
	}
	if problem := s.adapters[in.Provider].Quote(ctx, c.Key, shipment, &rec); problem != nil {
		return nil, problem
	}
	rates := rec.Rates
	rec.Rates = nil
	out := make([]LabelRate, 0, len(rates))
	for _, rate := range rates {
		minor, err := labelAmount(rate)
		if err != nil {
			return nil, err
		}
		rawInput, _ := json.Marshal(in)
		q := quotedRate{ItemsDigest: sha256.Sum256(raw), InputDigest: sha256.Sum256(rawInput), Store: store, Provider: in.Provider, Fulfillment: id, Attempt: attempt, Version: f.Version, Verified: verified, Expiry: time.Now().Add(10 * time.Minute), Rate: rate, Minor: minor, Receipt: rec}
		result := LabelRate{RateID: s.sign(q), Carrier: rate.Carrier, Service: rate.Service, AmountMinor: minor, Currency: rate.Currency}
		if rate.EstimatedDays > 0 {
			result.EstimatedDays = &rate.EstimatedDays
		}
		out = append(out, result)
	}
	return out, nil
}
