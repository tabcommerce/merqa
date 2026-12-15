package discounts

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"tabcommerce.io/domain/commerce/catalogstock"

	"tabcommerce.io/domain/commerce/pricing"
	"tabcommerce.io/domain/commerce/pricing/expr"
)

type SimulationLine struct {
	BaseMinor   int64    `json:"base_minor" minimum:"0"`
	Quantity    int64    `json:"quantity" minimum:"1" maximum:"1000000"`
	Variant     int64    `json:"variant,omitempty" minimum:"0"`
	VariantID   int64    `json:"variant_id,omitempty" minimum:"0" doc:"Selected catalog variant. The variant field accepts the same ID."`
	ProductID   int64    `json:"product_id,omitempty" minimum:"0" doc:"Selected product, including simple products without a variant."`
	ProductTags []string `json:"product_tags,omitempty" maxItems:"200"`
	Vendor      string   `json:"vendor,omitempty"`
}
type SimulationGift struct {
	Variant   int64  `json:"variant" minimum:"1"`
	UnitMinor *int64 `json:"unit_minor,omitempty" minimum:"0" doc:"Override the market unit price in cart minor units, including zero."`
	Available *int64 `json:"available,omitempty" minimum:"0" doc:"Override the sellable surplus for this variant, including zero."`
}

type SimulationActionFacts struct {
	Zone   string           `json:"zone,omitempty"`
	Method string           `json:"method,omitempty"`
	Gifts  []SimulationGift `json:"gifts,omitempty" maxItems:"200" doc:"Optional hypothetical gift facts. Omitted values come from the selected market and inventory after holds and paid units."`
}

type SimulationAddress struct {
	Country  string `json:"country,omitempty" maxLength:"2"`
	State    string `json:"state,omitempty" maxLength:"200"`
	City     string `json:"city,omitempty" maxLength:"200"`
	Postcode string `json:"postcode,omitempty" maxLength:"100"`
}

func (a *SimulationAddress) taxAddress() pricing.TaxAddress {
	if a == nil {
		return pricing.TaxAddress{}
	}
	return pricing.TaxAddress{Country: strings.ToUpper(strings.TrimSpace(a.Country)), State: strings.ToUpper(strings.TrimSpace(a.State)), City: strings.TrimSpace(a.City), Postcode: strings.TrimSpace(a.Postcode)}
}

type SimulationCustomer struct {
	LoggedIn        bool  `json:"logged_in"`
	OrderCount      int64 `json:"order_count" minimum:"0"`
	TotalSpentMinor int64 `json:"total_spent_minor" minimum:"0"`
}
type SimulationCart struct {
	Customer        *SimulationCustomer   `json:"customer,omitempty" doc:"Explicit customer history for eligibility. Defaults to an anonymous customer with no order history."`
	At              *time.Time            `json:"at,omitempty" doc:"Quote time for eligibility expressions. Defaults to the current time."`
	ShippingAddress *SimulationAddress    `json:"shipping_address,omitempty" doc:"Delivery and shipping-tax destination. The zone supplies a missing country. Otherwise defaults to billing_address."`
	BillingAddress  *SimulationAddress    `json:"billing_address,omitempty" doc:"Billing destination for stores that tax by billing address."`
	ActionFacts     SimulationActionFacts `json:"action_facts,omitempty"`
	Currency        string                `json:"currency" pattern:"^[A-Z]{3}$"`
	CustomerTags    []string              `json:"customer_tags,omitempty" maxItems:"50"`
	Lines           []SimulationLine      `json:"lines" maxItems:"500"`
	ShippingMinor   *int64                `json:"shipping_minor,omitempty" minimum:"0" doc:"Override the tax-inclusive delivery charge, including zero. Omit to reprice the selected market delivery option for each candidate."`
}
type SimulationRule struct {
	Expression     *string            `json:"expression,omitempty" maxLength:"4096"`
	ID             int64              `json:"id" minimum:"1"`
	Revision       int32              `json:"revision" minimum:"1"`
	Method         string             `json:"method" enum:"automatic,code"`
	Currency       *string            `json:"currency,omitempty" pattern:"^[A-Z]{3}$" doc:"Restrict this rule to carts in this currency. Omit for all currencies."`
	Priority       int32              `json:"priority,omitempty"`
	ExclusiveGroup string             `json:"exclusive_group,omitempty"`
	Combinable     bool               `json:"combinable"`
	CapMinor       int64              `json:"cap_minor,omitempty" minimum:"0"`
	Definition     pricing.Definition `json:"definition"`
}
type SimulationAllocation struct {
	RuleID        int64   `json:"rule_id"`
	Revision      int32   `json:"revision"`
	LineMinor     []int64 `json:"line_minor"`
	ShippingMinor int64   `json:"shipping_minor"`
}

type SimulationOutcome struct {
	RuleID           int64  `json:"rule_id"`
	Applied          bool   `json:"applied"`
	Reason           string `json:"reason" enum:"applied,applied_with_shortfall,gift_unavailable,no_qualifying_benefit,exclusive_group,non_combinable,qualifying_units_occupied,not_selected"`
	AffectedQuantity int64  `json:"affected_quantity" doc:"Occupied paid units, or paid units on debited lines for non-occupying actions, plus granted gifts. Shipping alone counts zero units."`
}

type SimulationQuotedGift struct {
	Variant   int64 `json:"variant"`
	UnitMinor int64 `json:"unit_minor"`
	Available int64 `json:"available" doc:"Sellable surplus before applying gift rules."`
	OwnerID   int64 `json:"owner_id,omitempty" doc:"Inventory owner used by the quote. Variants with the same owner draw on one surplus. Absent for untracked or synthetic gifts."`
}

type SimulationSnapshotFacts struct {
	Zone   string                 `json:"zone,omitempty"`
	Method string                 `json:"method,omitempty"`
	Gifts  []SimulationQuotedGift `json:"gifts,omitempty" doc:"Effective price, surplus and shared inventory owner for each referenced gift variant."`
}

// An expanded snapshot may exceed the input limit of 500 lines when gifts are granted.
type SimulationSnapshot struct {
	MarketID      string                  `json:"market_id,omitempty" doc:"Resolved catalog market. Omitted for stores without configured markets."`
	ActionFacts   SimulationSnapshotFacts `json:"action_facts,omitempty"`
	Currency      string                  `json:"currency"`
	CustomerTags  []string                `json:"customer_tags,omitempty"`
	Lines         []SimulationLine        `json:"lines"`
	ShippingMinor int64                   `json:"shipping_minor,omitempty"`
}

type SimulationQuote struct {
	Cart        SimulationSnapshot     `json:"cart" doc:"Winning snapshot, including appended gift lines."`
	Allocations []SimulationAllocation `json:"allocations"`
	GiftLines   map[int64]int          `json:"gift_lines" doc:"Gift line index by rule ID; indices start at zero."`
	Occupied    map[int64][]int64      `json:"occupied" doc:"Occupied quantities by rule ID in paid line order."`
	Shortfalls  map[int64]int64        `json:"shortfalls" doc:"Unfilled gift quantity by rule ID."`
	Outcomes    []SimulationOutcome    `json:"outcomes" doc:"One entry per submitted rule, in input order."`
	TotalMinor  int64                  `json:"total_minor" doc:"Allocated discount on merchandise, gifts and shipping in minor units."`
}

// Simulate prices the submitted candidates against one read-only checkout snapshot.
func (s *Service) Simulate(ctx context.Context, marketID string, in SimulationCart, candidates []SimulationRule) (SimulationQuote, error) {
	cart := pricing.DiscountSnapshot{
		Currency: in.Currency, CustomerTags: in.CustomerTags,
		ActionFacts: pricing.ActionFacts{
			Zone: in.ActionFacts.Zone, Method: in.ActionFacts.Method,
			Gifts: make(map[int64]pricing.PromotionGiftStock, len(in.ActionFacts.Gifts)),
		},
	}
	cart.At = time.Now().UTC()
	if in.At != nil {
		cart.At = *in.At
	}
	cart.Customer = &expr.Customer{Tags: append([]string{}, in.CustomerTags...)}
	if in.Customer != nil {
		cart.Customer.LoggedIn = in.Customer.LoggedIn
		cart.Customer.OrderCount = in.Customer.OrderCount
		cart.Customer.TotalSpentMinor = in.Customer.TotalSpentMinor
	}
	for _, line := range in.Lines {
		variant := line.Variant
		if line.VariantID != 0 {
			if variant != 0 && variant != line.VariantID {
				return SimulationQuote{}, errors.New("variant and variant_id identify different variants")
			}
			variant = line.VariantID
		}
		cart.Lines = append(cart.Lines, pricing.DiscountLine{Variant: variant, ProductID: line.ProductID, Vendor: line.Vendor, ProductTags: line.ProductTags, Quantity: line.Quantity, BaseMinor: line.BaseMinor})
	}
	rules := make([]pricing.DiscountRule, 0, len(candidates))
	outcomes := make([]SimulationOutcome, len(candidates))
	inputIndex := make(map[int64]int, len(candidates))
	for i, r := range candidates {
		raw, err := json.Marshal(r.Definition)
		if err != nil {
			return SimulationQuote{}, err
		}
		definition, err := pricing.CompileDefinition(raw)
		if err != nil {
			var detail *pricing.DefinitionFieldError
			if errors.As(err, &detail) {
				return SimulationQuote{}, &pricing.DefinitionFieldError{Pointer: "/rules/" + strconv.Itoa(i) + "/definition" + detail.Pointer}
			}
			return SimulationQuote{}, err
		}
		if _, duplicate := inputIndex[r.ID]; duplicate || r.ID < 1 || r.CapMinor < 0 {
			return SimulationQuote{}, pricing.ErrDefinition
		}
		inputIndex[r.ID] = i
		if r.Currency != nil && *r.Currency != in.Currency {
			outcomes[i] = SimulationOutcome{RuleID: r.ID, Reason: "no_qualifying_benefit"}
			continue
		}
		rules = append(rules, pricing.DiscountRule{
			Expression: r.Expression, ID: r.ID, Revision: r.Revision, Priority: r.Priority, ExclusiveGroup: r.ExclusiveGroup,
			Combinable: r.Combinable, CapMinor: r.CapMinor, Method: r.Method, Definition: definition,
		})
	}
	settlement, err := s.simulationPricing(ctx, marketID, in, &cart, rules)
	if err != nil {
		return SimulationQuote{}, err
	}
	baseline, err := settlement.settle(pricing.ActionQuote{Cart: cart})
	if err != nil {
		return SimulationQuote{}, err
	}
	cart.ShippingMinor = baseline.Total - baseline.Amounts.Total
	if baseline.Delivery != nil && baseline.Delivery.OptionID > 0 {
		cart.ActionFacts.Method = catalogstock.ShippingMethodPrefix + strconv.FormatInt(baseline.Delivery.OptionID, 10)
	} else if in.ShippingMinor == nil {
		cart.ActionFacts.Method = ""
	}
	payable := func(action pricing.ActionQuote) (int64, error) {
		result, err := settlement.settle(action)
		return result.Total, err
	}
	q, err := pricing.QuoteDiscountCartContext(ctx, cart, rules, payable)
	if err != nil {
		return SimulationQuote{}, err
	}
	result := SimulationQuote{
		Cart: SimulationSnapshot{
			MarketID: cart.Market, Currency: in.Currency, CustomerTags: in.CustomerTags, ShippingMinor: cart.ShippingMinor,
			ActionFacts: SimulationSnapshotFacts{Zone: cart.ActionFacts.Zone, Method: cart.ActionFacts.Method, Gifts: settlement.quoted},
		},
		Allocations: make([]SimulationAllocation, 0, len(q.Allocations)),
		GiftLines:   q.GiftLines, Occupied: q.Occupied, Shortfalls: q.Shortfalls,
		Outcomes: outcomes,
	}
	result.Cart.Lines = make([]SimulationLine, len(q.Cart.Lines))
	for i, l := range q.Cart.Lines {
		if i >= len(cart.Lines) {
			if row, ok := settlement.products[l.Variant]; ok {
				l.ProductID, l.ProductTags, l.Vendor = row.ProductID, row.ProductTags, row.Vendor
			}
		}
		result.Cart.Lines[i] = SimulationLine{Quantity: l.Quantity, BaseMinor: l.BaseMinor, Variant: l.Variant, VariantID: l.Variant, ProductID: l.ProductID, ProductTags: l.ProductTags, Vendor: l.Vendor}
	}
	applied := map[int64]pricing.DiscountAllocation{}
	for _, a := range q.Allocations {
		applied[a.RuleID] = a
		result.Allocations = append(result.Allocations, SimulationAllocation(a))
		result.TotalMinor += a.ShippingMinor
		for _, amount := range a.LineMinor {
			result.TotalMinor += amount
		}
	}
	groups := map[string]bool{}
	singleWinner := false
	for _, r := range rules {
		if _, ok := applied[r.ID]; ok {
			if r.ExclusiveGroup != "" {
				groups[r.ExclusiveGroup] = true
			}
			if !r.Combinable {
				singleWinner = true
			}
		}
	}
	available := make([]int64, len(cart.Lines))
	for i, line := range cart.Lines {
		available[i] = line.Quantity
	}
	for _, claim := range q.Occupied {
		for i, n := range claim {
			available[i] -= n
		}
	}
	for _, r := range rules {
		a, ok := applied[r.ID]
		outcome := SimulationOutcome{RuleID: r.ID, Applied: ok}
		switch {
		case ok:
			outcome.Reason = "applied"
			if q.Shortfalls[r.ID] > 0 {
				outcome.Reason = "applied_with_shortfall"
			}
			outcome.AffectedQuantity = affectedQuantity(cart, q, a)
		case q.Shortfalls[r.ID] > 0:
			outcome.Reason = "gift_unavailable"
		default:
			// Distinguish an ineligible or zero-benefit action from one displaced by the winning combination.
			solo, err := pricing.QuoteDiscountCartContext(ctx, cart, []pricing.DiscountRule{r}, payable)
			if err != nil {
				return SimulationQuote{}, err
			}
			switch {
			case solo.Shortfalls[r.ID] > 0 && len(solo.Allocations) == 0:
				outcome.Reason = "gift_unavailable"
			case len(solo.Allocations) == 0:
				outcome.Reason = "no_qualifying_benefit"
			case groups[r.ExclusiveGroup]:
				outcome.Reason = "exclusive_group"
			case !r.Combinable || singleWinner:
				outcome.Reason = "non_combinable"
			case insufficientUnits(available, solo.Occupied[r.ID]):
				outcome.Reason = "qualifying_units_occupied"
			default:
				outcome.Reason = "not_selected"
			}
		}
		result.Outcomes[inputIndex[r.ID]] = outcome
	}
	return result, nil
}

func affectedQuantity(paid pricing.DiscountSnapshot, q pricing.ActionQuote, allocation pricing.DiscountAllocation) int64 {
	var count int64
	if units, ok := q.Occupied[allocation.RuleID]; ok {
		for _, n := range units {
			count += n
		}
	} else {
		for i, line := range paid.Lines {
			if allocation.LineMinor[i] > 0 {
				count += line.Quantity
			}
		}
	}
	if i, ok := q.GiftLines[allocation.RuleID]; ok {
		count += q.Cart.Lines[i].Quantity
	}
	return count
}

func insufficientUnits(available, wanted []int64) bool {
	for i, n := range wanted {
		if n > available[i] {
			return true
		}
	}
	return false
}
