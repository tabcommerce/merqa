package content

import (
	"testing"
)

func TestCollectionRulesValidation(t *testing.T) {
	rules := func(cs ...CollectionCondition) *CollectionRules {
		return &CollectionRules{Match: "all", Conditions: cs}
	}
	good := []*CollectionRules{
		rules(), // no conditions: manual
		rules(CollectionCondition{Field: "tag", Operator: "eq", Value: "summer"}),
		rules(CollectionCondition{Field: "price", Operator: "lt", Value: "49.90"}),
		rules(CollectionCondition{Field: "on_sale", Operator: "is_true"}),
		rules(CollectionCondition{Field: "stock_status", Operator: "neq", Value: "outofstock"}),
		rules(CollectionCondition{Field: "title", Operator: "not_contains", Value: "Sample"}),
	}
	for _, r := range good {
		if err := r.validate(); err != nil {
			t.Errorf("%+v refused: %v", r.Conditions, err)
		}
	}
	bad := []*CollectionRules{
		rules(CollectionCondition{Field: "price", Operator: "contains", Value: "5"}), // operator the field doesn't take
		rules(CollectionCondition{Field: "price", Operator: "lt", Value: "cheap"}),
		rules(CollectionCondition{Field: "price", Operator: "lt", Value: "-1"}),
		rules(CollectionCondition{Field: "tag", Operator: "eq", Value: "  "}),
		rules(CollectionCondition{Field: "stock_status", Operator: "eq", Value: "maybe"}),
	}
	for _, r := range bad {
		if err := r.validate(); err == nil {
			t.Errorf("%+v accepted", r.Conditions)
		}
	}
}

// Collections are the only grouping (catalog-collections.md §1): a rule cannot name a category.
func TestCollectionRulesRefuseCategoryFields(t *testing.T) {
	for _, field := range []string{"category", "category_tree", "taxonomy_category_id"} {
		for _, op := range []string{"eq", "neq"} {
			r := &CollectionRules{Match: "all", Conditions: []CollectionCondition{{Field: field, Operator: op, Value: "42"}}}
			if err := r.validate(); err == nil {
				t.Errorf("%s %s accepted", field, op)
			}
		}
	}
}

// The Custom Data slice will introduce collection_condition for native definitions.
func TestCollectionMetafieldsFailClosedUntilNativeDefinitionsSupportConditions(t *testing.T) {
	for _, op := range []string{"eq", "gt", "lt"} {
		r := CollectionRules{Match: "all", Conditions: []CollectionCondition{{Field: "metafield", DefinitionID: "42", Operator: op, Value: "7"}}}
		if err := r.validate(); err == nil {
			t.Errorf("accepted unavailable metafield condition %s", op)
		}
	}
	r := CollectionRules{Match: "all", Conditions: []CollectionCondition{{Field: "tag", DefinitionID: "42", Operator: "eq", Value: "summer"}}}
	if err := r.validate(); err == nil {
		t.Fatal("native condition accepted a definition id")
	}
}
