package content

import (
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"tabcommerce.io/api/internal/adminerr"
)

var conditionOperators = map[string][]string{
	"vendor":       {"eq", "neq"},
	"product_type": {"eq", "neq"},
	"tag":          {"eq", "neq"},
	"brand":        {"eq", "neq"},
	"title":        {"eq", "neq", "contains", "not_contains"},
	"price":        {"gt", "lt"},
	"on_sale":      {"is_true", "is_false"},
	"stock_status": {"eq", "neq"},
}

var decimal = regexp.MustCompile(`^\d{1,12}(\.\d{1,6})?$`)

func (r *CollectionRules) validate() error {
	bad := func(i int, msg string) error {
		return &adminerr.Error{Status: http.StatusUnprocessableEntity, Code: "rules_invalid", Message: fmt.Sprintf("Condition %d: %s", i+1, msg)}
	}
	if !slices.Contains([]string{"all", "any"}, r.Match) || len(r.Conditions) > 20 {
		return &adminerr.Error{Status: 422, Code: "rules_invalid", Message: "Choose all or any and at most twenty conditions."}
	}
	for i, c := range r.Conditions {
		if c.Field == "metafield" {
			if !metafieldKey.MatchString(c.MetafieldKey) || c.DefinitionID != "" || c.Disabled {
				return bad(i, "choose an existing product metafield.")
			}
			continue
		}
		if c.MetafieldKey != "" || c.Disabled {
			return bad(i, "unexpected metafield settings.")
		}
		if !slices.Contains(conditionOperators[c.Field], c.Operator) {
			return bad(i, "this field can't be compared that way.")
		}
		if c.DefinitionID != "" {
			return bad(i, "native product conditions do not take a metafield definition.")
		}
		v := strings.TrimSpace(c.Value)
		switch {
		case c.Field == "on_sale":
		case v == "":
			return bad(i, "enter a value.")
		case c.Field == "price" && !decimal.MatchString(v):
			return bad(i, "enter a price like 49.90.")
		case c.Field == "stock_status" && !slices.Contains([]string{"instock", "outofstock", "onbackorder"}, v):
			return bad(i, "choose a stock status.")
		}
	}
	return nil
}
