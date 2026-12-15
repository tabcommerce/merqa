package markets

import (
	"slices"
	"strings"

	"tabcommerce.io/domain/commerce/catalogstock"
	"tabcommerce.io/domain/storefront/data"
)

type Row = catalogstock.MarketRow

func Rows(raw []byte) ([]Row, error) { return catalogstock.MarketRows(raw) }

// BuildDirectory derives the routing directory from the store's own markets
// document: the primary market's first language has no prefix, its other
// languages /<language>; every other storefront market /<id> and
// /<id>/<language>.
func BuildDirectory(raw []byte) (*data.MarketDirectory, error) {
	rows, err := Rows(raw)
	if err != nil {
		return nil, err
	}
	dir := &data.MarketDirectory{Markets: []data.Market{}}
	index := map[string]int{}
	for _, r := range rows {
		if !r.Storefront() {
			if !r.IsActive() && !r.Primary {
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
		if r.Storefront() || !r.IsActive() {
			continue
		}
		if i, ok := index[catalogstock.StorefrontOf(rows, r.ParentID)]; ok {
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
