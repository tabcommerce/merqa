package runtime

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"tabcommerce.io/domain/storefront/data"
)

// marketRow is what the directory reads of one market of the store's markets document
// (store_markets.markets).
type marketRow struct {
	ID               string   `json:"id"`
	Name             string   `json:"name"`
	Primary          bool     `json:"primary"`
	Active           *bool    `json:"active"`
	Countries        []string `json:"countries"`
	Currency         string   `json:"currency"`
	Languages        []string `json:"languages"`
	ParentID         string   `json:"parent_id"`
	Domain           string   `json:"domain"`
	ConsentMode      string   `json:"consent_mode"`
	WithdrawalSource string   `json:"withdrawal_source"`
	Withdrawal       *bool    `json:"withdrawal_enabled"`
	Inheritance      struct {
		Currency       string `json:"currency"`
		Catalogs       string `json:"catalogs"`
		DomainLanguage string `json:"domain_language"`
	} `json:"inheritance"`
}

// active: a market without the switch is active.
func (r marketRow) active() bool { return r.Primary || r.Active == nil || *r.Active }

// storefront reports whether the market has its own storefront: the primary market, and every active
// market that owns its currency, catalogs or domain and languages and sells to whole countries. The others
// only add delivery destinations to the nearest storefront market above them.
func (r marketRow) storefront() bool {
	if r.Primary {
		return true
	}
	if !r.active() {
		return false
	}
	if r.Inheritance.Currency == "inherit" && r.Inheritance.Catalogs == "inherit" && r.Inheritance.DomainLanguage == "inherit" {
		return false
	}
	return !slices.ContainsFunc(r.Countries, func(c string) bool { return strings.Contains(c, ":") })
}

// ErrDocument: the store's markets document cannot be read as markets.
var ErrDocument = errors.New("runtime: the store's markets document is invalid")

func marketRows(raw []byte) ([]marketRow, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var rows []marketRow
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

// storefrontOf is the storefront market a market's shoppers buy in: itself, or the nearest storefront
// market above it. Empty when there is none.
func storefrontOf(rows []marketRow, id string) string {
	byID := make(map[string]marketRow, len(rows))
	for _, r := range rows {
		byID[r.ID] = r
	}
	for range len(rows) + 1 {
		r, ok := byID[id]
		if !ok {
			return ""
		}
		if r.storefront() {
			return r.ID
		}
		id = r.ParentID
	}
	return ""
}

// BuildDirectory derives the storefront market directory (market-inheritance.md "Directory") from the
// store's own markets document, by the rule the Storefront routes with
// (services/storefront/internal/modules/markets.BuildDirectory; TestBuildDirectoryMatchesTheStorefrontRule
// holds the two to the same fixture): the primary market's first language has no prefix, its other
// languages /<language>; every other storefront market /<id> and /<id>/<language>. A store without a
// document has an empty directory.
func BuildDirectory(raw []byte) (*data.MarketDirectory, error) {
	rows, err := marketRows(raw)
	if err != nil {
		return nil, err
	}
	dir := &data.MarketDirectory{Markets: []data.Market{}}
	index := map[string]int{}
	for _, r := range rows {
		if !r.storefront() {
			if !r.active() && !r.Primary {
				dir.InactivePrefixes = append(dir.InactivePrefixes, "/"+r.ID)
			}
			continue
		}
		langs := r.Languages
		if len(langs) == 0 {
			langs = []string{"en_US"}
		}
		m := data.Market{ID: r.ID, Name: r.Name, Primary: r.Primary, Countries: append([]string{}, r.Countries...), Currency: r.Currency, Languages: langs, ParentID: r.ParentID, Domain: r.Domain}
		if r.ConsentMode == "required" || r.ConsentMode == "legacy" {
			m.ConsentMode = r.ConsentMode
		}
		if r.WithdrawalSource == "custom" && r.Withdrawal != nil {
			m.WithdrawalEnabled = r.Withdrawal
		}
		base := "/" + r.ID
		if r.Primary {
			base = ""
		}
		used := map[string]bool{}
		for i, locale := range langs {
			prefix := base
			if i > 0 {
				lang, _, _ := strings.Cut(strings.ToLower(locale), "_")
				if used[lang] {
					lang = strings.ReplaceAll(strings.ToLower(locale), "_", "-")
				}
				used[lang] = true
				prefix = base + "/" + lang
			}
			m.Paths = append(m.Paths, data.MarketPath{Locale: locale, Prefix: prefix})
		}
		index[r.ID] = len(dir.Markets)
		dir.Markets = append(dir.Markets, m)
	}
	// Delivery-only markets sell through the storefront market above them.
	for _, r := range rows {
		if r.storefront() || !r.active() {
			continue
		}
		if i, ok := index[storefrontOf(rows, r.ParentID)]; ok {
			for _, c := range r.Countries {
				if !slices.Contains(dir.Markets[i].Countries, c) {
					dir.Markets[i].Countries = append(dir.Markets[i].Countries, c)
				}
			}
		}
	}
	// The primary market leads so an unprefixed path resolves to it first.
	slices.SortStableFunc(dir.Markets, func(a, b data.Market) int {
		switch {
		case a.Primary && !b.Primary:
			return -1
		case b.Primary && !a.Primary:
			return 1
		}
		return 0
	})
	return dir, nil
}
