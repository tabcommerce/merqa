package postal

import "strings"

func InvalidUSState(country, code string) bool {
	if country != "US" || code == "" {
		return false
	}
	for postal := range Subdivisions("US") {
		if strings.EqualFold(postal, code) {
			return false
		}
	}
	return true
}

type Issue struct {
	Field, Message string
}

// DestinationErrors checks only the fields a location can lock. Checkout
// validates the buyer's identity and contact details separately.
func DestinationErrors(country, street, city, state, postcode string) []Issue {
	country = strings.ToUpper(strings.TrimSpace(country))
	state = strings.TrimSpace(state)
	p := ForCountry(country)
	var out []Issue
	if strings.TrimSpace(street) == "" {
		out = append(out, Issue{"address_1", "Address is required."})
	}
	if InvalidUSState(country, state) {
		out = append(out, Issue{"state", "Select a valid state."})
	}
	if strings.Contains(p.Required, "C") && strings.TrimSpace(city) == "" {
		out = append(out, Issue{"city", "City is required."})
	}
	if strings.Contains(p.Required, "S") && state == "" {
		out = append(out, Issue{"state", "State is required."})
	}
	if len(country) != 2 || strings.Trim(country, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") != "" {
		out = append(out, Issue{"country", "Select a country."})
	}
	if strings.Contains(p.Layout, "Z") {
		zip := strings.ToUpper(strings.TrimSpace(postcode))
		if zip == "" {
			out = append(out, Issue{"postcode", "Postal code is required."})
		} else if p.postal != nil && !p.postal.MatchString(zip) {
			out = append(out, Issue{"postcode", "Enter a valid postal code."})
		}
	}
	return out
}
