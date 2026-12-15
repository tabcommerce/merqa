package sendcloud

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	labels "tabcommerce.io/platform/shippinglabels"
)

// Service points (https://sendcloud.dev/api/v3/service-points/retrieve-a-list-of-service-points,
// …/retrieve-a-service-point): ServicePointDetail, with `distance` (metres or null) in a list.
type sendcloudTimes []struct {
	Start string `json:"start_time"`
	End   string `json:"end_time"`
}

type sendcloudPoint struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Carrier struct {
		Code string `json:"code"`
		Name string `json:"name"`
	} `json:"carrier"`
	GeneralShopType *string `json:"general_shop_type"`
	Address         struct {
		Street      string `json:"street"`
		HouseNumber string `json:"house_number"`
		PostalCode  string `json:"postal_code"`
		City        string `json:"city"`
		CountryCode string `json:"country_code"`
	} `json:"address"`
	Position *struct {
		Latitude  float64 `json:"latitude"`
		Longitude float64 `json:"longitude"`
	} `json:"position"`
	OpeningTimes map[string]sendcloudTimes `json:"opening_times"`
	IsExpired    bool                      `json:"is_expired"`
	Requirements struct {
		PostNumber string `json:"post_number"`
	} `json:"requirements"`
	Distance *int `json:"distance"`
}

// Tracking: GET /parcels/tracking/{tracking_number}
// (https://sendcloud.dev/api/v3/parcel-tracking/retrieve-tracking-information-for-a-parcel) answers a
// bare object (no data wrapper) whose events are newest first and carry no location; phases and
// exceptions from https://sendcloud.dev/docs/parcel-tracking/retrieve-tracking-info.
func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

const searchRadius = 15000

// searchPoints is GET /service-points with only the place and carriers: country_code, carrier_code
// (repeated, form/explode), address_postal_code and address_city, radius and limit
// (https://sendcloud.dev/api/v3/service-points/retrieve-a-list-of-service-points). The answer is
// {"data":{"results":[…],"geocoding":{"status":…}}}, nearest first when there is a reference point. A geocoding
// status not_found means the place was not found: errNoLocation, whatever the results hold.
func (a *Client) SearchPoints(ctx context.Context, key string, req labels.Search) ([]labels.Point, error) {
	if err := req.Validate(); err != nil {
		return nil, err
	}
	q := url.Values{"country_code": {req.Country}, "carrier_code": req.Carriers, "radius": {strconv.Itoa(searchRadius)}, "limit": {strconv.Itoa(min(req.Limit*2, 40))}}
	if p := strings.TrimSpace(req.Postcode); p != "" {
		q.Set("address_postal_code", p)
	}
	if c := strings.TrimSpace(req.City); c != "" {
		q.Set("address_city", c)
	}
	status, raw, err := a.request(ctx, key, http.MethodGet, "/service-points", q, nil)
	if err != nil || status != 200 {
		return nil, errPointsUnavailable
	}
	var out struct {
		Data *struct {
			Results   []sendcloudPoint `json:"results"`
			Geocoding *struct {
				Status string `json:"status"`
			} `json:"geocoding"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &out) != nil || out.Data == nil {
		return nil, errPointsUnavailable
	}
	if out.Data.Geocoding != nil && out.Data.Geocoding.Status == "not_found" {
		return nil, errNoLocation
	}
	points := make([]labels.Point, 0, len(out.Data.Results))
	for _, sp := range out.Data.Results {
		if sp.IsExpired {
			continue
		}
		p := normalizePoint(sp)
		if p.Valid(req.Country, req.Carriers) {
			points = append(points, p)
			if len(points) == req.Limit {
				break
			}
		}
	}
	return points, nil
}

// checkPoint reads one point (GET /service-points/{id}) and, unless the caller found it open within the minute, asks
// whether it takes parcels now (POST /service-points/{id}/check-availability, a write).
func (a *Client) CheckPoint(ctx context.Context, key, id string, knownOpen bool) (labels.Point, error) {
	if n, err := strconv.ParseInt(id, 10, 64); err != nil || n < 1 {
		return labels.Point{}, errNoPoint
	}
	status, raw, err := a.request(ctx, key, http.MethodGet, "/service-points/"+url.PathEscape(id), nil, nil)
	if status == 404 {
		return labels.Point{}, errNoPoint
	}
	if err != nil || status != 200 {
		return labels.Point{}, errPointsUnavailable
	}
	var out struct {
		Data *sendcloudPoint `json:"data"`
	}
	if json.Unmarshal(raw, &out) != nil || out.Data == nil {
		return labels.Point{}, errPointsUnavailable
	}
	if out.Data.IsExpired {
		return labels.Point{}, errNoPoint
	}
	if !knownOpen {
		open, err := a.available(ctx, key, id)
		if err != nil {
			return labels.Point{}, errPointsUnavailable
		}
		if !open {
			return labels.Point{}, errNoPoint
		}
	}
	return normalizePoint(*out.Data), nil
}

var weekdays = []string{"monday", "tuesday", "wednesday", "thursday", "friday", "saturday", "sunday"}

// normalizePoint is pickup-points.md "Point" from a Sendcloud ServicePointDetail.
// pointText is a point's text as one line with single spaces (tabs, line breaks and runs of white space collapsed), so the
// order's shipping address once paid is exactly what the order address stores.
func pointText(s string, max int) string {
	return trimText(strings.Join(strings.Fields(s), " "), max)
}

func normalizePoint(sp sendcloudPoint) labels.Point {
	p := labels.Point{
		ID:          strconv.FormatInt(sp.ID, 10),
		Carrier:     strings.ToLower(strings.TrimSpace(sp.Carrier.Code)),
		CarrierName: pointText(sp.Carrier.Name, 60),
		Name:        pointText(sp.Name, 120),
		Street:      pointText(sp.Address.Street, 120),
		HouseNumber: pointText(sp.Address.HouseNumber, 20),
		Postcode:    pointText(sp.Address.PostalCode, 12),
		City:        pointText(sp.Address.City, 80),
		Country:     strings.ToUpper(strings.TrimSpace(sp.Address.CountryCode)),
		DistanceM:   sp.Distance,
	}
	switch deref(sp.GeneralShopType) {
	case "locker":
		p.Type = labels.TypeLocker
	case "post_office":
		p.Type = labels.TypePostOffice
	case "carrier_depot":
		p.Type = labels.TypeDepot
	default: // servicepoint, or a type Sendcloud adds later
		p.Type = labels.TypeShop
	}
	switch sp.Requirements.PostNumber {
	case "required":
		p.PostNumber = labels.PostNumberRequired
	case "not_applicable":
		p.PostNumber = labels.PostNumberNone
	default: // optional, or a requirement Sendcloud adds later: the shopper may give one
		p.PostNumber = labels.PostNumberOptional
	}
	if sp.Position != nil {
		lat, lng := sp.Position.Latitude, sp.Position.Longitude
		p.Latitude, p.Longitude = &lat, &lng
	}
	p.OpeningHours = []labels.OpeningHours{}
	for i, day := range weekdays {
		for _, span := range sp.OpeningTimes[day] {
			open, close := strings.TrimSpace(span.Start), strings.TrimSpace(span.End)
			if close == "00:00" {
				close = "24:00"
			}
			if !clockTime.MatchString(open) || !clockTime.MatchString(close) || open == "24:00" || open >= close || len(p.OpeningHours) >= 21 {
				continue
			}
			p.OpeningHours = append(p.OpeningHours, labels.OpeningHours{Day: i + 1, Open: open, Close: close})
		}
	}
	return p
}

// PickupCarriers resolves the account's service-point products for one parcel before the shopper
// can select a point. Only country codes and weight are needed for shipping-options.
func (a *Client) PickupCarriers(ctx context.Context, key, from string, req labels.Search) ([]string, error) {
	body := map[string]any{"from_address": map[string]string{"country_code": from}, "to_address": map[string]string{"country_code": req.Country}, "calculate_quotes": false}
	if req.WeightGrams > 0 {
		body["parcels"] = []any{map[string]any{"weight": map[string]any{"value": strconv.Itoa(req.WeightGrams), "unit": "g"}}}
	}
	status, raw, err := a.request(ctx, key, http.MethodPost, "/shipping-options", nil, body)
	var options sendcloudOptions
	if err != nil || status != http.StatusOK || json.Unmarshal(raw, &options) != nil || options.Data == nil {
		return nil, errPointsUnavailable
	}
	var codes []string
	for _, o := range options.Data {
		code := o.Carrier.Code
		if o.toPoint() && slices.Contains(req.Carriers, code) && !slices.Contains(codes, code) {
			codes = append(codes, code)
		}
	}
	return codes, nil
}
