package pricing

import (
	"cmp"
	"errors"
	"slices"
	"strings"
	"time"
)

var ErrPromotionFacts = errors.New("promotion inputs unavailable")
var ErrShippingPrice = errors.New("eligible shipping promotion needs the selected delivery charge")

const maxPromotionMinor int64 = 1_000_000_000 // same bound as the native cart

// All amounts and thresholds are already on the current market basis. Percent
// amounts use 1/10000 of one percent (12.5% = 125000). DisplaySubtotal is the
// pre-discount display-tax-basis subtotal, not necessarily the debit basis.
type PromotionLine struct {
	Key                                                    string
	Product, Variant, Quantity, UnitMinor, DisplaySubtotal int64
	Gift                                                   bool
	Collections                                            []int64 // nil = membership unknown
	OnSale                                                 *bool
}

type PromotionCart struct {
	Precision           int
	Currency            string
	MarketPath, Codes   []string // IDs incl. ancestors; valid server-bound session inputs
	IssuedAt            time.Time
	Lines               []PromotionLine
	FirstOrder          *bool // resolved again at checkout using final customer ID/email
	TentativeFirstOrder bool  // the anonymous cart may qualify now, but cannot promise a future step
	ShippingMinor       *int64
	Sequential          bool
	DisplayUnknown      bool                         // native debit basis could differ from the cart display basis
	Gifts               map[int64]PromotionGiftStock // server-resolved uncustomized offers
	IssuedGifts         map[int64]int64              // when replaying a session: concrete ID actually issued by rule ID
	DeclinedGifts       map[int64]bool               // applied codes explicitly re-entered by buyer are removed by session owner
}

type PromotionGiftStock struct{ UnitMinor, Available int64 }

type PromotionStep struct {
	Minimum int64 `json:"minimum"`
	Amount  int64 `json:"amount"`
}

type PromotionRule struct {
	PromotionCandidate
	Title, Code, Kind, Basis                                     string
	Amount, MinimumQuantity, MinimumSubtotal, MaximumSubtotal    int64
	Steps                                                        []PromotionStep
	Repeat, FirstOrder, ExcludeSale                              bool
	Markets                                                      []string
	Products, ExcludedProducts, Collections, ExcludedCollections []int64
	StartsAt, EndsAt                                             *time.Time
	BuyGet                                                       *PromotionBuyGet
	GiftProduct, GiftQuantity                                    int64
	restricted                                                   bool
}

// PromotionOffer is a single rule's realizable candidate before combining
// with other rules. OrderMinor has not yet been spread across eligible lines.
type PromotionOffer struct {
	PromotionCandidate
	LineMinor                            []int64
	OrderMinor                           int64
	ShippingMinor                        int64
	GiftProduct, GiftQuantity, GiftMinor int64
	scope                                []bool // which line balances may absorb an order reduction
	additive                             bool   // BXGY units do not compete for best single product discount
}

type PromotionQuote struct {
	Applied       []PromotionOffer // per-rule debit on each line in original cart order
	Progress      []PromotionProgress
	DeclinedGifts []int64 // retain only while still eligible
}

func intersects[T comparable](a, b []T) bool {
	for _, v := range a {
		if slices.Contains(b, v) {
			return true
		}
	}
	return false
}

func slicesContainsProduct(ids []int64, l PromotionLine) bool {
	return slices.Contains(ids, l.Product) || l.Variant != 0 && slices.Contains(ids, l.Variant)
}

func (r PromotionRule) includes(l PromotionLine) (bool, error) {
	if l.Gift {
		return false, nil
	}
	if (len(r.Collections)+len(r.ExcludedCollections) > 0 && l.Collections == nil) || (r.ExcludeSale && l.OnSale == nil) {
		return false, ErrPromotionFacts
	}
	return (len(r.Products) == 0 || slices.Contains(r.Products, l.Product) || l.Variant != 0 && slices.Contains(r.Products, l.Variant)) && !slices.Contains(r.ExcludedProducts, l.Product) && (l.Variant == 0 || !slices.Contains(r.ExcludedProducts, l.Variant)) && (len(r.Collections) == 0 || intersects(r.Collections, l.Collections)) && !intersects(r.ExcludedCollections, l.Collections) && (!r.ExcludeSale || !*l.OnSale), nil
}

func (c PromotionCart) balances() ([]int64, error) {
	if !promotionCurrency.MatchString(c.Currency) || c.IssuedAt.IsZero() || len(c.Lines) > 1000 {
		return nil, ErrPromotionFacts
	}
	left := make([]int64, len(c.Lines))
	var total, display int64
	for i, l := range c.Lines {
		if l.Product <= 0 || l.Variant < 0 || l.Quantity <= 0 || l.Quantity > 1_000_000 || l.UnitMinor < 0 || l.UnitMinor > (maxPromotionMinor-total)/l.Quantity || l.DisplaySubtotal < 0 || l.DisplaySubtotal > maxPromotionMinor-display {
			return nil, ErrPromotionFacts
		}
		if !l.Gift {
			left[i] = l.UnitMinor * l.Quantity
		}
		total += left[i]
		display += l.DisplaySubtotal
	}
	return left, nil
}

// ruleTerms computes both the reached value and the next possible step. A
// hint is only a possibility here; the cart-wide settlement decides whether
// it can be disclosed. No unentered code participates, including in hints.
func (r PromotionRule) ruleTerms(c PromotionCart, balance []int64) (PromotionOffer, *PromotionProgress, error) {
	o := PromotionOffer{PromotionCandidate: r.PromotionCandidate, LineMinor: make([]int64, len(c.Lines))}
	if c.DisplayUnknown && (r.MinimumSubtotal > 0 || r.MaximumSubtotal > 0 || r.Basis == "subtotal") {
		return o, nil, ErrPromotionFacts
	}
	o.BenefitMinor = 0
	o.Eligible = true
	var quantity, subtotal, cartDisplay, room int64
	eligible := make([]bool, len(c.Lines))
	for i, l := range c.Lines {
		if !l.Gift {
			// A fixed-cart coupon's collection exclusion applies to the
			// whole cart. Gift campaigns only exclude the matching line.
			if (r.Kind == "fixed_cart" || r.Kind == "free_shipping") && intersects(r.ExcludedCollections, l.Collections) {
				return o, nil, nil
			}
			cartDisplay += l.DisplaySubtotal
		}
		ok, err := r.includes(l)
		if err != nil {
			return o, nil, err
		}
		if ok {
			eligible[i] = true
			quantity += l.Quantity
			subtotal += l.DisplaySubtotal
			room += balance[i]
		}
	}
	if quantity == 0 || quantity < r.MinimumQuantity || cartDisplay < r.MinimumSubtotal || r.MaximumSubtotal > 0 && cartDisplay > r.MaximumSubtotal {
		return o, nil, nil
	}

	amount := r.Amount
	var hint *PromotionProgress
	if len(r.Steps) > 0 {
		m := quantity
		if r.Basis == "subtotal" {
			m = subtotal
		} else if r.Basis != "quantity" {
			return o, nil, ErrPromotionFacts
		}
		amount = 0
		kind := "tier"
		var next PromotionStep
		if r.Repeat {
			s := r.Steps[0]
			if len(r.Steps) != 1 || r.Kind != "fixed_cart" || s.Minimum <= 0 || s.Amount <= 0 || s.Amount > maxPromotionMinor {
				return o, nil, ErrPromotionFacts
			}
			multiple := m / s.Minimum
			amount = min(maxPromotionMinor, multiple*s.Amount)
			next = PromotionStep{(multiple + 1) * s.Minimum, min(maxPromotionMinor, amount+s.Amount)}
			kind = "repeat"
		} else {
			for _, s := range r.Steps {
				if m < s.Minimum {
					next = s
					break
				}
				amount = s.Amount
			}
		}
		// A future unit need not cost the same as an existing one. Promise a
		// fixed benefit only when today's eligible balance alone covers it.
		if next.Minimum > m && next.Amount > amount && next.Amount <= room && r.MaximumSubtotal == 0 && r.Kind == "fixed_cart" && r.Method == "automatic" && !(r.FirstOrder && c.TentativeFirstOrder) {
			hint = &PromotionProgress{Title: r.Title, Kind: kind, Basis: r.Basis, Remaining: next.Minimum - m, BenefitMinor: next.Amount}
		}
	}
	if amount < 0 || amount > maxPromotionMinor {
		return o, nil, ErrPromotionFacts
	}
	switch r.Kind {
	case "buy_x_get_y":
		o.Class = "product"
		o.additive = true
		cuts, err := r.buyGetCuts(c, balance, eligible)
		if err != nil {
			return o, nil, err
		}
		o.LineMinor = cuts
	case "free_gift":
		o.Class = "product"
		if c.IssuedGifts != nil {
			if c.DeclinedGifts[r.ID] {
				return o, nil, nil
			}
			if c.IssuedGifts[r.ID] != r.GiftProduct {
				return o, nil, ErrPromotionFacts
			}
		}
		stock, ok := c.Gifts[r.GiftProduct]
		if !ok || stock.UnitMinor < 0 || stock.UnitMinor > maxPromotionMinor || stock.Available < 0 || r.GiftQuantity < 1 || r.GiftQuantity > 100 {
			return o, nil, ErrPromotionFacts
		}
		if stock.Available >= r.GiftQuantity {
			o.GiftProduct = r.GiftProduct
			o.GiftQuantity = r.GiftQuantity
			o.GiftMinor = stock.UnitMinor * r.GiftQuantity
		}
	case "fixed_cart":
		o.Class = "order"
		o.OrderMinor = min(amount, room)
		o.scope = eligible
	case "fixed_product", "percent":
		o.Class = "product"
		if r.Kind == "percent" && len(r.Products)+len(r.Collections)+len(r.ExcludedProducts)+len(r.ExcludedCollections) == 0 && !r.ExcludeSale {
			o.Class = "order"
		}
		bases := make([]int64, len(balance))
		for i, l := range c.Lines {
			if !eligible[i] {
				continue
			}
			if r.Kind == "fixed_product" {
				o.LineMinor[i] = min(balance[i], l.Quantity*amount)
			} else {
				bases[i] = balance[i]
			}
		}
		if r.Kind == "percent" {
			if amount > micro {
				return o, nil, ErrPromotionFacts
			}
			target, _ := scaled(discountSum(bases), amount, micro)
			o.LineMinor = allocate(target, bases)
		}
	case "free_shipping":
		o.Class = "shipping"
		if c.ShippingMinor == nil {
			return o, nil, ErrShippingPrice
		}
		if *c.ShippingMinor < 0 || *c.ShippingMinor > maxPromotionMinor {
			return o, nil, ErrPromotionFacts
		}
		o.ShippingMinor = *c.ShippingMinor
	default:
		return o, nil, ErrPromotionFacts
	}
	o.BenefitMinor = o.OrderMinor + o.ShippingMinor + o.GiftMinor
	for _, n := range o.LineMinor {
		o.BenefitMinor += n
	}
	return o, hint, nil
}

func (r PromotionRule) active(c PromotionCart) (bool, error) {
	if r.Method == "code" && !slices.ContainsFunc(c.Codes, func(code string) bool { return strings.EqualFold(code, r.Code) }) {
		return false, nil
	}
	if r.StartsAt != nil && c.IssuedAt.Unix() < r.StartsAt.Unix() || r.EndsAt != nil && c.IssuedAt.Unix() > r.EndsAt.Unix() {
		return false, nil
	}
	if len(r.Markets) > 0 {
		if len(c.MarketPath) == 0 {
			return false, ErrPromotionFacts
		}
		if !intersects(r.Markets, c.MarketPath) {
			return false, nil
		}
	}
	if r.FirstOrder {
		if c.FirstOrder == nil {
			return false, ErrPromotionFacts
		}
		if !*c.FirstOrder {
			return false, nil
		}
	}
	if r.Currency != c.Currency || r.restricted {
		return false, ErrPromotionFacts
	}
	return true, nil
}

// QuotePromotions is pure. Inputs must belong to this exact observation. An
// explicit empty slice is known-empty, nil unknown.
func QuotePromotions(c PromotionCart, rules []PromotionRule) (PromotionQuote, error) {
	if rules == nil {
		return PromotionQuote{}, ErrPromotionFacts
	}
	left, err := c.balances()
	if err != nil {
		return PromotionQuote{}, err
	}
	var offers []PromotionOffer
	active := make(map[int64]PromotionRule)
	var hints []promotionHint
	out := PromotionQuote{Progress: []PromotionProgress{}}
	for _, r := range rules {
		ok, err := r.active(c)
		if err != nil {
			return PromotionQuote{}, err
		}
		if !ok {
			continue
		}
		if _, dup := active[r.ID]; dup {
			return PromotionQuote{}, ErrPromotionFacts
		}
		active[r.ID] = r
		o, h, err := r.ruleTerms(c, left)
		if err != nil {
			return PromotionQuote{}, err
		}
		if h != nil {
			var room int64
			for i, ok := range o.scope {
				if ok {
					room += left[i]
				}
			}
			hints = append(hints, promotionHint{r.ID, r.Priority, room, *h})
		}
		if o.GiftQuantity > 0 && c.DeclinedGifts[r.ID] {
			out.DeclinedGifts = append(out.DeclinedGifts, r.ID)
			continue
		}
		if o.BenefitMinor > 0 {
			offers = append(offers, o)
		}
	}
	byID := make(map[int64]PromotionOffer, len(offers))
	candidates := make([]PromotionCandidate, 0, len(offers))
	for _, o := range offers {
		if len(o.LineMinor) != len(left) {
			return PromotionQuote{}, ErrPromotionFacts
		}
		byID[o.ID] = o
		candidates = append(candidates, o.PromotionCandidate)
	}
	codeOrder := func(id int64) int {
		return slices.IndexFunc(c.Codes, func(code string) bool { return strings.EqualFold(code, active[id].Code) })
	}
	slices.SortStableFunc(candidates, func(a, b PromotionCandidate) int {
		if a.Method == "code" && b.Method == "code" {
			return cmp.Compare(codeOrder(a.ID), codeOrder(b.ID))
		}
		if a.Method == "code" {
			return -1
		}
		if b.Method == "code" {
			return 1
		}
		return 0
	})
	ids, err := SelectPromotions(c.Currency, candidates)
	if err != nil {
		return PromotionQuote{}, ErrPromotionFacts
	}
	out.Progress = redeemableHints(hints, active)
	winners := make([]int64, len(left))
	best := make([]int64, len(left))
	for _, id := range ids {
		o := byID[id]
		if o.Class != "product" || o.additive {
			continue
		}
		for i, n := range o.LineMinor {
			if n > best[i] || n == best[i] && id < winners[i] {
				best[i] = n
				winners[i] = id
			}
		}
	}
	// Product savings precede order reductions, irrespective of the order
	// used above for combination priority. Ties preserve the selection order.
	slices.SortStableFunc(ids, func(a, b int64) int { return cmp.Compare(classOrder(byID[a].Class), classOrder(byID[b].Class)) })
	var shippingUsed bool
	granted := make(map[int64]int64)
	for _, id := range ids {
		o := byID[id]
		if r, ok := active[id]; ok && ((r.Kind == "percent" || r.Kind == "fixed_cart") && o.Class == "order" || r.Kind == "buy_x_get_y") {
			o, _, err = r.ruleTerms(c, left)
			if err != nil {
				return PromotionQuote{}, err
			}
		}
		o.LineMinor = slices.Clone(o.LineMinor)
		o.BenefitMinor = 0
		for i, n := range o.LineMinor {
			if o.Class == "product" && !o.additive && winners[i] != id {
				n = 0
			}
			n = min(left[i], n)
			left[i] -= n
			o.LineMinor[i] = n
			o.BenefitMinor += n
		}
		if o.OrderMinor > 0 {
			alloc := slices.Clone(left)
			for i := range alloc {
				if o.scope != nil && !o.scope[i] {
					alloc[i] = 0
				}
			}
			for i, n := range allocate(o.OrderMinor, alloc) {
				left[i] -= n
				o.LineMinor[i] += n
				o.BenefitMinor += n
			}
			o.OrderMinor = 0
		}
		if shippingUsed {
			o.ShippingMinor = 0
		}
		shippingUsed = shippingUsed || o.ShippingMinor > 0
		if o.GiftQuantity > 0 {
			granted[o.GiftProduct] += o.GiftQuantity
			if granted[o.GiftProduct] > c.Gifts[o.GiftProduct].Available {
				return PromotionQuote{}, ErrPromotionFacts
			}
		}
		o.BenefitMinor += o.ShippingMinor + o.GiftMinor
		if o.BenefitMinor > 0 {
			out.Applied = append(out.Applied, o)
		}
	}
	return out, nil
}

func classOrder(class string) int {
	switch class {
	case "product":
		return 0
	case "order":
		return 1
	default:
		return 2
	}
}
