// Package shipping prices platform shipping options against a resolved routing plan.
package shipping

import (
	"fmt"
	"math"
	"math/big"
	"slices"
	"strings"

	"tabcommerce.io/domain/commerce/pricing"
)

type Transit struct{ Minimum, Maximum int }
type Band struct{ Minimum, Maximum, Cost string }
type Rate struct {
	ID, Type, Cost         string
	Bands                  []Band
	Locations, Collections []int64
	TransitTime            *Transit `json:"transit_time"`
	DeliveryDetails        string   `json:"delivery_details"`
}
type Option struct {
	ID                                  int64
	MarketID, Title, FreeOver, Delivery string
	Carriers                            []string
	Enabled                             bool
	Rates                               []Rate
}

type ShipmentItem struct {
	Key      string
	Quantity int64
}
type RoutedShipment struct {
	LocationID int64
	Lines      []ShipmentItem
}
type NativeItem struct {
	Quantity    int64
	UnitWeight  string  // store weight unit; blank when the product has no weight
	Collections []int64 // resolved for the parent product of a variant
}

// NativeRequest contains only server-resolved facts for one shop and revision.
// Options are in merchant position order. Items are the shippable cart lines;
// Shipments must account for every unit, including Unassigned (location 0).
// Merchandise totals are discounted, in request-currency minor units. Money is
// the request's effective market (shop currency and rate 1 without context),
// not necessarily the address's shipping source. Catalog endings do not apply.
type NativeRequest struct {
	Markets                                  []Market
	Options                                  []Option
	Country, State                           string
	Money                                    pricing.CatalogMarket
	MerchandiseNetMinor, MerchandiseTaxMinor int64
	DisplayIncludesTax, RoundTaxAtSubtotal   bool
	TaxRates                                 []pricing.NativeRate // applicable shipping rates, Woo priority order; empty for exempt
	Items                                    map[string]NativeItem
	Shipments                                []RoutedShipment
	// From the current store's live capability for this destination and
	// heaviest parcel; empty when unresolved or destination tax is blind.
	EligiblePickupCarriers []string
	WeightUnit             string
}

type ShipmentQuote struct {
	RoutedShipment
	RateID      string
	PriceMinor  int64
	Included    bool
	TransitTime *Transit
}

// CheckoutAmounts are millionths of a major currency unit. WC_Checkout
// copies the selected rate to one shipping line and the cart totals to the order.
type CheckoutAmounts struct {
	RateCost      int64
	RateTaxes     map[int64]int64
	ShippingTotal int64
	ShippingTax   int64
}

type NativeQuote struct {
	PickupGrams                      int
	PickupCarriers                   []string
	OptionID                         int64
	Title, Currency, DeliveryDetails string
	Decimals                         int
	CostMinor, TaxMinor              int64 // cost excludes shipping tax
	TaxByRate                        map[int64]int64
	Checkout                         CheckoutAmounts
	remainder                        int64 // cost + tax rounding residues in millionths of a minor unit
	TransitTime                      *Transit
	Shipments                        []ShipmentQuote
}

// QuoteNative returns enabled and priceable options in shipping-source then
// position order. No coverage, missing bands and an empty plan never mean a
// zero-priced option. An inconsistent routing or money snapshot is an error.
func QuoteNative(q NativeRequest) ([]NativeQuote, error) {
	sources, err := shippingSources(q.Markets, q.Country, q.State)
	if err != nil || len(sources) == 0 || len(q.Items) == 0 && len(q.Shipments) == 0 {
		return nil, err
	}
	fx, err := minorScale(q.Money)
	if err != nil {
		return nil, err
	}
	weights, err := q.routedWeights()
	if err != nil {
		return nil, err
	}
	value := q.MerchandiseNetMinor
	if value < 0 || q.MerchandiseTaxMinor < 0 || q.DisplayIncludesTax && q.MerchandiseTaxMinor > math.MaxInt64-value {
		return nil, fmt.Errorf("invalid merchandise value")
	}
	if q.DisplayIncludesTax {
		value += q.MerchandiseTaxMinor
	}
	var quotes []NativeQuote
	for _, source := range sources {
		for _, o := range q.Options {
			if !o.Enabled || o.MarketID != source {
				continue
			}
			switch o.Delivery {
			case "", "address":
			case "pickup_point":
				if !overlap(o.Carriers, q.EligiblePickupCarriers) {
					continue
				}
			default:
				return nil, fmt.Errorf("unknown shipping delivery kind")
			}
			quote, ok, err := q.priceOption(o, weights, value, fx)
			if err != nil {
				return nil, err
			}
			if ok {
				if o.Delivery == "pickup_point" {
					grams, available := pickupGrams(q.WeightUnit, weights)
					if !available {
						continue
					}
					quote.PickupGrams = grams
					for _, code := range o.Carriers {
						if slices.Contains(q.EligiblePickupCarriers, code) {
							quote.PickupCarriers = append(quote.PickupCarriers, code)
						}
					}
				}
				quotes = append(quotes, quote)
			}
		}
	}
	return quotes, nil
}

// pickupGrams rounds the heaviest routed parcel up to a whole gram for the carrier's limit.
func pickupGrams(unit string, weights []*big.Rat) (int, bool) {
	var largest big.Rat
	for _, w := range weights {
		if w.Cmp(&largest) > 0 {
			largest.Set(w)
		}
	}
	if largest.Sign() == 0 {
		return 0, true
	}
	factors := map[string]string{"kg": "1000", "g": "1", "lbs": "453.59237", "oz": "28.349523125"}
	factor, ok := new(big.Rat).SetString(factors[unit])
	if !ok {
		return 0, false
	}
	largest.Mul(&largest, factor)
	grams, rem := new(big.Int), new(big.Int)
	grams.QuoRem(largest.Num(), largest.Denom(), rem)
	if rem.Sign() != 0 {
		grams.Add(grams, big.NewInt(1))
	}
	if !grams.IsInt64() || grams.Int64() > 1_000_000 {
		return 0, false
	}
	return int(grams.Int64()), true
}

func (q NativeRequest) routedWeights() ([]*big.Rat, error) {
	remaining := make(map[string]int64, len(q.Items))
	units := make(map[string]*big.Rat, len(q.Items))
	for key, line := range q.Items {
		if key == "" || line.Quantity < 1 {
			return nil, fmt.Errorf("invalid shippable line")
		}
		weight := line.UnitWeight
		if weight == "" {
			weight = "0"
		}
		unit, err := shippingDecimal(weight)
		if err != nil {
			return nil, err
		}
		remaining[key], units[key] = line.Quantity, unit
	}
	weights := make([]*big.Rat, len(q.Shipments))
	locations := make(map[int64]bool, len(q.Shipments))
	for i, s := range q.Shipments {
		if s.LocationID < 0 || locations[s.LocationID] || len(s.Lines) == 0 {
			return nil, fmt.Errorf("invalid routed shipment")
		}
		locations[s.LocationID] = true
		weights[i] = new(big.Rat)
		for _, line := range s.Lines {
			if line.Quantity < 1 || line.Quantity > remaining[line.Key] {
				return nil, fmt.Errorf("routed quantity exceeds shippable line")
			}
			remaining[line.Key] -= line.Quantity
			weights[i].Add(weights[i], new(big.Rat).Mul(units[line.Key], big.NewRat(line.Quantity, 1)))
		}
	}
	for _, qty := range remaining {
		if qty != 0 {
			return nil, fmt.Errorf("incomplete routing plan")
		}
	}
	return weights, nil
}

func overlap[T comparable](a, b []T) bool {
	for _, v := range a {
		if slices.Contains(b, v) {
			return true
		}
	}
	return false
}

// Specificity is per line, before pricing bands. A band gap does not allow a
// less specific fallback. Price the union in rate order (earliest wins ties).
func candidates(rates []Rate, items map[string]NativeItem, s RoutedShipment) ([]bool, bool) {
	selected := make([]bool, len(rates))
	for _, line := range s.Lines {
		most := -1
		var own []int
		for i, r := range rates {
			rank := 0
			if len(r.Collections) > 0 {
				if !overlap(r.Collections, items[line.Key].Collections) {
					continue
				}
				rank += 2
			}
			if len(r.Locations) > 0 {
				if s.LocationID == 0 || !slices.Contains(r.Locations, s.LocationID) {
					continue
				}
				rank++
			}
			if rank > most {
				most, own = rank, own[:0]
			}
			if rank == most {
				own = append(own, i)
			}
		}
		if len(own) == 0 {
			return nil, false
		}
		for _, i := range own {
			selected[i] = true
		}
	}
	return selected, true
}

type shipmentWinner struct {
	rate Rate
	cost *big.Rat
}

func (q NativeRequest) priceOption(o Option, weights []*big.Rat, value int64, fx *big.Rat) (NativeQuote, bool, error) {
	var out NativeQuote
	winners := make([]shipmentWinner, len(q.Shipments))
	charged := -1
	for i, s := range q.Shipments {
		selected, ok := candidates(o.Rates, q.Items, s)
		if !ok {
			return out, false, nil
		}
		for j, use := range selected {
			if !use {
				continue
			}
			r := o.Rates[j]
			price, err := r.storeCost(weights[i], value, fx)
			if err != nil {
				return out, false, err
			}
			if price != nil && (winners[i].cost == nil || price.Cmp(winners[i].cost) > 0) {
				winners[i] = shipmentWinner{r, price}
			}
		}
		w := winners[i]
		if w.cost == nil {
			return out, false, nil
		}
		if w.rate.Type != "weight" && (charged < 0 || w.cost.Cmp(winners[charged].cost) > 0) {
			charged = i
		}
	}
	free := false
	if o.FreeOver != "" {
		threshold, err := shippingDecimal(o.FreeOver)
		if err != nil {
			return out, false, err
		}
		n, err := convertMinor(threshold, fx)
		if err != nil {
			return out, false, err
		}
		free = value >= n
	}
	out = NativeQuote{OptionID: o.ID, Title: o.Title, Currency: q.Money.Currency, Decimals: q.Money.Decimals}
	total := new(big.Rat)
	allTransit := true
	var details []string
	for i, w := range winners {
		s := ShipmentQuote{RoutedShipment: q.Shipments[i], RateID: w.rate.ID, TransitTime: w.rate.TransitTime}
		s.Included = !free && w.rate.Type != "weight" && i != charged
		if !free && !s.Included {
			n, err := convertMinor(w.cost, fx)
			if err != nil {
				return NativeQuote{}, false, err
			}
			s.PriceMinor = n
			total.Add(total, w.cost)
		}
		if t := s.TransitTime; t == nil {
			allTransit = false
		} else if old := out.TransitTime; old == nil || t.Maximum > old.Maximum || t.Maximum == old.Maximum && t.Minimum > old.Minimum {
			out.TransitTime = t
		}
		if d := strings.TrimSpace(w.rate.DeliveryDetails); d != "" && !slices.Contains(details, d) {
			details = append(details, d)
		}
		out.Shipments = append(out.Shipments, s)
	}
	if !allTransit {
		out.TransitTime = nil
	}
	out.DeliveryDetails = strings.Join(details, " · ")
	err := out.setAmounts(total.Mul(total, fx), q.TaxRates, q.RoundTaxAtSubtotal)
	return out, err == nil, err
}

// WaiveCharge keeps the service and route but waives every parcel's charge,
// including fractional tax that otherwise contributes to the cart total.
func (q *NativeQuote) WaiveCharge() {
	q.CostMinor, q.TaxMinor, q.remainder = 0, 0, 0
	q.Checkout = CheckoutAmounts{}
	clear(q.TaxByRate)
	for i := range q.Shipments {
		q.Shipments[i].PriceMinor = 0
		q.Shipments[i].Included = false
	}
}

// CartTotals charges this method once; shipping tax and merchandise tax
// remain separate observations even when both use the same rate ID.
func (q NativeQuote) CartTotals(items pricing.NativeAmounts) (tax, total int64, err error) {
	carry := items.DeliveryCarry(q.remainder)
	goods := items.Total + carry // PriceNative bounds this well below MaxInt64
	if goods > math.MaxInt64-q.CostMinor || goods+q.CostMinor > math.MaxInt64-q.TaxMinor || q.TaxMinor > math.MaxInt64-items.Tax {
		return 0, 0, fmt.Errorf("delivery total exceeds minor-unit range")
	}
	return items.Tax + q.TaxMinor, goods + q.CostMinor + q.TaxMinor, nil
}
