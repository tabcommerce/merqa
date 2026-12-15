package discounts

import (
	"errors"
	"testing"
)

func categoryCondition(ids ...int64) *DiscountRules {
	return &DiscountRules{Benefit: "discount", GiftQuantity: 1, Conditions: &DiscountCondition{Kind: "all", Children: &[]DiscountCondition{
		{Kind: "quantity", Operator: "gte", Value: "1", Scope: "categories", ResourceIDs: ids},
	}}}
}

// Categories do not exist (catalog-collections.md): no write may store a category condition.
func TestCategoryConditionIsRefusedOnWrite(t *testing.T) {
	svc, actor := ruleStore(t, "UTC")
	code, amount := "NEW", "10"
	if _, err := svc.Create(t.Context(), actor, DiscountInput{Code: &code, Amount: &amount, Rules: categoryCondition(8)}); err == nil {
		t.Fatal("a discount with a category condition was created")
	}
	var rules int
	if err := svc.deps.DB.QueryRow(t.Context(), `SELECT count(*) FROM commerce.discounts WHERE (definition::text LIKE '%categories%' OR definition::text LIKE '%product_categories%')`).Scan(&rules); err != nil || rules != 0 {
		t.Fatalf("stored rules that name a category = %d, %v", rules, err)
	}
}

// A rule that still carries a category reference is refused when it is loaded: it is never served,
// edited around or handed to pricing as if the reference were absent.
func TestStoredCategoryRuleIsRefusedOnLoad(t *testing.T) {
	for name, patch := range map[string]string{
		"included categories": `{"product_categories":[3]}`,
		"excluded categories": `{"excluded_product_categories":[4]}`,
		"category condition":  `{"rules":{"benefit":"discount","gift_quantity":1,"conditions":{"kind":"all","children":[{"kind":"quantity","operator":"gte","value":"1","scope":"categories","resource_ids":[8]}]}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			svc, actor := ruleStore(t, "UTC")
			id := seedRule(t, svc, actor.StoreID, "LEGACY", nil, nil)
			if _, err := svc.deps.DB.Exec(t.Context(), `UPDATE commerce.discounts SET definition=definition||$2::jsonb WHERE id=$1`, id, patch); err != nil {
				t.Fatal(err)
			}
			if _, err := svc.Get(t.Context(), actor.StoreID, id); !errors.Is(err, ErrCategoryRule) {
				t.Fatalf("read = %v, want ErrCategoryRule", err)
			}
			title := "Renamed"
			if _, err := svc.Update(t.Context(), actor, id, DiscountInput{Title: &title}); !errors.Is(err, ErrWritesUnavailable) {
				t.Fatalf("update = %v, want ErrWritesUnavailable", err)
			}
		})
	}
}
