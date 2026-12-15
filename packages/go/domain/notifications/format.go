package notifications

import (
	"cmp"
	"strings"

	"golang.org/x/text/language"
	"golang.org/x/text/language/display"

	"tabcommerce.io/domain/storefront"
)

type OrderFormatter struct {
	locale string
	code   string
}

// Amount writes an amount PostgreSQL rounded to the order's precision as the shop's theme prints it in
// the order's language ("1.234,50 €" in German, "€1,234.50" in Chinese): storefront.FormatAmount keeps
// every fractional digit, also beyond the exact integer range of a float64.
func (f OrderFormatter) Amount(raw string) string {
	return storefront.FormatAmount(raw, f.code, f.locale)
}

func addressText(a map[string]any, tag language.Tag) string {
	field := func(k string) string { s, _ := a[k].(string); return strings.TrimSpace(s) }
	join := func(separator string, parts ...string) string {
		var values []string
		for _, part := range parts {
			if part != "" {
				values = append(values, part)
			}
		}
		return strings.Join(values, separator)
	}
	name := join(" ", field("first_name"), field("last_name"))
	code := field("country")
	country := code
	if region, err := language.ParseRegion(code); err == nil && code != "" {
		country = cmp.Or(display.Regions(tag).Name(region), code)
	}
	city := join(" ", field("postcode"), field("city"), field("state"))
	switch code {
	case "US", "CA", "AU":
		city = join(", ", field("city"), join(" ", field("state"), field("postcode")))
	case "CN", "JP":
		return join("\n", country, field("postcode"), join("", field("state"), field("city")), field("address_1"), field("address_2"), field("company"), join("", field("last_name"), field("first_name")))
	}
	return join("\n", name, field("company"), field("address_1"), field("address_2"), city, country)
}

// FormatOrderVariables prepares live order addresses, amounts and payment titles for preview and delivery.
// The returned formatter also formats the refund amount loaded separately by the worker.
func FormatOrderVariables(vars map[string]any, locale string) OrderFormatter {
	tag, err := language.Parse(strings.ReplaceAll(locale, "_", "-"))
	if err != nil {
		tag = language.English
	}
	o, _ := vars["order"].(map[string]any)
	code, _ := o["currency"].(string)
	f := OrderFormatter{locale: locale, code: code}
	for _, k := range []string{"billing_address", "shipping_address"} {
		if a, ok := o[k].(map[string]any); ok {
			o[k] = addressText(a, tag)
		}
	}
	// Amounts and a built-in payment title as the admin's preview of this order shows them.
	FormatOrderMoney(o, locale)
	return f
}
