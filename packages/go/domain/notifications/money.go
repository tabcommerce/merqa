package notifications

import (
	"cmp"
	"strconv"
	"strings"

	"tabcommerce.io/domain/storefront"
)

// Market is how a preview prints money that no order of the store gives: in the currency and the
// language of the store's default market, as an email to that market reads.
type Market struct {
	Currency string
	Decimals int
	Locale   string
}

// usSample is the market Sample shows when no store is known.
var usSample = Market{Currency: "USD", Decimals: 2, Locale: "en"}

// money prints a sample amount, given in hundredths, in the market's currency, precision and language.
func (m Market) money(cents int64) string {
	return storefront.FormatMoney(m.minor(cents), m.Decimals, m.Currency, m.Locale)
}

// decimal is the same amount as the plain decimal an order's total is ("121.70"; "122" in yen).
func (m Market) decimal(cents int64) string {
	raw := strconv.FormatInt(m.minor(cents), 10)
	if m.Decimals <= 0 {
		return raw
	}
	raw = strings.Repeat("0", max(0, m.Decimals+1-len(raw))) + raw
	return raw[:len(raw)-m.Decimals] + "." + raw[len(raw)-m.Decimals:]
}

// minor scales hundredths to the market's precision, rounding half up.
func (m Market) minor(cents int64) int64 {
	switch d := m.Decimals; {
	case d == 2:
		return cents
	case d < 2:
		div := int64(1)
		for range 2 - max(d, 0) {
			div *= 10
		}
		return (cents + div/2) / div
	default:
		for range d - 2 {
			cents *= 10
		}
		return cents
	}
}

// FormatOrderMoney prints a live order's amounts, which arrive as the plain decimals PostgreSQL rounded
// to the order's precision, in the order's currency and the given language ("1.234,50 €" in German,
// "€1,234.50" in Chinese), and a built-in payment method's default title in that language. Deliveries
// and previews of a real order both use it, so a preview reads as the email will.
func FormatOrderMoney(order map[string]any, locale string) {
	if order == nil {
		return
	}
	code, _ := order["currency"].(string)
	if title, ok := order["payment_method"].(string); ok {
		order["payment_method"] = storefront.PaymentTitle("", title, locale)
	}
	for _, k := range []string{"total_formatted", "subtotal_formatted", "tax_formatted", "discount_formatted", "shipping_formatted", "refunded_formatted"} {
		if raw, ok := order[k].(string); ok {
			order[k] = storefront.FormatAmount(raw, code, locale)
		}
	}
	items, _ := order["items"].([]any)
	for _, v := range items {
		if item, ok := v.(map[string]any); ok {
			if raw, ok := item["total_formatted"].(string); ok {
				item["total_formatted"] = storefront.FormatAmount(raw, code, locale)
			}
		}
	}
}

// FormatLive formats a live order for preview
// once, in the order's own language, else the market's, as the order's delivery does.
func FormatLive(live map[string]any, m Market) {
	if order, ok := live["order"].(map[string]any); ok {
		locale, _ := order["locale"].(string)
		FormatOrderVariables(live, cmp.Or(strings.TrimSpace(locale), m.Locale, "en"))
	}
}
