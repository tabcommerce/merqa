package pricing

import (
	"slices"
	"strconv"
)

func (n *Condition) matches(c DiscountSnapshot) (bool, error) {
	if n == nil {
		return true, nil
	}
	if n.Kind == "all" || n.Kind == "any" {
		all := n.Kind == "all"
		unknown := false
		for i := range n.Children {
			v, err := n.Children[i].matches(c)
			if err != nil {
				unknown = true
				continue
			}
			if v != all {
				return v, nil
			}
		}
		if unknown {
			return false, ErrPromotionFacts
		}
		return all, nil
	}
	var facts []string
	known := true
	switch n.Kind {
	case "customer_tag":
		facts = c.CustomerTags
		known = facts != nil
	case "currency":
		facts = []string{c.Currency}
	case "vendor", "product_tag", "variant":
		for _, l := range c.Lines {
			switch n.Kind {
			case "vendor":

				facts = append(facts, l.Vendor)
			case "product_tag":
				known = known && l.ProductTags != nil
				facts = append(facts, l.ProductTags...)
			case "variant":
				facts = append(facts, strconv.FormatInt(l.Variant, 10))
			}
		}
	default:
		return false, ErrDefinition
	}
	count := 0
	for _, v := range n.Values {
		if slices.Contains(facts, v) {
			count++
		}
	}
	if n.Mode == "all" && count == len(n.Values) {
		return true, nil
	}
	if n.Mode != "all" && count > 0 {
		return n.Mode == "any", nil
	}
	if !known {
		return false, ErrPromotionFacts
	}
	return n.Mode == "none", nil
}
