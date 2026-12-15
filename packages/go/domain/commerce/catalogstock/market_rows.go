package catalogstock

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
)

// MarketRow is one market of the store's own markets document (store_markets.markets).
type MarketRow struct {
	ID               string   `json:"id"`
	Name             string   `json:"name"`
	Primary          bool     `json:"primary"`
	Active           *bool    `json:"active"`
	Countries        []string `json:"countries"`
	Currency         string   `json:"currency"`
	CurrencyDecimals *int     `json:"currency_decimals"`
	Rate             string   `json:"rate"`
	Rounding         string   `json:"rounding"`
	Languages        []string `json:"languages"`
	ParentID         string   `json:"parent_id"`
	Domain           string   `json:"domain"`
	ConsentMode      string   `json:"consent_mode"`
	WithdrawalSource string   `json:"withdrawal_source"`
	Withdrawal       *bool    `json:"withdrawal_enabled"`
	Commerce         map[string]struct {
		Source string
		Values map[string]string
	} `json:"commerce,omitempty"`
	Inheritance struct {
		Currency       string `json:"currency"`
		Catalogs       string `json:"catalogs"`
		DomainLanguage string `json:"domain_language"`
		Shipping       string `json:"shipping"`
	} `json:"inheritance"`
}

// IsActive: a market without the switch is active.
func (r MarketRow) IsActive() bool { return r.Primary || r.Active == nil || *r.Active }

// Storefront reports whether the market has its own storefront: the primary
// market, and every active market that owns its currency, catalogs or domain
// and languages and sells to whole countries. The others only add delivery
// destinations to the nearest storefront market above them.
func (r MarketRow) Storefront() bool {
	if r.Primary {
		return true
	}
	if !r.IsActive() {
		return false
	}
	if r.Inheritance.Currency == "inherit" && r.Inheritance.Catalogs == "inherit" && r.Inheritance.DomainLanguage == "inherit" {
		return false
	}
	return !slices.ContainsFunc(r.Countries, func(c string) bool { return strings.Contains(c, ":") })
}

var ErrDocument = errors.New("markets: the store's markets document is invalid")

// MarketRows decodes the markets document. A store that never saved one has none.
func MarketRows(raw []byte) ([]MarketRow, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var rows []MarketRow
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, ErrDocument
	}
	seen := map[string]bool{}
	for _, r := range rows {
		if r.ID == "" || seen[r.ID] {
			return nil, ErrDocument
		}
		seen[r.ID] = true
	}
	return rows, nil
}

// StorefrontOf is the storefront market a market's shoppers buy in: itself, or
// the nearest storefront market above it. Empty when there is none.
func StorefrontOf(rows []MarketRow, id string) string {
	byID := make(map[string]MarketRow, len(rows))
	for _, r := range rows {
		byID[r.ID] = r
	}
	for range len(rows) + 1 {
		r, ok := byID[id]
		if !ok {
			return ""
		}
		if r.Storefront() {
			return r.ID
		}
		id = r.ParentID
	}
	return ""
}
