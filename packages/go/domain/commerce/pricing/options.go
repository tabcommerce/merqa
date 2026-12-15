package pricing

import (
	"errors"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// OptionField is the current server definition, never a shopper DTO. The
// caller supplies only choice fields; text customization has no amount.
type OptionField struct {
	Key, Label, Type string
	Required         bool
	Price            *string // checkbox only; nil means no configured surcharge
	Choices          []OptionChoice
}

type OptionChoice struct {
	Key, Label string
	Price      *string
}

type SelectedOption struct {
	FieldKey, FieldLabel, ChoiceKey, ChoiceLabel string
	ShopSurcharge                                string // per unit, on the product's tax basis
}

type OptionQuote struct {
	ShopUnit   string // exact shop-currency unit before FX, quantity, tax and discounts
	Selections []SelectedOption
}

// ErrOptionSelection means the shopper must select again. Invalid server
// definitions and unavailable prices must instead block the quote.
var ErrOptionSelection = errors.New("invalid product option selection")

var optionKey = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,39}$`)

func validOptionName(key, label string, keys, labels map[string]bool) bool {
	if !optionKey.MatchString(key) || keys[key] || labels[label] || label == "" || strings.TrimSpace(label) != label ||
		!utf8.ValidString(label) || utf8.RuneCountInString(label) > 100 || strings.ContainsAny(label, "<>") || strings.IndexFunc(label, unicode.IsControl) >= 0 {
		return false
	}
	keys[key], labels[label] = true, true
	return true
}

func validateOptionFields(fields []OptionField) error {
	if fields == nil || len(fields) > 20 {
		return errors.New("missing or oversized option definition list")
	}
	keys, labels := map[string]bool{}, map[string]bool{}
	for _, f := range fields {
		if !validOptionName(f.Key, f.Label, keys, labels) {
			return errors.New("invalid or duplicate option field")
		}
		switch f.Type {
		case "checkbox":
			if f.Choices != nil || f.Price != nil && !catalogAmount.MatchString(*f.Price) {
				return errors.New("invalid checkbox definition")
			}
		case "select", "radio":
			if f.Price != nil || len(f.Choices) == 0 || len(f.Choices) > 20 {
				return errors.New("invalid choice list")
			}
			choiceKeys, choiceLabels := map[string]bool{}, map[string]bool{}
			for _, c := range f.Choices {
				if !validOptionName(c.Key, c.Label, choiceKeys, choiceLabels) || c.Price != nil && !catalogAmount.MatchString(*c.Price) {
					return errors.New("invalid or duplicate option choice")
				}
			}
		default:
			return errors.New("unsupported priced option type")
		}
	}
	return nil
}

// ResolvePricedOptions prices one unit from current server facts. Only keys
// come from the shopper; gift is assigned by the promotion engine. A non-nil
// empty field list means no choice definitions, nil means not loaded.
func ResolvePricedOptions(shopBase string, fields []OptionField, keys map[string]string, gift bool) (OptionQuote, error) {
	if err := validateOptionFields(fields); err != nil {
		return OptionQuote{}, err
	}
	unit, err := catalogDecimal(shopBase, catalogAmount)
	if err != nil {
		return OptionQuote{}, err
	}
	if gift {
		if len(keys) != 0 {
			return OptionQuote{}, ErrOptionSelection
		}
		return OptionQuote{ShopUnit: "0"}, nil
	}
	var out OptionQuote
	for _, f := range fields {
		key, selected := keys[f.Key]
		if !selected {
			if f.Required {
				return OptionQuote{}, ErrOptionSelection
			}
			continue
		}
		choices := f.Choices
		if f.Type == "checkbox" {
			choices = []OptionChoice{{Key: "true", Price: f.Price}}
		}
		for _, c := range choices {
			if c.Key != key {
				continue
			}
			price := "0"
			if c.Price != nil {
				price = *c.Price
			}
			amount, err := catalogDecimal(price, catalogAmount)
			if err != nil {
				return OptionQuote{}, err
			}
			unit.Add(unit, amount)
			out.Selections = append(out.Selections, SelectedOption{f.Key, f.Label, c.Key, c.Label, price})
			break
		}
	}
	if len(out.Selections) != len(keys) {
		return OptionQuote{}, ErrOptionSelection
	}
	out.ShopUnit = strings.TrimRight(strings.TrimRight(unit.FloatString(18), "0"), ".")
	if !catalogAmount.MatchString(out.ShopUnit) {
		return OptionQuote{}, errors.New("combined option price exceeds shop price range")
	}
	return out, nil
}
