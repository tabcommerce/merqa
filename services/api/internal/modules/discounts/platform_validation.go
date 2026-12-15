package discounts

import (
	"context"
	"errors"
	"math/big"
	"regexp"
	"slices"
	"strings"

	"github.com/google/uuid"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

func collectionLists(r *DiscountRules) [3][]int64 {
	lists := [3][]int64{r.CollectionIDs, r.ExcludedCollectionIDs}
	if r.BuyXGetY != nil {
		lists[2] = r.BuyXGetY.GetCollectionIDs
	}
	return lists
}

// catalogReferences is what a rule's references name in the store's catalog: the collections that exist
// among those it names, and whether its gift can be given. A nil field was not read.
type catalogReferences = struct {
	Collections []int64 `json:"collection_ids"`
	ValidGift   *bool   `json:"valid_gift"`
}

// errReferencesUnread: a rule names a collection or a gift, and the catalog was not read for it.
var errReferencesUnread = errors.New("the discount's catalog references were not read")

// readCatalogReferences reads, from the store's own collections, products and variants, what r's
// references name. Another store's collection or product is not found.
func readCatalogReferences(ctx context.Context, q *sqlc.Queries, store uuid.UUID, r *DiscountRules) (catalogReferences, error) {
	ids := []int64{}
	for _, field := range collectionLists(r) {
		ids = append(ids, field...)
	}
	gift := int64(0)
	if r.Benefit == "free_gift" {
		gift = r.GiftProductID
	}
	row, err := q.DiscountCatalogReferences(ctx, sqlc.DiscountCatalogReferencesParams{CollectionIds: ids, GiftID: gift})
	if err != nil {
		return catalogReferences{}, err
	}
	return catalogReferences{Collections: row.CollectionIds, ValidGift: &row.ValidGift}, nil
}

func validateReferences(next, old *DiscountRules, refs catalogReferences) error {
	before := collectionLists(old)
	for i, ids := range collectionLists(next) {
		for _, id := range ids {
			if slices.Contains(before[i], id) {
				continue
			}
			if refs.Collections == nil {
				return errReferencesUnread
			}
			if !slices.Contains(refs.Collections, id) {
				return rejected("Choose existing collections.")
			}
		}
	}
	if next.Benefit == "free_gift" && next.GiftProductID > 0 {
		if refs.ValidGift == nil {
			return errReferencesUnread
		}
		if !*refs.ValidGift {
			return rejected("Choose a simple product or a specific variant and valid gift quantity.")
		}
	}
	return nil
}

var ruleDecimal = regexp.MustCompile(`^[0-9]{1,9}(\.[0-9]{1,4})?$`)

func decimal(s string) (*big.Rat, bool) {
	if !ruleDecimal.MatchString(s) {
		return nil, false
	}
	return new(big.Rat).SetString(s)
}

func validIDs(ids []int64) bool {
	seen := map[int64]bool{}
	for _, id := range ids {
		if id <= 0 || seen[id] {
			return false
		}
		seen[id] = true
	}
	return len(ids) <= 200
}

func validConditions(c *DiscountCondition, depth int, count *int) bool {
	if c == nil {
		return true
	}
	*count++
	if *count > 50 || depth > 4 {
		return false
	}
	if c.Kind == "all" || c.Kind == "any" {
		if c.Operator != "" || c.Value != "" || c.Scope != "" || len(c.ResourceIDs) > 0 || c.Children == nil || (len(*c.Children) == 0 && !(depth == 1 && c.Kind == "all")) {
			return false
		}
		for i := range *c.Children {
			if !validConditions(&(*c.Children)[i], depth+1, count) {
				return false
			}
		}
		return true
	}
	v, ok := decimal(c.Value)
	if !ok || v.Cmp(big.NewRat(999999999, 1)) > 0 || c.Kind == "quantity" && strings.Contains(c.Value, ".") {
		return false
	}
	return ok && (c.Kind == "quantity" || c.Kind == "subtotal") && c.Children == nil && slices.Contains([]string{"gte", "gt", "lte", "lt", "eq"}, c.Operator) && slices.Contains([]string{"all", "eligible", "products", "collections"}, c.Scope) && validIDs(c.ResourceIDs) && ((c.Scope == "all" || c.Scope == "eligible") == (len(c.ResourceIDs) == 0))
}

func validateRule(d *Discount) error {
	r := d.Rules
	hundred := big.NewRat(100, 1)
	if d.UsageLimit != nil && *d.UsageLimit == 0 {
		d.UsageLimit = nil
	}
	if d.UsageLimitPerUser != nil && *d.UsageLimitPerUser == 0 {
		d.UsageLimitPerUser = nil
	}
	if d.Method == "automatic" && (len(d.EmailRestrictions) > 0 || d.UsageLimitPerUser != nil) {
		return rejected("Automatic offers cannot restrict customer email or uses per customer.")
	}
	if (d.Method == "automatic" || r.Benefit == "free_gift") && d.Combinations == nil && !d.IndividualUse {
		return rejected("Automatic offers and gifts cannot combine without an explicit combination policy.")
	}
	if d.Combinations != nil {
		d.IndividualUse = len(*d.Combinations) == 0
		for _, c := range *d.Combinations {
			if !slices.Contains([]string{"product", "order", "shipping"}, c) {
				return rejected("Unknown combination class.")
			}
		}
	}
	for _, ids := range [][]int64{d.ProductIDs, d.ExcludedProductIDs, r.CollectionIDs, r.ExcludedCollectionIDs} {
		if !validIDs(ids) {
			return rejected("Choose distinct positive resource IDs.")
		}
	}
	for _, id := range r.CollectionIDs {
		if slices.Contains(r.ExcludedCollectionIDs, id) {
			return rejected("A collection cannot be both included and excluded.")
		}
	}
	if !validConditions(r.Conditions, 1, new(int)) {
		return rejected("Invalid discount conditions.")
	}
	if d.MaximumAmount != "" && d.MinimumAmount != "" {
		min, a := decimal(d.MinimumAmount)
		max, b := decimal(d.MaximumAmount)
		if !a || !b || max.Sign() > 0 && max.Cmp(min) < 0 {
			return rejected("Maximum spend must be at least the minimum.")
		}
	}
	if t := r.Tiers; t != nil {
		if r.Benefit != "discount" || len(t.Steps) < 1 || len(t.Steps) > 10 || t.Repeat && (len(t.Steps) != 1 || d.DiscountType != "fixed_cart") {
			return rejected("Invalid discount tiers.")
		}
		last := new(big.Rat)
		for _, step := range t.Steps {
			min, a := decimal(step.Minimum)
			amount, b := decimal(step.Amount)
			if !a || !b || min.Cmp(last) <= 0 || t.Basis == "quantity" && strings.Contains(step.Minimum, ".") || amount.Sign() <= 0 || d.DiscountType == "percent" && amount.Cmp(hundred) > 0 {
				return rejected("Invalid tier minimum or amount.")
			}
			last = min
		}
		d.Amount = "0"
	}
	if (r.BuyXGetY != nil) != (r.Benefit == "buy_x_get_y") {
		return rejected("Buy X get Y requires its own rule.")
	}
	switch r.Benefit {
	case "free_gift", "free_shipping":
		if r.Benefit == "free_gift" && r.GiftProductID <= 0 {
			return rejected("Choose a gift product.")
		}
		d.Amount, d.DiscountType, d.FreeShipping = "0", "fixed_cart", r.Benefit == "free_shipping"
	case "buy_x_get_y":
		b := r.BuyXGetY
		if !validIDs(b.GetProductIDs) || !validIDs(b.GetCollectionIDs) || (b.Get == "products") != (len(b.GetProductIDs) > 0) || (b.Get == "collections") != (len(b.GetCollectionIDs) > 0) {
			return rejected("Choose what the customer gets.")
		}
		d.Amount, d.DiscountType, d.FreeShipping = "0", "percent", false
	case "discount":
		amount, ok := decimal(d.Amount)
		if !ok || (d.Method == "automatic" && amount.Sign() == 0 && r.Tiers == nil && !d.FreeShipping) || d.DiscountType == "percent" && amount.Cmp(hundred) > 0 {
			return rejected("Enter a valid discount amount.")
		}
	default:
		return rejected("Unknown benefit.")
	}
	return nil
}
