package shipping

import (
	"fmt"
	"math/big"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// The limits of shipping.md "Option". This module is the only writer of
// shipping_options, so these checks are the rules.
const (
	maxTitle       = 100
	maxDetails     = 100
	maxTransitDays = 99
	maxRates       = 20
	maxBands       = 20
	maxConditions  = 50
	maxOptions     = 200
)

// Actions are the shipping changes (shipping.md "Admin API").
const (
	ActionSaveOption     = "save-option"
	ActionDeleteOption   = "delete-option"
	ActionReorderOptions = "reorder-options"
	ActionSetPolicy      = "set-policy"
)

var (
	decimalPattern  = regexp.MustCompile(`^\d{1,10}(\.\d{1,6})?$`)
	rateIDPattern   = regexp.MustCompile(`^[A-Za-z0-9_-]{1,40}$`)
	marketIDPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
	keyPattern      = regexp.MustCompile(`^[A-Za-z0-9_-]{16,100}$`)
)

// InvalidError refuses a shipping write that breaks a rule. Field is the
// request path of the offending value (e.g. "rates[1].bands[0].maximum").
type InvalidError struct {
	Field   string
	Message string
}

func (e *InvalidError) Error() string { return e.Message }

func invalid(field, format string, args ...any) error {
	return &InvalidError{Field: field, Message: fmt.Sprintf(format, args...)}
}

// clean checks the shape of an action and returns the mutation holding only
// that action's fields, its rates normalized (empty lists, never null). What
// depends on the store (its markets, locations, price decimals and stored
// options) is checked by plan.
func clean(action string, in Mutation) (Mutation, error) {
	out := Mutation{Version: in.Version, Key: in.Key, MarketID: in.MarketID}
	if !keyPattern.MatchString(in.Key) {
		return out, invalid("idempotency_key", "A valid idempotency key is required.")
	}
	if in.Version == "" || len(in.Version) > 64 {
		return out, invalid("expected_version", "Reload shipping before saving.")
	}
	if !slices.Contains([]string{ActionSaveOption, ActionDeleteOption, ActionReorderOptions, ActionSetPolicy}, action) {
		return out, invalid("action", "Unknown shipping action.")
	}
	if !marketIDPattern.MatchString(in.MarketID) {
		return out, invalid("market_id", "Choose a market.")
	}
	switch action {
	case ActionSetPolicy:
		if in.Mode != "custom" && in.Mode != "inherit" {
			return out, invalid("mode", "Choose whether the market has its own shipping or follows its parent.")
		}
		out.Mode = in.Mode
	case ActionDeleteOption:
		if in.ID < 1 {
			return out, invalid("id", "Choose a shipping option.")
		}
		out.ID = in.ID
	case ActionReorderOptions:
		if len(in.IDs) == 0 || len(in.IDs) > maxOptions {
			return out, invalid("ids", "List every shipping option of the market once.")
		}
		seen := map[int64]bool{}
		for i, id := range in.IDs {
			if id < 1 || seen[id] {
				return out, invalid(fmt.Sprintf("ids[%d]", i), "List every shipping option of the market once.")
			}
			seen[id] = true
		}
		out.IDs = slices.Clone(in.IDs)
	case ActionSaveOption:
		return option(out, in)
	}
	return out, nil
}

func option(out, in Mutation) (Mutation, error) {
	if in.Enabled == nil {
		return out, invalid("enabled", "Choose whether the option is offered.")
	}
	enabled := *in.Enabled
	out.Enabled = &enabled
	out.Title = strings.TrimSpace(in.Title)
	if out.Title == "" || utf8.RuneCountInString(out.Title) > maxTitle {
		return out, invalid("title", "Enter a name of up to %d characters.", maxTitle)
	}
	if in.ID < 0 {
		return out, invalid("id", "Choose a shipping option.")
	}
	out.ID = in.ID
	if in.FreeOver != "" && !decimalPattern.MatchString(in.FreeOver) {
		return out, invalid("free_over", "Enter a non-negative amount.")
	}
	out.FreeOver = in.FreeOver
	if in.Delivery != nil {
		delivery := *in.Delivery
		switch delivery {
		case DeliveryAddress:
			if len(in.Carriers) > 0 {
				return out, invalid("carriers", "An option that ships to an address has no pickup carriers.")
			}
			out.Carriers = []string{}
		case DeliveryPickupPoint:
			return out, &PickupUnavailableError{State: PickupNotInstalled}
		default:
			return out, invalid("delivery", "Choose address delivery.")
		}
		out.Delivery = &delivery
	} else if in.Carriers != nil {
		return out, invalid("carriers", "Send carriers together with delivery.")
	}
	if len(in.Rates) == 0 || len(in.Rates) > maxRates {
		return out, invalid("rates", "Add 1 to %d rates.", maxRates)
	}
	out.Rates = make([]Rate, len(in.Rates))
	ids := map[string]bool{}
	for i, r := range in.Rates {
		field := fmt.Sprintf("rates[%d]", i)
		if !rateIDPattern.MatchString(r.ID) || ids[r.ID] {
			return out, invalid(field+".id", "Each rate needs its own ID of up to 40 letters, digits, - or _.")
		}
		ids[r.ID] = true
		// An option prices one way: every rate has the type of the first.
		if i > 0 && r.Type != in.Rates[0].Type {
			return out, invalid(field+".type", "Every price in a shipping option uses the same pricing.")
		}
		cleaned, err := rate(field, r)
		if err != nil {
			return out, err
		}
		// The first rate is the option's price; each further one is a price for
		// specific products or locations.
		if i > 0 && len(cleaned.Collections) == 0 && len(cleaned.Locations) == 0 {
			return out, invalid(field+".collections", "Choose the products or locations this price is for.")
		}
		out.Rates[i] = cleaned
	}
	return out, nil
}

// rate checks one rate and returns it with empty lists instead of null.
func rate(field string, r Rate) (Rate, error) {
	out := Rate{ID: r.ID, Type: r.Type, Bands: []Band{}}
	if utf8.RuneCountInString(r.DeliveryDetails) > maxDetails {
		return out, invalid(field+".delivery_details", "Delivery details can have up to %d characters.", maxDetails)
	}
	details := strings.TrimSpace(r.DeliveryDetails)
	if r.Type != "flat" && details != "" {
		return out, invalid(field+".delivery_details", "Only flat rates have delivery details.")
	}
	out.DeliveryDetails = details
	if t := r.TransitTime; t != nil {
		if t.Minimum < 1 || t.Maximum > maxTransitDays || t.Minimum > t.Maximum {
			return out, invalid(field+".transit_time", "Transit time is 1 to %d business days, the minimum not above the maximum.", maxTransitDays)
		}
		out.TransitTime = &Transit{t.Minimum, t.Maximum}
	}
	switch r.Type {
	case "flat":
		if !decimalPattern.MatchString(r.Cost) {
			return out, invalid(field+".cost", "Enter a non-negative price.")
		}
		if len(r.Bands) > 0 {
			return out, invalid(field+".bands", "A flat rate has no ranges.")
		}
		out.Cost = r.Cost
	case "amount", "weight":
		if r.Cost != "" {
			return out, invalid(field+".cost", "Ranged rates price each range.")
		}
		if len(r.Bands) == 0 || len(r.Bands) > maxBands {
			return out, invalid(field+".bands", "Add 1 to %d ranges.", maxBands)
		}
		var previous *big.Rat
		for i, b := range r.Bands {
			at := fmt.Sprintf("%s.bands[%d]", field, i)
			if !decimalPattern.MatchString(b.Minimum) || (b.Maximum != "" && !decimalPattern.MatchString(b.Maximum)) || !decimalPattern.MatchString(b.Cost) {
				return out, invalid(at, "Enter valid range bounds and a non-negative price.")
			}
			minimum, _ := new(big.Rat).SetString(b.Minimum)
			if i > 0 && (previous == nil || minimum.Cmp(previous) < 0) {
				return out, invalid(at+".minimum", "Ranges must be in order and must not overlap.")
			}
			previous = nil
			if b.Maximum != "" {
				previous, _ = new(big.Rat).SetString(b.Maximum)
				if previous.Cmp(minimum) <= 0 {
					return out, invalid(at+".maximum", "A range's maximum must be above its minimum.")
				}
			}
			out.Bands = append(out.Bands, Band{Minimum: b.Minimum, Maximum: b.Maximum, Cost: b.Cost})
		}
	default:
		return out, invalid(field+".type", "Choose a flat, order amount or weight rate.")
	}
	var err error
	if out.Collections, err = ids(field+".collections", r.Collections); err != nil {
		return out, err
	}
	out.Locations, err = ids(field+".locations", r.Locations)
	return out, err
}

// ids checks Applies to (collections) or Ships from (locations): up to 50
// distinct positive IDs, empty meaning all.
func ids(field string, values []int64) ([]int64, error) {
	if len(values) > maxConditions {
		return nil, invalid(field, "Choose up to %d.", maxConditions)
	}
	seen := map[int64]bool{}
	for i, v := range values {
		if v < 1 || seen[v] {
			return nil, invalid(fmt.Sprintf("%s[%d]", field, i), "List each entry once.")
		}
		seen[v] = true
	}
	return append([]int64{}, values...), nil
}

// money reports whether a decimal has no more significant decimal places
// than the store's prices.
func money(value string, decimals int) bool {
	_, fraction, _ := strings.Cut(value, ".")
	return len(strings.TrimRight(fraction, "0")) <= decimals
}

// amounts checks every money value of an option against the store's price
// decimals: the free threshold, each price, and an order-amount rate's bounds.
// Weight bounds are in the store's weight unit, not money.
func amounts(in Mutation, decimals int) error {
	if !money(in.FreeOver, decimals) {
		return invalid("free_over", "Enter an amount in the store currency.")
	}
	for i, r := range in.Rates {
		field := fmt.Sprintf("rates[%d]", i)
		if !money(r.Cost, decimals) {
			return invalid(field+".cost", "Enter a price in the store currency.")
		}
		for j, b := range r.Bands {
			at := fmt.Sprintf("%s.bands[%d]", field, j)
			if !money(b.Cost, decimals) {
				return invalid(at+".cost", "Enter a price in the store currency.")
			}
			if r.Type == "amount" && (!money(b.Minimum, decimals) || !money(b.Maximum, decimals)) {
				return invalid(at, "Order amounts use the store currency's decimal places.")
			}
		}
	}
	return nil
}
