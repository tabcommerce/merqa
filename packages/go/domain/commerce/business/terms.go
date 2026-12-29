package business

import (
	"math/big"
	"slices"
	"strings"

	"tabcommerce.io/domain/commerce/catalogstock"
)

// LocationPolicy is the stored policy. Only the server writes VAT evidence.
// The public write model deliberately embeds no verification fields.
type LocationPolicy struct {
	CompanyPurchasing
	VATStatus    string `json:"vat_status,omitempty"`
	VATCheckedAt string `json:"vat_checked_at,omitempty"`
	VATCountry   string `json:"vat_country,omitempty"`
}

func (p CompanyPurchasing) RequiresReview() bool {
	return p.Review || !p.Flexible && len(p.Address) == 0
}

func CrossBorderVAT(origin, destination string) bool {
	return catalogstock.EUCountry(origin) && origin != destination && (catalogstock.EUCountry(destination) || destination == "GB")
}

// ApplyPolicy freezes the location catalogs and the effective tax and deposit terms.
func (p LocationPolicy) ApplyPolicy(order *BusinessPurchase, origin, destination string) {
	order.CatalogIDs = slices.Clone(p.AssignedCatalogs())
	order.Catalog = ""
	if len(order.CatalogIDs) > 0 {
		order.Catalog = order.CatalogIDs[0]
	}
	order.unsplitPercent = 0
	order.DepositPercent = p.DepositPercent
	order.TaxExempt = p.TaxExempt
	destination = strings.ToUpper(strings.TrimSpace(destination))
	order.ReverseCharge = !p.TaxExempt && p.ReverseCharge && p.VATStatus == "valid" && p.VATCountry == destination &&
		strings.EqualFold(p.Address["country"], destination) && CrossBorderVAT(origin, destination)
}

func (p *BusinessPurchase) Exempt() bool { return p != nil && (p.TaxExempt || p.ReverseCharge) }

// FreezeDeposit rounds half up in minor units. A deposit and its balance
// must both be payable. A draft uses net merchandise as the deposit basis.
func (p *BusinessPurchase) FreezeDeposit(total, base int64, places int) int64 {
	if p == nil || p.DepositPercent == 0 {
		return 0
	}
	pct := int64(p.DepositPercent)
	p.DepositPercent, p.DepositAmount, p.BalanceAmount = 0, "", ""
	if p.Terms <= 0 || pct < 1 || pct > 99 || base < 0 || base > total || places < 0 || places > 6 {
		return 0
	}
	amount := base/100*pct + (base%100*pct+50)/100
	if amount <= 0 || amount >= total {
		p.unsplitPercent = int(pct)
		return 0
	}
	unit := int64(1)
	for range places {
		unit *= 10
	}
	p.DepositPercent = int(pct)
	p.DepositAmount = big.NewRat(amount, unit).FloatString(places)
	p.BalanceAmount = big.NewRat(total-amount, unit).FloatString(places)
	return amount
}

// MatchesDepositPolicy compares the agreed rate, even when no payment split
// was possible. Older quotes erased that rate. For those, an unchanged
// location revision proves the configured rate has not changed.
func (p BusinessPurchase) MatchesDepositPolicy(current BusinessPurchase) bool {
	if p.unsplitPercent > 0 {
		return p.unsplitPercent == current.DepositPercent
	}
	if p.DepositPercent == current.DepositPercent {
		return true
	}
	return p.DepositPercent == 0 && p.DepositAmount == "" && p.BalanceAmount == "" &&
		!p.DepositReceived && p.Revision != "" && p.Revision == current.Revision
}
