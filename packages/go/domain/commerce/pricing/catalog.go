package pricing

import (
	"fmt"
	"math"
	"math/big"
	"regexp"
	"strconv"
	"strings"
)

// Rate is market currency units per shop unit, as a decimal string.
type CatalogMarket struct {
	Currency, Rate, Rounding string
	Decimals                 int
}

// CatalogCandidate contains the resolved membership (including variant exclusions)
// and price record of one concrete item in a directly assigned catalog.
type CatalogCandidate struct {
	ID                            string
	Included                      bool
	Location                      bool // peer location assignments precede the market lineage
	Source                        CatalogMarket
	CompareAtPrice                string
	FixedPrice, AdjustmentPercent string // empty: no fixed price, zero adjustment respectively
	Tiers                         []CatalogTier
}

type CatalogTier struct {
	MinimumQuantity int64  `json:"minimum_quantity"`
	Price           string `json:"price"` // decimal in the catalog's immutable currency and precision
}

type CatalogQuantity struct {
	ConcreteID, Quantity int64             // variation ID when present, otherwise simple product ID
	Gift                 bool              // trusted promotion outcome, not a shopper-supplied flag
	ChoiceKeys           map[string]string // shopper's field -> choice keys; never monetary input
}

// CatalogPaidQuantities groups the lines of one cart once, ignoring customization
// differences but never combining sibling variants or counting gifts.
func CatalogPaidQuantities(lines []CatalogQuantity) (map[int64]int64, error) {
	out := make(map[int64]int64)
	for _, line := range lines {
		if line.ConcreteID < 1 || line.Quantity < 1 {
			return nil, fmt.Errorf("invalid catalog line identity or quantity")
		}
		if line.Gift {
			continue
		}
		if math.MaxInt64-out[line.ConcreteID] < line.Quantity {
			return nil, fmt.Errorf("paid quantity overflow")
		}
		out[line.ConcreteID] += line.Quantity
	}
	return out, nil
}

type CatalogOfferInput struct {
	Market       CatalogMarket
	ShopPrice    string             // current native selling price before FX and catalog adjustment
	Catalogs     []CatalogCandidate // nearest first; non-nil empty means known unrestricted, nil means unresolved
	PaidQuantity int64              // from CatalogPaidQuantities for this concrete ID; zero for a product-page offer
	Gift         bool               // true only for a line granted by the promotion engine
	Selections   []SelectedOption   // current server-resolved selections; ShopPrice excludes their surcharges
}

// CatalogOffer gives the selling amount in destination minor units on the input
// tax basis, before coupons and tax calculation. Visible is catalog membership,
// not a stock or publication decision.
type CatalogOffer struct {
	Visible   bool
	CatalogID string
	UnitMinor int64
}

var (
	catalogAmount     = regexp.MustCompile(`^[0-9]{1,12}(\.[0-9]{1,18})?$`)
	catalogRate       = regexp.MustCompile(`^[0-9]{1,9}(\.[0-9]{1,10})?$`)
	catalogAdjustment = regexp.MustCompile(`^-?[0-9]{1,3}(\.[0-9]{1,18})?$`)
)

func catalogDecimal(value string, pattern *regexp.Regexp) (*big.Rat, error) {
	if !pattern.MatchString(value) {
		return nil, fmt.Errorf("invalid catalog decimal %q", value)
	}
	r, _ := new(big.Rat).SetString(value)
	return r, nil
}

// ResolveCatalogOffer prices one published simple product or concrete variation.
// The caller must resolve the stack for the same store, source and market,
// without appending Store default to a restricted stack. A failed read is not
// an empty stack. The lowest location base price wins before quantity breaks;
// otherwise the nearest including market supplies the price policy.
func ResolveCatalogOffer(in CatalogOfferInput) (CatalogOffer, error) {
	if in.Catalogs == nil {
		return CatalogOffer{}, fmt.Errorf("catalog stack not resolved")
	}
	first := 0
	for first < len(in.Catalogs) && !in.Catalogs[first].Included {
		first++
	}
	if first > 0 && first == len(in.Catalogs) {
		return CatalogOffer{}, nil
	}
	out := CatalogOffer{Visible: true}
	if in.PaidQuantity < 0 {
		return CatalogOffer{}, fmt.Errorf("negative paid quantity")
	}
	if in.Market.Currency == "" || in.Market.Decimals < 0 || in.Market.Decimals > 4 {
		return CatalogOffer{}, fmt.Errorf("invalid destination market")
	}
	switch in.Market.Rounding {
	case "none", "whole":
	case "x99":
		if in.Market.Decimals < 2 {
			return CatalogOffer{}, fmt.Errorf("x99 requires at least two decimals")
		}
	default:
		return CatalogOffer{}, fmt.Errorf("invalid destination rounding")
	}
	rate, err := catalogDecimal(in.Market.Rate, catalogRate)
	if err != nil || rate.Sign() <= 0 {
		return CatalogOffer{}, fmt.Errorf("invalid destination rate")
	}
	var selected *CatalogCandidate
	if first < len(in.Catalogs) {
		selected = &in.Catalogs[first]
	}
	surcharge := new(big.Rat)
	for _, selection := range in.Selections {
		if in.Gift {
			return CatalogOffer{}, ErrOptionSelection
		}
		price, err := catalogDecimal(selection.ShopSurcharge, catalogAmount)
		if err != nil {
			return CatalogOffer{}, err
		}
		surcharge.Add(surcharge, price)
	}
	surcharge.Mul(surcharge, rate)
	// Resolve peers before customizations, gifts and tiers. Equal destination
	// amounts retain the first (oldest) assignment's complete price policy.
	if selected != nil && selected.Location {
		var lowest int64
		for i := first; i < len(in.Catalogs) && in.Catalogs[i].Location; i++ {
			c := &in.Catalogs[i]
			if !c.Included {
				continue
			}
			unit, err := in.baseMinor(c, rate, new(big.Rat))
			if err != nil {
				return CatalogOffer{}, err
			}
			if i == first || unit < lowest {
				selected, lowest = c, unit
			}
		}
		out.UnitMinor = lowest
	}
	if selected == nil || !selected.Location || surcharge.Sign() != 0 {
		out.UnitMinor, err = in.baseMinor(selected, rate, surcharge)
		if err != nil {
			return CatalogOffer{}, err
		}
	}
	if selected != nil {
		out.CatalogID = selected.ID
	}
	if in.Gift {
		out.UnitMinor = 0
	} else if selected != nil && len(selected.Tiers) > 0 {
		price, err := selected.reachedTier(in.PaidQuantity)
		if err != nil {
			return CatalogOffer{}, err
		}
		if price != "" {
			tier, err := selected.explicitMinor(price, in.Market, rate, surcharge)
			if err != nil {
				return CatalogOffer{}, err
			}
			out.UnitMinor = min(out.UnitMinor, tier)
		}
	}
	return out, nil
}

func (in CatalogOfferInput) baseMinor(selected *CatalogCandidate, rate, surcharge *big.Rat) (int64, error) {
	if selected != nil {
		if selected.ID == "" {
			return 0, fmt.Errorf("missing catalog identity")
		}
		if selected.FixedPrice != "" {
			return selected.explicitMinor(selected.FixedPrice, in.Market, rate, surcharge)
		}
	}
	amount, err := catalogDecimal(in.ShopPrice, catalogAmount)
	if err != nil {
		return 0, err
	}
	amount.Mul(amount, rate)
	if selected != nil && selected.AdjustmentPercent != "" {
		adj, err := catalogDecimal(selected.AdjustmentPercent, catalogAdjustment)
		if err != nil || adj.Cmp(big.NewRat(-50, 1)) < 0 || adj.Cmp(big.NewRat(100, 1)) > 0 {
			return 0, fmt.Errorf("invalid catalog adjustment")
		}
		adj.Add(adj, big.NewRat(100, 1))
		amount.Mul(amount, adj.Quo(adj, big.NewRat(100, 1)))
	}
	return catalogMinor(amount.Add(amount, surcharge), in.Market)
}

func (c CatalogCandidate) reachedTier(quantity int64) (string, error) {
	if len(c.Tiers) > 20 {
		return "", fmt.Errorf("more than 20 catalog tiers")
	}
	var previousPrice *big.Rat
	previousQuantity := int64(1)
	var reached string
	for _, tier := range c.Tiers {
		price, err := catalogExplicit(tier.Price, c.Source.Decimals)
		if err != nil {
			return "", err
		}
		if tier.MinimumQuantity <= previousQuantity || tier.MinimumQuantity > 999 || previousPrice != nil && price.Cmp(previousPrice) > 0 {
			return "", fmt.Errorf("invalid catalog quantity ladder")
		}
		if tier.MinimumQuantity <= quantity {
			reached = tier.Price
		}
		previousPrice, previousQuantity = price, tier.MinimumQuantity
	}
	return reached, nil
}

func (c CatalogCandidate) explicitMinor(price string, dest CatalogMarket, destRate, surcharge *big.Rat) (int64, error) {
	amount, err := catalogExplicit(price, c.Source.Decimals)
	if err != nil {
		return 0, err
	}
	if c.Source.Currency == "" {
		return 0, fmt.Errorf("missing catalog currency")
	}
	if c.Source.Currency == dest.Currency {
		dest.Rounding = "none" // explicit nominal price; only adapt precision
	} else {
		sourceRate, err := catalogDecimal(c.Source.Rate, catalogRate)
		if err != nil || sourceRate.Sign() <= 0 {
			return 0, fmt.Errorf("invalid catalog source rate")
		}
		amount.Quo(amount, sourceRate).Mul(amount, destRate)
	}
	return catalogMinor(amount.Add(amount, surcharge), dest)
}

func catalogMinor(amount *big.Rat, dest CatalogMarket) (int64, error) {
	if amount.Sign() > 0 && dest.Rounding != "none" {
		whole := new(big.Int).Quo(amount.Num(), amount.Denom())
		ending := new(big.Rat).SetInt(whole)
		if dest.Rounding == "x99" {
			ending.Add(ending, big.NewRat(99, 100))
		}
		if ending.Cmp(amount) < 0 {
			ending.Add(ending, big.NewRat(1, 1))
		}
		amount = ending
	}
	scale := [...]int64{1, 10, 100, 1000, 10000}[dest.Decimals]
	n, err := strconv.ParseInt(amount.Mul(amount, big.NewRat(scale, 1)).FloatString(0), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("catalog offer exceeds minor-unit range")
	}
	return n, nil
}

func catalogExplicit(price string, decimals int) (*big.Rat, error) {
	_, fraction, _ := strings.Cut(price, ".")
	if decimals < 0 || decimals > 4 || len(fraction) > decimals {
		return nil, fmt.Errorf("invalid catalog price precision")
	}
	return catalogDecimal(price, catalogAmount)
}
