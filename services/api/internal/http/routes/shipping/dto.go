package shipping

import module "tabcommerce.io/api/internal/modules/shipping"

type ShippingState struct {
	Code string `json:"code" doc:"CC:SS"`
	Name string `json:"name"`
}
type ShippingCountry struct {
	Code   string          `json:"code"`
	Name   string          `json:"name"`
	States []ShippingState `json:"states"`
}
type ShippingMarket struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Primary      bool     `json:"primary"`
	Active       bool     `json:"active"`
	Countries    []string `json:"countries" doc:"Country (CC) and state (CC:SS) members"`
	ParentID     string   `json:"parent_id"`
	StorefrontID string   `json:"storefront_id"`
	Shipping     string   `json:"shipping" enum:"custom,inherit" doc:"custom: the market has its own options; inherit: it follows its parent"`
	SourceID     string   `json:"source_id" doc:"The market whose options this market quotes"`
}
type ShippingBand struct {
	Minimum string `json:"minimum" pattern:"^\\d{1,10}(\\.\\d{1,6})?$" doc:"Inclusive"`
	Maximum string `json:"maximum" pattern:"^(\\d{1,10}(\\.\\d{1,6})?)?$" doc:"Exclusive; blank is unbounded"`
	Cost    string `json:"cost" pattern:"^\\d{1,10}(\\.\\d{1,6})?$"`
}
type ShippingTransit struct {
	Minimum int `json:"minimum" minimum:"1" maximum:"99"`
	Maximum int `json:"maximum" minimum:"1" maximum:"99"`
}
type ShippingRate struct {
	ID              string           `json:"id" pattern:"^[A-Za-z0-9_-]{1,40}$" doc:"Stable within its option"`
	Type            string           `json:"type" enum:"flat,amount,weight" doc:"Every rate of an option has the same type"`
	Cost            string           `json:"cost" pattern:"^(\\d{1,10}(\\.\\d{1,6})?)?$" doc:"Price of a flat rate; blank for amount and weight rates"`
	Bands           []ShippingBand   `json:"bands" maxItems:"20" doc:"Ordered, non-overlapping ranges of an amount or weight rate; empty for flat"`
	TransitTime     *ShippingTransit `json:"transit_time,omitempty" doc:"Business days in transit; omitted when not set"`
	DeliveryDetails string           `json:"delivery_details" maxLength:"100" doc:"Shown to customers at checkout; flat rates only"`
	Collections     []int64          `json:"collections" maxItems:"50" uniqueItems:"true" doc:"Applies to: collection IDs; empty is all products"`
	Locations       []int64          `json:"locations" maxItems:"50" uniqueItems:"true" doc:"Ships from: inventory location IDs; empty is all locations"`
}
type ShippingOption struct {
	ID       int64          `json:"id" doc:"Assigned by the platform, never reused"`
	MarketID string         `json:"market_id"`
	Enabled  bool           `json:"enabled" doc:"False: kept, not offered"`
	Title    string         `json:"title"`
	FreeOver string         `json:"free_over" doc:"Order amount from which the option is free; blank never"`
	Rates    []ShippingRate `json:"rates" doc:"The first rate is the option's price; each further rate is a price for specific collections or locations"`
	Delivery string         `json:"delivery" enum:"address,pickup_point" doc:"address: shipped to the customer's address; pickup_point: to a carrier pickup point the customer picks at checkout"`
	Carriers []string       `json:"carriers" doc:"A pickup option's carrier codes; empty for address"`
	// PickupStatus is a pickup option's state: offered, carrier_unavailable, state_tax, or the store's pickup state.
	PickupStatus string `json:"pickup_status,omitempty" enum:"offered,carrier_unavailable,state_tax,not_installed,scopes_pending,report_pending,report_failed,no_carriers,bridge_update_required" doc:"Pickup options only: offered, or why not (state_tax: every country its carriers reach is in pickup.state_tax_countries)"`
}

// ShippingPickupCarrier is a carrier the store's Shipping app delivers to pickup points with.
type ShippingPickupCarrier struct {
	Code      string   `json:"code"`
	Name      string   `json:"name"`
	Countries []string `json:"countries" doc:"Destination countries it serves at pickup points"`
}

// ShippingPickup is whether the store can offer pickup options (pickup-points.md "Admin").
type ShippingPickup struct {
	State string `json:"state" enum:"not_installed,scopes_pending,report_pending,report_failed,no_carriers,bridge_update_required,ready"`
	// Reason says which no_carriers it is; null in every other state, or when the app gave none.
	Reason       *string                 `json:"reason" enum:"provider_disconnected,provider_without_points,labels_off,no_point_carriers" doc:"With state no_carriers: why the app reported none (the merchant's action differs); null otherwise"`
	ProviderName string                  `json:"provider_name"`
	Carriers     []ShippingPickupCarrier `json:"carriers"`
	// LimitsNarrowed says a weight limit of the report may be lower than the carrier's.
	LimitsNarrowed bool `json:"limits_narrowed" doc:"True when the Shipping app measured a weight limit with a sample parcel, so it may be lower than the carrier's; false otherwise"`
	// StateTaxCountries are where no pickup point is offered because the store's tax there depends on the state.
	StateTaxCountries []string `json:"state_tax_countries" doc:"Countries where no pickup point is offered because the store's tax rates there depend on the state and a point's state cannot be told from its postcode (pickup-points.md Tax); sorted, empty when none"`
	// StateTaxAnywhere: those countries are blocked by a tax rate with a state and no country.
	StateTaxAnywhere bool `json:"state_tax_anywhere" doc:"True when state_tax_countries come from a tax rate with a region and no country, which applies in every country"`
}
type ShippingLocation struct {
	ID             int64  `json:"id"`
	Name           string `json:"name"`
	CountryCode    string `json:"country_code"`
	State          string `json:"state"`
	City           string `json:"city"`
	Postcode       string `json:"postcode"`
	Address        string `json:"address"`
	Phone          string `json:"phone"`
	Active         bool   `json:"active"`
	FulfillsOnline bool   `json:"fulfills_online"`
	// Pickup in store is dormant (shipping.md "Pickup in store"): read only here.
	PickupEnabled      bool   `json:"pickup_enabled" doc:"Let customers pick up orders directly at this location"`
	PickupTime         string `json:"pickup_time" enum:"one_hour,two_hours,four_hours,twenty_four_hours,two_to_four_days,five_or_more_days" doc:"Expected pickup date"`
	PickupInstructions string `json:"pickup_instructions" doc:"Ready for pickup notification instructions"`
}
type ShippingSnapshot struct {
	Version           string             `json:"version" doc:"The store's runtime revision; send it back as expected_version"`
	Pending           bool               `json:"pending" doc:"True while the newest saved revision has not reached the store"`
	Currency          string             `json:"currency"`
	Decimals          int                `json:"decimals"`
	WeightUnit        string             `json:"weight_unit"`
	Countries         []ShippingCountry  `json:"countries"`
	BaseCountry       string             `json:"base_country" doc:"The store address country"`
	ShippingCountries []string           `json:"shipping_countries" doc:"Countries the store ships to"`
	Markets           []ShippingMarket   `json:"markets"`
	Options           []ShippingOption   `json:"options" doc:"Ordered by market, then by their order within the market"`
	Locations         []ShippingLocation `json:"locations"`
	Pickup            ShippingPickup     `json:"pickup"`
}

// ShippingMutation is every action's body; each action reads its own fields
// (shipping.md "Admin API"):
//   - save-option: market_id, id (omit to create), enabled, title, free_over, rates
//   - delete-option: market_id, id
//   - reorder-options: market_id, ids (every option of the market once)
//   - set-policy: market_id, mode
type ShippingMutation struct {
	Version  string         `json:"expected_version" minLength:"1" maxLength:"64" doc:"The snapshot version the change was made on"`
	Key      string         `json:"idempotency_key" minLength:"16" maxLength:"100" pattern:"^[A-Za-z0-9_-]+$" doc:"Repeating the last request with the same key and body answers the current snapshot"`
	MarketID string         `json:"market_id" pattern:"^[a-z][a-z0-9-]{0,31}$"`
	ID       int64          `json:"id,omitempty" minimum:"0" doc:"Option ID; omit to create"`
	Enabled  *bool          `json:"enabled,omitempty"`
	Title    string         `json:"title,omitempty" maxLength:"100"`
	FreeOver string         `json:"free_over,omitempty" pattern:"^(\\d{1,10}(\\.\\d{1,6})?)?$"`
	Rates    []ShippingRate `json:"rates,omitempty" maxItems:"20" doc:"One type for every rate; each rate after the first names collections or locations"`
	IDs      []int64        `json:"ids,omitempty" maxItems:"200" uniqueItems:"true"`
	Mode     string         `json:"mode,omitempty" enum:"custom,inherit"`
	Delivery *string        `json:"delivery,omitempty" enum:"address" doc:"Only address delivery is available"`
	Carriers []string       `json:"carriers,omitempty" maxItems:"0" doc:"Omit or leave empty for address delivery"`
}

func list[A, B any](values []A, convert func(A) B) []B {
	out := make([]B, 0, len(values))
	for _, v := range values {
		out = append(out, convert(v))
	}
	return out
}

func orEmpty[T any](values []T) []T {
	if values == nil {
		return []T{}
	}
	return values
}

func rateDTO(r module.Rate) ShippingRate {
	out := ShippingRate{ID: r.ID, Type: r.Type, Cost: r.Cost, Bands: list(r.Bands, func(b module.Band) ShippingBand { return ShippingBand(b) }),
		DeliveryDetails: r.DeliveryDetails, Collections: orEmpty(r.Collections), Locations: orEmpty(r.Locations)}
	if r.TransitTime != nil {
		out.TransitTime = &ShippingTransit{r.TransitTime.Minimum, r.TransitTime.Maximum}
	}
	return out
}

func rateInput(r ShippingRate) module.Rate {
	out := module.Rate{ID: r.ID, Type: r.Type, Cost: r.Cost, Bands: list(r.Bands, func(b ShippingBand) module.Band { return module.Band(b) }),
		DeliveryDetails: r.DeliveryDetails, Collections: r.Collections, Locations: r.Locations}
	if r.TransitTime != nil {
		out.TransitTime = &module.Transit{Minimum: r.TransitTime.Minimum, Maximum: r.TransitTime.Maximum}
	}
	return out
}

func snapshotDTO(v module.Snapshot) ShippingSnapshot {
	return ShippingSnapshot{Version: v.Version, Pending: v.Pending, Currency: v.Currency, Decimals: v.Decimals, WeightUnit: v.WeightUnit, BaseCountry: v.BaseCountry, ShippingCountries: orEmpty(v.ShippingCountries),
		Countries: list(v.Countries, func(c module.Country) ShippingCountry {
			return ShippingCountry{Code: c.Code, Name: c.Name, States: list(c.States, func(s module.State) ShippingState { return ShippingState(s) })}
		}),
		Markets: list(v.Markets, func(m module.Market) ShippingMarket {
			m.Countries = orEmpty(m.Countries)
			return ShippingMarket(m)
		}),
		Options: list(v.Options, func(o module.Option) ShippingOption {
			return ShippingOption{ID: o.ID, MarketID: o.MarketID, Enabled: o.Enabled, Title: o.Title, FreeOver: o.FreeOver, Rates: list(o.Rates, rateDTO),
				Delivery: o.Delivery, Carriers: orEmpty(o.Carriers), PickupStatus: o.PickupStatus}
		}),
		Locations: list(v.Locations, func(l module.Location) ShippingLocation { return ShippingLocation(l) }),
		Pickup: ShippingPickup{State: v.Pickup.State, Reason: reasonOrNull(v.Pickup), ProviderName: v.Pickup.ProviderName, Carriers: list(v.Pickup.Carriers, func(c module.PickupCarrier) ShippingPickupCarrier {
			return ShippingPickupCarrier{Code: c.Code, Name: c.Name, Countries: orEmpty(c.Countries)}
		}), LimitsNarrowed: v.Pickup.LimitsNarrowed, StateTaxCountries: orEmpty(v.Pickup.StateTaxCountries), StateTaxAnywhere: v.Pickup.StateTaxAnywhere},
	}
}

func mutationInput(b ShippingMutation) module.Mutation {
	var rates []module.Rate
	if b.Rates != nil {
		rates = list(b.Rates, rateInput)
	}
	return module.Mutation{Version: b.Version, Key: b.Key, MarketID: b.MarketID, ID: b.ID, Enabled: b.Enabled, Title: b.Title, FreeOver: b.FreeOver, Rates: rates, IDs: b.IDs, Mode: b.Mode, Delivery: b.Delivery, Carriers: b.Carriers}
}

// reasonOrNull is the pickup reason for the Admin: null outside no_carriers or without one.
func reasonOrNull(p module.Pickup) *string {
	if p.State != module.PickupNoCarriers || p.Reason == "" {
		return nil
	}
	reason := p.Reason
	return &reason
}
