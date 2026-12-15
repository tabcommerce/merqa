package shippinglabels

import (
	"errors"
	"math"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	pointID     = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,64}$`)
	carrierCode = regexp.MustCompile(`^[a-z0-9][a-z0-9_]{0,39}$`)
	country     = regexp.MustCompile(`^[A-Z]{2}$`)
	clock       = regexp.MustCompile(`^(?:[01]\d|2[0-3]):[0-5]\d$|^24:00$`)
)

// ValidCarrier reports whether s is a carrier code.
func ValidCarrier(s string) bool { return carrierCode.MatchString(s) }

func plain(s string, min, max int) bool {
	n := utf8.RuneCountInString(s)
	return utf8.ValidString(s) && n >= min && n <= max && !strings.ContainsFunc(s, unicode.IsControl)
}

// ErrInvalidRequest is a request that breaks the contract.
var ErrInvalidRequest = errors.New("invalid pickup point search")
var ErrNoLocation = errors.New("pickup location not found")
var ErrNoPoint = errors.New("pickup point unavailable")

// Validate checks a request before the carrier lookup.
func (r Search) Validate() error {
	if !country.MatchString(r.Country) || len(r.Carriers) < 1 || len(r.Carriers) > MaxCarriers || r.WeightGrams < 0 || r.WeightGrams > 1_000_000 {
		return ErrInvalidRequest
	}
	seen := map[string]bool{}
	for _, c := range r.Carriers {
		if !ValidCarrier(c) || seen[c] {
			return ErrInvalidRequest
		}
		seen[c] = true
	}
	switch r.Op {
	case "", "search":
		if !plain(r.Postcode, 0, 12) || !plain(r.City, 0, 80) || strings.TrimSpace(r.Postcode+r.City) == "" || r.Limit < 1 || r.Limit > MaxPoints || !plain(r.Locale, 0, 35) {
			return ErrInvalidRequest
		}
	case "get":
		if !pointID.MatchString(r.ID) {
			return ErrInvalidRequest
		}
	default:
		return ErrInvalidRequest
	}
	return nil
}

// Valid reports whether the point keeps every rule for a request in country with these carriers.
func (p Point) Valid(countryCode string, carriers []string) bool {
	if !pointID.MatchString(p.ID) || !ValidCarrier(p.Carrier) || !slices.Contains(carriers, p.Carrier) || p.Country != countryCode ||
		!plain(p.CarrierName, 0, 60) || !plain(p.Name, 1, 120) || !plain(p.Street, 1, 120) || !plain(p.HouseNumber, 0, 20) ||
		!plain(p.Postcode, 0, 12) || !plain(p.City, 1, 80) || len(p.OpeningHours) > 21 {
		return false
	}
	switch p.Type {
	case TypeLocker, TypeShop, TypePostOffice, TypeDepot:
	default:
		return false
	}
	switch p.PostNumber {
	case PostNumberRequired, PostNumberOptional, PostNumberNone:
	default:
		return false
	}
	if p.Latitude != nil && (math.IsNaN(*p.Latitude) || *p.Latitude < -90 || *p.Latitude > 90) ||
		p.Longitude != nil && (math.IsNaN(*p.Longitude) || *p.Longitude < -180 || *p.Longitude > 180) ||
		p.DistanceM != nil && *p.DistanceM < 0 {
		return false
	}
	for _, h := range p.OpeningHours {
		if h.Day < 1 || h.Day > 7 || !clock.MatchString(h.Open) || !clock.MatchString(h.Close) || h.Open == "24:00" || h.Open >= h.Close {
			return false
		}
	}
	return true
}

const MaxPoints = 20
const MaxCarriers = 10
