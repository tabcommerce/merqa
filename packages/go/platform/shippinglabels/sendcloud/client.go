package sendcloud

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	labels "tabcommerce.io/platform/shippinglabels"
)

type Client struct {
	origin string
	http   *http.Client
}

func New() *Client { return &Client{DefaultSendcloudOrigin, labels.HTTPClient()} }

// validateKey asks Sendcloud who the pair belongs to: GET /user/auth/metadata answers
// {"data":{"user_id":…,"integration_id":…}} for a valid pair
// (https://sendcloud.dev/api/v3/user/retrieve-metadata-associated-with-the-authentication-method).
// The docs name no key-check endpoint and show no 401 body; any 401 or 403 is a wrong pair.
func (a *Client) ValidateKey(ctx context.Context, _ string, key string) *labels.Problem {
	if _, _, ok := sendcloudPair(key); !ok {
		return &labels.Problem{Status: 422, Code: "invalid_api_key", Message: "Enter the public and secret key from your Sendcloud API integration.", Details: nil}
	}
	integration, status, err := a.integrationID(ctx, key)
	switch {
	case status == 401 || status == 403:
		return &labels.Problem{Status: 422, Code: "invalid_api_key", Message: "Sendcloud did not accept this key pair.", Details: nil}
	case err != nil || integration <= 0:
		return &labels.Problem{Status: 502, Code: "carrier_unavailable", Message: "Sendcloud could not be reached. Try again.", Details: nil}
	}
	return nil
}

func (a *Client) integrationID(ctx context.Context, key string) (int64, int, error) {
	status, raw, err := a.request(ctx, key, http.MethodGet, "/user/auth/metadata", nil, nil)
	if err != nil || status != 200 {
		return 0, status, fmt.Errorf("sendcloud metadata answered %d: %v", status, err)
	}
	var meta struct {
		Data struct {
			IntegrationID int64 `json:"integration_id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &meta); err != nil {
		return 0, status, err
	}
	return meta.Data.IntegrationID, status, nil
}

func sendcloudWeight(p labels.Parcel) map[string]any {
	unit := p.MassUnit
	if unit == "lb" {
		unit = "lbs"
	}
	return map[string]any{"value": p.Weight, "unit": unit}
}

func sendcloudParcelBody(p labels.Parcel) map[string]any {
	return map[string]any{
		"weight":     sendcloudWeight(p),
		"dimensions": map[string]any{"length": p.Length, "width": p.Width, "height": p.Height, "unit": p.DistanceUnit},
	}
}

// stateCode is ISO 3166-2 with the country prefix, which v3 requires (`US-NY`, not `NY`).
func stateCode(country, state string) string {
	if state == "" || strings.Contains(state, "-") {
		return state
	}
	return country + "-" + state
}

// sendcloudAddress is a v3 announce address (name, company_name, address_line_1/2, postal_code, city,
// state_province_code, country_code, email, phone_number, po_box).
func sendcloudAddress(in labels.Address) map[string]any {
	out := map[string]any{"name": in.Name, "address_line_1": in.Street1, "postal_code": in.Zip, "city": in.City, "country_code": in.Country}
	for k, v := range map[string]string{"company_name": in.Company, "address_line_2": in.Street2, "email": in.Email, "phone_number": in.Phone, "state_province_code": stateCode(in.Country, in.State)} {
		if v != "" {
			out[k] = v
		}
	}
	return out
}

// routeAddress is the shipping-options form of an address (country_code, postal_code, city,
// address_line_1, state_province_code); the flat from_/to_country_code fields are deprecated.
func routeAddress(in labels.Address) map[string]any {
	out := map[string]any{"country_code": in.Country}
	for k, v := range map[string]string{"postal_code": in.Zip, "city": in.City, "address_line_1": in.Street1, "state_province_code": stateCode(in.Country, in.State)} {
		if v != "" {
			out[k] = v
		}
	}
	return out
}

// rateID keeps the option's contract with its code: the purchase sends both.
func rateID(o sendcloudOption) string {
	if o.Contract != nil && o.Contract.ID > 0 {
		return o.Code + "|" + strconv.FormatInt(o.Contract.ID, 10)
	}
	return o.Code
}

func splitRate(id string) (string, int64) {
	if i := strings.LastIndex(id, "|"); i > 0 {
		if n, err := strconv.ParseInt(id[i+1:], 10, 64); err == nil && n > 0 {
			return id[:i], n
		}
	}
	return id, 0
}

func (a *Client) available(ctx context.Context, key, id string) (bool, error) {
	if _, err := strconv.ParseInt(id, 10, 64); err != nil {
		return false, nil
	}
	// POST /service-points/{id}/check-availability, no body, answers {"data":{"is_available":bool}}; an
	// unknown point is 404 (https://sendcloud.dev/api/v3/service-points/check-availability-of-a-service-point).
	status, raw, err := a.request(ctx, key, http.MethodPost, "/service-points/"+url.PathEscape(id)+"/check-availability", nil, nil)
	if status == 404 {
		return false, nil
	}
	if err != nil || status != 200 {
		return false, fmt.Errorf("sendcloud availability answered %d: %v", status, err)
	}
	var out struct {
		Data *struct {
			IsAvailable bool `json:"is_available"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &out) != nil || out.Data == nil {
		return false, errors.New("sendcloud availability answer not understood")
	}
	return out.Data.IsAvailable, nil
}

var errPointClosed = &labels.Problem{Status: 409, Code: "pickup_point_unavailable", Message: "This pickup point is closed. Send the parcel to the customer's address instead.", Details: nil}

func (a *Client) Quote(ctx context.Context, key string, shipment labels.Shipment, rec *labels.Receipt) *labels.Problem {
	recipient := shipment.To
	rec.Recipient = &recipient
	if rec.ServicePoint != nil {
		// Sendcloud asks for a fresh check before a shipment to a point
		// (https://sendcloud.dev/docs/service-points/find-service-points-with-the-api).
		open, err := a.available(ctx, key, rec.ServicePoint.ID)
		if err != nil {
			return &labels.Problem{Status: 502, Code: "carrier_unavailable", Message: "Sendcloud could not check the pickup point. Try again.", Details: nil}
		}
		if !open {
			return errPointClosed
		}
	}
	if rec.Mode == "test" {
		rec.Rates = []labels.Rate{{ID: testLetter, Carrier: "Sendcloud", Service: "Unstamped letter (test)", Amount: "0.00", Currency: "EUR"}}
		return nil
	}
	destination := shipment.To
	if shipment.Point != nil {
		destination = *shipment.Point
	}
	body := map[string]any{
		"from_address":     routeAddress(shipment.From),
		"to_address":       routeAddress(destination),
		"parcels":          []map[string]any{sendcloudParcelBody(rec.Parcel)},
		"calculate_quotes": true,
	}
	if rec.ServicePoint != nil {
		body["to_service_point"] = map[string]any{"id": rec.ServicePoint.ID}
	}
	status, raw, err := a.request(ctx, key, http.MethodPost, "/shipping-options", nil, body)
	switch {
	case status == 401 || status == 403:
		return &labels.Problem{Status: 409, Code: "credential_rejected", Message: "Sendcloud did not accept the saved key pair. Connect it again in Settings.", Details: nil}
	case err != nil || status >= 500 || status == 408 || status == 429:
		return &labels.Problem{Status: 502, Code: "carrier_unavailable", Message: "Sendcloud could not calculate rates right now. Try again.", Details: nil}
	case status >= 400:
		return &labels.Problem{Status: 422, Code: "shipment_rejected", Message: "Sendcloud did not accept this shipment. Check the addresses and parcel.", Details: sendcloudMessages(raw)}
	}
	var options sendcloudOptions
	if json.Unmarshal(raw, &options) != nil {
		return &labels.Problem{Status: 502, Code: "invalid_provider_response", Message: "Sendcloud returned an unexpected answer. Try again.", Details: nil}
	}
	rates := make([]labels.Rate, 0, len(options.Data))
	var messages []string
	for _, o := range options.Data {
		if o.Code == "" || o.Code == testLetter || o.toPoint() != (rec.ServicePoint != nil) || len(rates) >= 50 {
			continue
		}
		if rec.ServicePoint != nil && !strings.EqualFold(o.Carrier.Code, rec.ServicePoint.Carrier) {
			continue
		}
		if o.QuoteError != nil || len(o.Quotes) == 0 || o.Quotes[0].Price.Total.Value == "" {
			if o.QuoteError != nil && len(messages) < 5 {
				messages = append(messages, trimText(o.Name+": "+o.QuoteError.Title, 200))
			}
			continue
		}
		q := o.Quotes[0]
		r := labels.Rate{ID: rateID(o), Carrier: trimText(o.Carrier.Name, 64), Service: trimText(firstNonEmpty(o.Name, o.Product.Name), 100), Amount: q.Price.Total.Value, Currency: q.Price.Total.Currency}
		if q.LeadTime != nil && *q.LeadTime > 0 {
			r.EstimatedDays = (*q.LeadTime + 23) / 24
		}
		if len(r.ID) <= 128 {
			rates = append(rates, r)
		}
	}
	if len(rates) == 0 {
		if options.Message != nil && len(messages) < 5 {
			if t := trimText(*options.Message, 200); t != "" {
				messages = append(messages, t)
			}
		}
		return &labels.Problem{Status: 422, Code: "no_rates", Message: "No carrier rates were returned for this parcel and address.", Details: messages}
	}
	rec.Rates = rates
	return nil
}
