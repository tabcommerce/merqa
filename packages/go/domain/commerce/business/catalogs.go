package business

import (
	"regexp"
	"slices"
)

const MaxCompanyCatalogs = 25

var catalogID = regexp.MustCompile(`^[a-z][a-z0-9-]{0,47}$`)

// An omitted list may come from a single-catalog location or order. A
// supplied list, including an empty one, takes precedence over that field.
func assignedCatalogs(ids []string, legacy string) []string {
	if ids == nil && legacy != "" {
		return []string{legacy}
	}
	return ids
}

func (p CompanyPurchasing) AssignedCatalogs() []string {
	return assignedCatalogs(p.CatalogIDs, p.Catalog)
}

// SetCatalogs keeps the primary ID available to single-catalog readers.
func (p *CompanyPurchasing) SetCatalogs(ids []string) {
	p.CatalogIDs = nil
	p.Catalog = ""
	if len(ids) > 0 {
		p.CatalogIDs = slices.Clone(ids)
		p.Catalog = ids[0]
	}
}

func validCatalogs(ids []string) bool {
	if len(ids) > MaxCompanyCatalogs {
		return false
	}
	for i, id := range ids {
		if !catalogID.MatchString(id) || slices.Contains(ids[:i], id) {
			return false
		}
	}
	return true
}

// MatchesCatalogs ignores assignment order. Changing any member of the set
// requires a new checkout, even if the first catalog stayed the same.
func (p BusinessPurchase) MatchesCatalogs(current BusinessPurchase) bool {
	quoted := assignedCatalogs(p.CatalogIDs, p.Catalog)
	now := assignedCatalogs(current.CatalogIDs, current.Catalog)
	if len(quoted) != len(now) {
		return false
	}
	return slices.Equal(slices.Sorted(slices.Values(quoted)), slices.Sorted(slices.Values(now)))
}
