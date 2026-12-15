package cart

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"tabcommerce.io/domain/commerce/pricing"
	"tabcommerce.io/domain/commerce/shipping"
	labels "tabcommerce.io/platform/shippinglabels"
	"tabcommerce.io/storefront/internal/storeapi"
)

func (s *Service) SetPickup(p labels.PickupLookup) { s.deps.Pickup = p }

var pointRequired = &storeapi.CheckoutError{Status: 409, Code: "pickup_point_required", Message: "Choose a pickup point for this delivery option."}
var pointTaxArea = &storeapi.CheckoutError{Status: 409, Code: "pickup_point_tax_area", Message: "Choose a point in your delivery tax area."}
var postNumber = regexp.MustCompile("^[A-Za-z0-9 -]{1,20}$")
var dhlNumber = regexp.MustCompile("^[0-9]{6,10}$")

type verifiedPoint struct {
	storeapi.SelectedPoint
	Method   string    `json:"method"`
	Verified time.Time `json:"verified"`
	Grams    int       `json:"grams"`
}

func (q *quote) pickupRate(r shipping.NativeQuote) *storeapi.RatePickup {
	out := &storeapi.RatePickup{Parcels: len(r.Shipments), Grams: r.PickupGrams}
	for _, code := range r.PickupCarriers {
		out.Carriers = append(out.Carriers, storeapi.PickupCarrier{Code: code, Name: strings.ToUpper(code)})
	}
	return out
}

func (q *quote) validatePoint(method string, p *verifiedPoint, now time.Time, rules []pricing.TaxRule) error {
	if q.delivery == nil || method != p.Method || !slices.Contains(q.delivery.PickupCarriers, p.Carrier) || q.destination.Country != p.Country || p.Verified.After(now) || now.Sub(p.Verified) > 30*time.Minute {
		return pointRequired
	}
	rate := q.pickupRate(*q.delivery)
	if rate.Grams != p.Grams || (p.Type == "locker" && rate.Parcels != 1) {
		return pointRequired
	}
	if q.shop.TaxBasedOn == "base" || q.shop.TaxBasedOn == "billing" {
		return nil
	}
	dest := pricing.TaxAddress{Country: p.Country, City: p.City, Postcode: p.Postcode}
	classes := map[string]bool{}
	for _, rule := range rules {
		if rule.State != "" && (rule.Country == "" || rule.Country == dest.Country) {
			return pointTaxArea
		}
		classes[rule.Class] = true
	}
	for class := range classes {
		for _, freight := range []bool{false, true} {
			a, e := pricing.MatchNativeTaxRates("11.3.1", q.destination, class, rules, freight)
			b, f := pricing.MatchNativeTaxRates("11.3.1", dest, class, rules, freight)
			if e != nil || f != nil || !slices.Equal(a, b) {
				return pointTaxArea
			}
		}
	}
	return nil
}

type pickupRequest struct {
	labels.Search
	parcels        int
	previousMethod string
	held           *verifiedPoint
}

func (s *Service) pickupRequest(ctx context.Context, v Visit, rate string) (pickupRequest, error) {
	resolved, err := s.resolve(ctx, v)
	if err != nil {
		return pickupRequest{}, err
	}
	if !resolved.Pickup {
		return pickupRequest{}, errNoPickup
	}
	qt, _, err := s.change(ctx, resolved, nil, nil)
	if err != nil {
		return pickupRequest{}, err
	}
	for _, r := range qt.rates {
		if shippingMethod+strconv.FormatInt(r.OptionID, 10) != rate || len(r.PickupCarriers) == 0 {
			continue
		}
		facts := qt.pickupRate(r)
		return pickupRequest{Search: labels.Search{Country: qt.destination.Country, Postcode: qt.destination.Postcode, City: qt.destination.City, Carriers: r.PickupCarriers, WeightGrams: facts.Grams, Locale: v.Locale, Limit: labels.MaxPoints}, parcels: facts.Parcels, previousMethod: qt.state.Method, held: qt.state.Point}, nil
	}
	return pickupRequest{}, errNoPickup
}

func pickupError(e error) error {

	switch {
	case errors.Is(e, labels.ErrInvalidRequest):
		return refusal(400, "invalid_request", "Check your search location.")
	case errors.Is(e, labels.ErrNoLocation):
		return &storeapi.CheckoutError{Status: 422, Code: "pickup_location_not_found", Message: "The location could not be found.", Fields: []storeapi.FieldError{{Field: "postcode", Message: "Check your postcode or city."}}}
	case errors.Is(e, labels.ErrNoPoint):
		return &storeapi.CheckoutError{Status: 409, Code: "pickup_point_unavailable", Message: "Choose another pickup point."}
	default:
		return &storeapi.CheckoutError{Status: 503, Code: "pickup_unavailable", Message: "Pickup points are temporarily unavailable."}
	}
}

func (s *Service) SearchPickupPoints(ctx context.Context, v Visit, rate, postcode, city string) (*PickupSearch, error) {
	req, e := s.pickupRequest(ctx, v, rate)
	if e != nil {
		return nil, e
	}
	if postcode == "" && city == "" {
		postcode, city = req.Postcode, req.City
	}
	req.Postcode = strings.ToUpper(strings.Join(strings.Fields(postcode), " "))
	req.City = strings.ToLower(strings.Join(strings.Fields(city), " "))
	if err := req.Validate(); err != nil {
		return nil, pickupError(err)
	}
	if err := s.limits.take(s.now(), v, "search"); err != nil {
		return nil, err
	}
	points, e := s.deps.Pickup.SearchPickupPoints(ctx, req.Search)
	if e != nil {
		return nil, pickupError(e)
	}
	out := &PickupSearch{RateID: rate, Country: req.Country, Postcode: req.Postcode, City: req.City, Points: []any{}}
	for _, p := range points {
		if p.Valid(req.Country, req.Carriers) && (req.parcels == 1 || p.Type != "locker") {
			out.Points = append(out.Points, p)
		}
	}
	return out, nil
}

func (s *Service) SelectPickupPoint(ctx context.Context, v Visit, pkg, rate, id, number string) (*storeapi.Checkout, string, error) {
	if pkg != "0" {
		return nil, "", errNoPickup
	}
	req, e := s.pickupRequest(ctx, v, rate)
	if e != nil {
		return nil, "", e
	}
	req.ID = id
	req.Op = "get"
	number = strings.TrimSpace(number)
	same := req.held != nil && req.held.Method == rate && req.held.ID == id && req.held.PostNumberValue == number
	budget := "select"
	if same {
		budget = "verify"
	}
	if err := s.limits.take(s.now(), v, budget); err != nil {
		if same {
			return s.Checkout(ctx, v)
		}
		return nil, "", err
	}
	p, e := s.deps.Pickup.CheckPickupPoint(ctx, req.Search)
	if e == nil && (p.ID != id || !p.Valid(req.Country, req.Carriers) || (req.parcels != 1 && p.Type == "locker")) {
		e = labels.ErrNoPoint
	}
	if e != nil {
		if same && errors.Is(e, labels.ErrNoPoint) {
			_, _, clearErr := s.checkoutWith(ctx, v, func(sel *selection) error {
				if sel.Point != nil && *sel.Point == *req.held {
					sel.Point = nil
				}
				return nil
			}, nil)
			if clearErr != nil {
				return nil, "", clearErr
			}
		}
		mapped := pickupError(e)
		var temporary *storeapi.CheckoutError
		if same && errors.As(mapped, &temporary) && temporary.Status == 503 {
			return s.Checkout(ctx, v)
		}
		return nil, "", mapped
	}
	if p.PostNumber == "none" {
		number = ""
	}
	if (number == "" && p.PostNumber == "required") || (number != "" && (!postNumber.MatchString(number) || (p.Carrier == "dhl" && !dhlNumber.MatchString(number)))) {
		return nil, "", &storeapi.CheckoutError{Status: 422, Code: "invalid_post_number", Message: "Check the carrier customer number.", Fields: []storeapi.FieldError{{Field: "post_number", Message: "Check the carrier customer number."}}}
	}
	point := verifiedPoint{Method: rate, Grams: req.WeightGrams, Verified: s.now(), SelectedPoint: storeapi.SelectedPoint{ID: p.ID, Carrier: p.Carrier, CarrierName: p.CarrierName, Name: p.Name, Type: p.Type, Street: p.Street, HouseNumber: p.HouseNumber, Postcode: p.Postcode, City: p.City, Country: p.Country, PostNumber: p.PostNumber, PostNumberValue: number}}
	return s.checkoutWith(ctx, v, func(sel *selection) error {
		if sel.Method != req.previousMethod || (sel.Point == nil) != (req.held == nil) || (sel.Point != nil && *sel.Point != *req.held) {
			return errNoPickup
		}
		sel.Method = rate
		sel.Point = &point
		return nil
	}, func(q *quote) error {
		if q.state.Method != rate {
			return errNoPickup
		}
		if q.state.Point == nil {
			if q.pointError != nil {
				return q.pointError
			}
			return pointRequired
		}
		return nil
	})
}

func (p verifiedPoint) order(shipping, billing map[string]any) ([]byte, map[string]any, error) {
	recipient := map[string]any{}
	for _, k := range []string{"first_name", "last_name", "company", "address_1", "address_2", "city", "state", "postcode", "country", "phone"} {
		recipient[k] = address(shipping, k)
	}
	if recipient["phone"] == "" {
		recipient["phone"] = address(billing, "phone")
	}
	raw, err := json.Marshal(map[string]any{"provider": "sendcloud", "id": p.ID, "carrier": p.Carrier, "carrier_name": p.CarrierName, "type": p.Type, "name": p.Name, "street": p.Street, "house_number": p.HouseNumber, "postcode": p.Postcode, "city": p.City, "country": p.Country, "post_number": p.PostNumberValue, "recipient": recipient})
	dest := maps.Clone(recipient)
	dest["company"] = p.Name
	dest["address_1"] = strings.TrimSpace(p.Street + " " + p.HouseNumber)
	dest["address_2"] = ""
	dest["state"] = ""
	dest["city"] = p.City
	dest["postcode"] = p.Postcode
	dest["country"] = p.Country
	return raw, dest, err
}
