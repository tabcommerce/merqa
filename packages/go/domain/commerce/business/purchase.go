// Package business describes company purchasing policies and order snapshots.
package business

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"tabcommerce.io/domain/commerce/postal"
)

// CompanyPurchasing belongs to one location. Only customer primary keys confer access.
// Neither a billing address nor an email claim identifies an authorized buyer.
type CompanyPurchasing struct {
	DepositPercent int               `json:"deposit_percent,omitempty" minimum:"0" maximum:"99"`
	TaxExempt      bool              `json:"tax_exempt,omitempty"`
	ReverseCharge  bool              `json:"reverse_charge,omitempty"`
	Buyers         map[string]string `json:"buyers" maxProperties:"200"`
	Catalog        string            `json:"catalog" maxLength:"48"`
	CatalogIDs     []string          `json:"catalog_ids,omitempty" maxItems:"25" uniqueItems:"true" doc:"Assigned catalogs. When provided, replaces the assignment and sets catalog to the first ID. An empty list clears it."`
	Terms          int               `json:"terms" minimum:"0" maximum:"90"`
	Review         bool              `json:"review"`
	Flexible       bool              `json:"flexible"`
	Address        map[string]string `json:"address" maxProperties:"10"`
}

func (p CompanyPurchasing) Validate() ([]int64, bool) {
	if p.TaxExempt && p.ReverseCharge || p.DepositPercent < 0 || p.DepositPercent > 99 || p.DepositPercent != 0 && p.Terms == 0 {
		return nil, false
	}
	fixed := !p.Flexible && (len(p.Address) > 0 || len(p.Buyers) > 0 && !p.Review)
	if p.Buyers == nil || len(p.Buyers) > 200 || p.Address == nil || !ValidCompanyAddress(p.Address, fixed) || !validCatalogs(p.AssignedCatalogs()) {
		return nil, false
	}
	// A buyer can complete a one-time shipping address at checkout.
	if p.Flexible && len(p.Address) > 0 && len(ShippingAddressErrors(p)) > 0 {
		return nil, false
	}
	switch p.Terms {
	case 0, 7, 15, 30, 45, 60, 90:
	default:
		return nil, false
	}
	ids := make([]int64, 0, len(p.Buyers))
	for k, role := range p.Buyers {
		id, err := strconv.ParseInt(k, 10, 64)
		if err != nil || id <= 0 || strconv.FormatInt(id, 10) != k || (role != "ordering" && role != "admin") {
			return nil, false
		}
		ids = append(ids, id)
	}
	return ids, true
}

// ValidCompanyAddress checks both the shipping and billing address formats.
// A required address must have a destination, even when it has no recipient.
func ValidCompanyAddress(address map[string]string, required bool) bool {
	if len(address) > 10 {
		return false
	}
	for k, v := range address {
		switch k {
		case "country", "state", "postcode", "city", "address_1", "address_2", "first_name", "last_name", "phone", "company":
		default:
			return false
		}
		if utf8.RuneCountInString(v) > 200 || strings.ContainsRune(v, 0) {
			return false
		}
	}
	return !required || len(FixedAddressErrors(address)) == 0
}

func FixedAddressErrors(a map[string]string) []postal.Issue {
	return postal.DestinationErrors(a["country"], a["address_1"], a["city"], a["state"], a["postcode"])
}

// A one-time destination may be completed at checkout. Only the street,
// country and (where used) city identify the location's starting address.
func ShippingAddressErrors(p CompanyPurchasing) []postal.Issue {
	issues := FixedAddressErrors(p.Address)
	if !p.Flexible {
		return issues
	}
	return slices.DeleteFunc(issues, func(issue postal.Issue) bool { return issue.Field == "postcode" || issue.Field == "state" })
}

// BusinessPurchase records the terms agreed when the order was submitted. Never include buyer lists.
type BusinessPurchase struct {
	unsplitPercent  int
	DepositPercent  int      `json:"deposit_percent,omitempty" minimum:"0" maximum:"99"`
	TaxExempt       bool     `json:"tax_exempt,omitempty"`
	ReverseCharge   bool     `json:"reverse_charge,omitempty"`
	DepositAmount   string   `json:"deposit_amount,omitempty"`
	BalanceAmount   string   `json:"balance_amount,omitempty"`
	DepositReceived bool     `json:"deposit_received,omitempty"`
	LocationID      string   `json:"location_id"`
	Company         string   `json:"company"`
	Location        string   `json:"location"`
	Catalog         string   `json:"catalog"`
	CatalogIDs      []string `json:"catalog_ids,omitempty" maxItems:"25" uniqueItems:"true"`
	Terms           int      `json:"terms"`
	Review          bool     `json:"review"`
	PO              string   `json:"po"`
	Revision        string   `json:"revision"`
}

// Keep the agreement for an unsplittable quote in storage only. Payment
// clients must see deposit fields only when there is an amount to collect.
type purchaseSnapshot struct {
	BusinessPurchase
	UnsplitPercent int `json:"unsplit_deposit_percent,omitempty"`
}

func Snapshot(raw []byte) *BusinessPurchase {
	var p purchaseSnapshot
	if json.Unmarshal(raw, &p) != nil || p.LocationID == "" {
		return nil
	}
	p.CatalogIDs = assignedCatalogs(p.CatalogIDs, p.Catalog)
	p.unsplitPercent = p.UnsplitPercent
	return &p.BusinessPurchase
}
func (p *BusinessPurchase) Encode() []byte {
	if p == nil {
		return []byte("{}")
	}
	b, _ := json.Marshal(purchaseSnapshot{BusinessPurchase: *p, UnsplitPercent: p.unsplitPercent})
	return b
}
func (p CompanyPurchasing) Match(addr map[string]any) bool {
	if p.Flexible {
		return true
	}
	for _, k := range []string{"address_1", "address_2", "city", "state", "postcode", "country"} {
		v, _ := addr[k].(string)
		if !strings.EqualFold(strings.TrimSpace(v), strings.TrimSpace(p.Address[k])) {
			return false
		}
	}
	return true
}
