package commerce

import (
	"slices"
	"sort"
	"strings"

	"golang.org/x/text/currency"
	"golang.org/x/text/language"
	"golang.org/x/text/language/display"
)

func field(id, label, kind, value string, options ...string) Field {
	f := Field{ID: id, Label: label, Type: kind, Value: value, Choices: []Choice{}}
	for _, option := range options {
		f.Choices = append(f.Choices, Choice{Value: option, Label: option})
	}
	return f
}
func toggle(id, label, value string) Field { return field(id, label, "choice", value, "yes", "no") }

var countryChoices, currencyChoices = regionChoices()

func regionChoices() ([]Choice, []Choice) {
	var countries, units []Choice
	seen := map[string]bool{}
	for it := currency.Query(); it.Next(); {
		code := it.Unit().String()
		if !seen[code] {
			seen[code] = true
			units = append(units, Choice{code, code})
		}
	}
	sort.Slice(units, func(i, j int) bool { return units[i].Value < units[j].Value })
	for _, region := range language.Supported.Regions() {
		if region.IsCountry() && len(region.String()) == 2 {
			countries = append(countries, Choice{region.String(), display.English.Regions().Name(region)})
		}
	}
	return countries, units
}

// fieldDefinitions is the allowlist shared by the reader and writer.
func fieldDefinitions(group string) []Field {
	switch group {
	case "general":
		out := []Field{field("address", "Address", "text", ""), field("address_2", "Apartment, suite, etc.", "text", ""), field("city", "City", "text", ""), field("postcode", "Postal code", "text", ""), field("country", "Country / state code", "country_state", ""), field("timezone", "Store timezone", "choice", "UTC"), field("currency", "Store currency", "choice", "USD"), field("decimals", "Currency decimal places", "choice", "2", "0", "1", "2", "3", "4"), field("weight_unit", "Weight unit", "choice", "kg", "kg", "g", "lbs", "oz"), field("dimension_unit", "Dimensions", "choice", "cm", "m", "cm", "mm", "in", "yd"), field("sell_to", "Sell to", "choice", "all", "all", "specific", "all_except"), field("sell_countries", "Selling countries", "multichoice", "[]"), field("exclude_countries", "Excluded selling countries", "multichoice", "[]"), field("ship_to", "Ship to", "choice", "", "", "all", "specific", "disabled"), field("ship_countries", "Shipping countries", "multichoice", "[]")}
		for i := range out {
			if out[i].Type == "multichoice" {
				out[i].Choices = countryChoices
			}
			if out[i].ID == "currency" {
				out[i].Choices = currencyChoices
			}
		}
		return out
	case "taxes":
		return []Field{toggle("enabled", "Calculate taxes", "no"), toggle("prices_include_tax", "Prices entered with tax", "no"), field("based_on", "Calculate tax based on", "choice", "shipping", "shipping", "billing", "base"), field("display_shop", "Storefront price display", "choice", "excl", "incl", "excl"), field("display_cart", "Cart price display", "choice", "excl", "incl", "excl"), toggle("round_subtotal", "Round tax at subtotal", "no"), field("price_suffix", "Price suffix", "text", ""), field("display_totals", "Display tax totals", "choice", "itemized", "itemized", "single"), field("rates", "Tax rates", "tax_rates", "[]", "", "reduced-rate", "zero-rate")}
	case "inventory":
		return []Field{toggle("manage_stock", "Track inventory", "yes"), field("hold_stock", "Hold checkout stock (minutes)", "number", "60"), field("low_stock", "Low stock threshold", "number", "2"), field("out_of_stock", "Out of stock threshold", "number", "0"), toggle("notify_low", "Low stock notifications", "yes"), toggle("notify_out", "Out of stock notifications", "yes"), field("recipient", "Stock notification recipients", "emails", ""), toggle("hide_out", "Hide out of stock products", "no"), field("stock_format", "Stock display", "choice", "", "", "low_amount", "no_amount")}
	case "brand":
		out := []Field{field("logo", "Logo", "image", ""), field("square_logo", "Square logo", "image", ""), field("name", "Store name", "text", ""), field("slogan", "Slogan", "text", ""), field("short_description", "Short description", "text", ""), field("primary_color", "Primary color", "color", ""), field("accent_color", "Accent color", "color", ""), field("cover_image", "Cover image", "image", "")}
		for _, n := range strings.Fields("instagram facebook tiktok youtube pinterest x linkedin") {
			out = append(out, field("social_"+n, n, "url", ""))
		}
		return out
	case "checkout":
		out := []Field{toggle("guest", "Guest checkout", "yes"), toggle("registration_account", "Create account on account page", "no")}
		for _, f := range []Field{field("order_number_format", "Numbering", "text", ""), field("order_number_prefix", "Order prefix", "text", ""), field("order_number_suffix", "Order suffix", "text", ""), field("order_number_next", "Next order number", "number", "")} {
			f.Readonly = true
			out = append(out, f)
		}
		return out
	case "storefront":
		return []Field{field("homepage_title", "Homepage title", "text", ""), field("homepage_description", "Homepage description", "text", "")}
	case "privacy":
		out := []Field{field("registration_notice", "Registration privacy notice", "textarea", ""), field("checkout_notice", "Checkout privacy notice", "textarea", "")}
		for i := range out {
			value := "Your personal data will be used as described in our [privacy_policy]."
			out[i].DefaultValue = &value
			out[i].Value = value
		}
		return out
	case "policies":
		out := []Field{toggle("returns_enabled", "Allow return requests", "no"), field("return_days", "Return window (days after completion)", "number", "30"), toggle("cancellations_enabled", "Allow cancellation requests", "no")}
		for _, key := range strings.Fields("returns privacy terms shipping contact legal cancellation") {
			out = append(out, field(key+"_page", key+" policy page", "choice", "0", "0"))
		}
		return out
	case "payments":
		var out []Field
		for i, id := range []string{"bacs", "cod", "cheque"} {
			label := []string{"Bank transfer", "Cash on delivery", "Check payments"}[i]
			out = append(out, toggle(id+".enabled", label, "no"), field(id+".title", label+" title", "text", label), field(id+".description", label+" description", "textarea", ""), field(id+".instructions", label+" instructions", "textarea", ""))
		}
		return out
	}
	return nil
}

func allowedChoice(c []Choice, value string) bool {
	return slices.ContainsFunc(c, func(choice Choice) bool { return choice.Value == value })
}
