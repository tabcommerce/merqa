package data

import (
	"slices"
	"strings"
	"unicode/utf8"
)

type ProductFilter struct {
	Key    string   `json:"key" maxLength:"160"`
	Values []string `json:"values,omitempty" maxItems:"50" nullable:"false"`
	Min    string   `json:"min,omitempty" maxLength:"40"`
	Max    string   `json:"max,omitempty" maxLength:"40"`
}
type ProductQuery struct {
	Prefix     bool            `json:"prefix,omitempty"`
	Search     string          `json:"search,omitempty" maxLength:"100"`
	Collection int64           `json:"collection,omitempty" minimum:"0"`
	Page       int             `json:"page,omitempty" minimum:"1" maximum:"25000" nullable:"false"`
	PerPage    int             `json:"per_page,omitempty" minimum:"1" maximum:"250" nullable:"false"`
	First      int             `json:"first,omitempty" minimum:"1" maximum:"250" nullable:"false"`
	After      string          `json:"after,omitempty" minLength:"1" maxLength:"8192" nullable:"false"`
	Last       int             `json:"last,omitempty" minimum:"1" maximum:"250" nullable:"false"`
	Before     string          `json:"before,omitempty" minLength:"1" maxLength:"8192" nullable:"false"`
	Filters    []ProductFilter `json:"filters,omitempty" maxItems:"10" nullable:"false"`
	// Sort is a Shopify sort_by value; manual (the default) is the stored order.
	// Sorted queries page by number, not cursor.
	Sort string `json:"sort,omitempty" enum:"manual,best-selling,title-ascending,title-descending,price-ascending,price-descending,created-ascending,created-descending"`
}

// Normalized orders set-valued filters as the Bridge does for catalog cursors.
func (q ProductQuery) Normalized() ProductQuery {
	if utf8.RuneCountInString(q.Search) <= 100 {
		q.Search = strings.Trim(q.Search, " \t\r\n\v\x00")
	}
	q.Filters = slices.Clone(q.Filters)
	for i := range q.Filters {
		q.Filters[i].Values = slices.Clone(q.Filters[i].Values)
		slices.Sort(q.Filters[i].Values)
	}
	slices.SortStableFunc(q.Filters, func(a, b ProductFilter) int { return strings.Compare(a.Key, b.Key) })
	return q
}

// SortOptions are the shopper sort orders, as Shopify's collection.sort_options.
var SortOptions = []struct{ Value, Name string }{
	{"manual", "Featured"}, {"best-selling", "Best selling"}, {"title-ascending", "Alphabetically, A-Z"}, {"title-descending", "Alphabetically, Z-A"},
	{"price-ascending", "Price, low to high"}, {"price-descending", "Price, high to low"}, {"created-ascending", "Date, old to new"}, {"created-descending", "Date, new to old"},
}

type FacetValue struct {
	Value string `json:"value"`
	Label string `json:"label"`
	Count int    `json:"count"`
}
type Facet struct {
	Key       string       `json:"key"`
	Label     string       `json:"label"`
	Type      string       `json:"type"`
	Min       string       `json:"min,omitempty"`
	Max       string       `json:"max,omitempty"`
	Truncated bool         `json:"truncated"`
	Values    []FacetValue `json:"values"`
}
type CatalogPageInfo struct {
	HasPreviousPage bool    `json:"has_previous_page"`
	HasNextPage     bool    `json:"has_next_page"`
	StartCursor     *string `json:"start_cursor"`
	EndCursor       *string `json:"end_cursor"`
}

type ProductQueryResult struct {
	// Bridge-only cache metadata. A nil deadline on a priced listing cannot establish freshness.
	PriceValidUntil          *int64           `json:"-"`
	FiltersAvailable         bool             `json:"filters_available"`
	FiltersUnavailableReason string           `json:"filters_unavailable_reason"`
	ResultsLimited           bool             `json:"results_limited"`
	ResultsLimit             int              `json:"results_limit"`
	PageInfo                 *CatalogPageInfo `json:"page_info,omitempty"`
	Products                 []Product        `json:"products"`
	Total                    int              `json:"total"`
	Page                     int              `json:"page"`
	Pages                    int              `json:"pages"`
	Facets                   []Facet          `json:"facets"`
}
