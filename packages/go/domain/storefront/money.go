package storefront

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/text/language"
	"golang.org/x/text/message"
	"golang.org/x/text/number"

	bridge "tabcommerce.io/domain/storefront/data"
)

// Money position values (data.Shop.CurrencyPosition).
const (
	MoneyLeft       = "left"
	MoneyLeftSpace  = "left_space"
	MoneyRight      = "right"
	MoneyRightSpace = "right_space"
)

// MoneyStyle is how a price reads in a market language (CLDR): where the currency symbol goes and
// the decimal and thousands separators. It is the one place prices take their locale: the shop
// readers put it on data.Shop, MoneyFormat turns that into shop.money_format, and every price the
// theme prints goes through that format, Liquid's money filters on the server and
// MerqaShopping.money in the browser alike. A German market reads "1.234,50 €", Chinese "€1,234.50".
func MoneyStyle(locale, symbol string) (position, decimal, thousand string) {
	tag, err := language.Parse(strings.ReplaceAll(strings.TrimSpace(locale), "_", "-"))
	if err != nil || locale == "" {
		tag = language.English
	}
	decimal, thousand = separators(tag)
	position = MoneyLeft
	if symbolAfter(tag) {
		position = MoneyRightSpace
	} else if symbolSpaced(tag) || endsWithLetter(symbol) {
		// "€ 70,21" (nl); "CHF 70.21" but "MX$70.21", as CLDR's currency spacing puts a space
		// between digits and a symbol that touches them with a letter.
		position = MoneyLeftSpace
	}
	return position, decimal, thousand
}

// separators reads the language's CLDR decimal and grouping signs off a formatted sample.
func separators(tag language.Tag) (decimal, thousand string) {
	sample := []rune(message.NewPrinter(tag).Sprint(number.Decimal(1234.5, number.Scale(2))))
	decimal, thousand = ".", ","
	digits := 0
	for i, r := range sample {
		if unicode.IsDigit(r) {
			digits++
			continue
		}
		switch digits {
		case 1:
			thousand = string(sample[i])
		case 4:
			decimal = string(sample[i])
		}
	}
	if thousand == decimal {
		thousand = ""
	}
	return decimal, thousand
}

// suffixLanguages write the symbol after the amount ("70,21 €") in CLDR's standard currency pattern.
var suffixLanguages = map[string]bool{
	"be": true, "bg": true, "ca": true, "cs": true, "da": true, "de": true, "el": true, "es": true, "et": true, "fi": true,
	"fr": true, "hr": true, "hu": true, "is": true, "it": true, "lt": true, "lv": true, "nb": true, "nn": true, "no": true,
	"pl": true, "pt": true, "ro": true, "ru": true, "sk": true, "sl": true, "sr": true, "sv": true, "uk": true,
}

func symbolAfter(tag language.Tag) bool {
	base, _ := tag.Base()
	region, _ := tag.Region()
	switch base.String() {
	case "de", "it":
		// Austria, Switzerland and Liechtenstein put the symbol first: "€ 70,21", "CHF 70.21".
		switch region.String() {
		case "AT", "CH", "LI":
			return false
		}
	case "es":
		// Latin American Spanish writes "$70.21"; Spain (and a bare "es") "70,21 €".
		return region.String() == "ES" || region.String() == "ZZ"
	case "pt":
		// Portugal writes "70,21 €"; Brazil, CLDR's default pt, "R$ 70,21".
		return region.String() == "PT"
	}
	return suffixLanguages[base.String()]
}

// symbolSpaced languages put a space between a leading symbol and the amount ("€ 70,21").
func symbolSpaced(tag language.Tag) bool {
	base, _ := tag.Base()
	region, _ := tag.Region()
	switch base.String() {
	case "nl":
		return true
	case "pt":
		return region.String() != "PT"
	case "de", "it":
		switch region.String() {
		case "AT", "CH", "LI":
			return true
		}
	}
	return false
}

func endsWithLetter(symbol string) bool {
	runes := []rune(symbol)
	return len(runes) > 0 && unicode.IsLetter(runes[len(runes)-1])
}

// LocalizeMoney sets the shop's currency position and separators from its locale (MoneyStyle).
func LocalizeMoney(shop *bridge.Shop) {
	shop.CurrencyPosition, shop.DecimalSeparator, shop.ThousandSeparator = MoneyStyle(shop.Locale, shop.CurrencySymbol)
}

// MoneyFormat is shop.money_format: the shop's symbol placed and its amount grouped as the shop's
// money style says, in the engine's Shopify-compatible placeholders. The space between symbol and
// amount does not break, as in the browser's Intl output.
func MoneyFormat(shop bridge.Shop) string {
	amount := "{{amount}}"
	switch {
	case shop.DecimalSeparator == "," && isSpace(shop.ThousandSeparator):
		amount = "{{amount_with_space_separator}}"
	case shop.DecimalSeparator == ",":
		amount = "{{amount_with_comma_separator}}"
	case shop.ThousandSeparator == "'" || shop.ThousandSeparator == "’":
		amount = "{{amount_with_apostrophe_separator}}"
	}
	switch shop.CurrencyPosition {
	case MoneyRight:
		return amount + shop.CurrencySymbol
	case MoneyLeftSpace:
		return shop.CurrencySymbol + " " + amount
	case MoneyRightSpace:
		return amount + " " + shop.CurrencySymbol
	default:
		return shop.CurrencySymbol + amount
	}
}

func isSpace(s string) bool {
	return s == " " || s == " " || s == " "
}

// currencySymbols are the signs the storefront writes for its currencies; any other currency is
// written by its ISO code.
var currencySymbols = map[string]string{
	"USD": "$", "EUR": "€", "GBP": "£", "JPY": "¥", "CNY": "¥", "AUD": "A$", "CAD": "C$", "CHF": "CHF", "HKD": "HK$", "SGD": "S$",
	"NZD": "NZ$", "SEK": "kr", "NOK": "kr", "DKK": "kr", "PLN": "zł", "CZK": "Kč", "INR": "₹", "KRW": "₩", "BRL": "R$", "MXN": "MX$",
	"TWD": "NT$", "THB": "฿", "VND": "₫", "ILS": "₪", "TRY": "₺", "ZAR": "R", "AED": "AED", "SAR": "SAR", "MYR": "RM", "PHP": "₱", "IDR": "Rp",
}

// CurrencySymbol is the sign shop.currency_symbol and every formatted amount carry: "€" for EUR,
// the ISO code for a currency without one.
func CurrencySymbol(code string) string {
	code = strings.ToUpper(strings.TrimSpace(code))
	if symbol := currencySymbols[code]; symbol != "" {
		return symbol
	}
	return code
}

// FormatMoney writes an amount in minor units as the theme's money filter prints it for a shop in
// this locale and currency: FormatMoney(123450, 2, "EUR", "de_DE") is "1.234,50 €". Mails, the
// order pages' formatted totals and the theme thereby read the same.
func FormatMoney(minor int64, decimals int, currency, locale string) string {
	negative := minor < 0
	digits := strconvAbs(minor)
	if decimals > 0 {
		for len(digits) <= decimals {
			digits = "0" + digits
		}
		digits = digits[:len(digits)-decimals] + "." + digits[len(digits)-decimals:]
	}
	if negative {
		digits = "-" + digits
	}
	return FormatAmount(digits, currency, locale)
}

// FormatAmount is FormatMoney for an amount already written as a decimal ("1234.50", "-3"), as
// PostgreSQL rounds an order's amounts to its precision. Every fractional digit is kept; text that
// is not a decimal is returned with the currency code.
func FormatAmount(raw, currency, locale string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	negative := strings.HasPrefix(raw, "-")
	whole, fraction, _ := strings.Cut(strings.TrimPrefix(raw, "-"), ".")
	if whole == "" || strings.Trim(whole, "0123456789") != "" || strings.Trim(fraction, "0123456789") != "" {
		return raw + " " + currency
	}
	shop := bridge.Shop{Locale: locale, CurrencySymbol: CurrencySymbol(currency)}
	LocalizeMoney(&shop)
	return amountPlaceholder.ReplaceAllStringFunc(MoneyFormat(shop), func(match string) string {
		// The engine's money filter (engine/theme formatMoney) groups each placeholder this way.
		thousands, point := ",", "."
		switch name := amountPlaceholder.FindStringSubmatch(match)[1]; {
		case strings.HasSuffix(name, "_with_comma_separator"):
			thousands, point = ".", ","
		case strings.HasSuffix(name, "_with_apostrophe_separator"):
			thousands = "'"
		case strings.HasSuffix(name, "_with_space_separator"):
			thousands, point = " ", ","
		}
		var b strings.Builder
		if negative && strings.Trim(whole+fraction, "0") != "" {
			b.WriteByte('-')
		}
		for i, digit := range whole {
			if i > 0 && (len(whole)-i)%3 == 0 {
				b.WriteString(thousands)
			}
			b.WriteRune(digit)
		}
		if fraction != "" {
			b.WriteString(point + fraction)
		}
		return b.String()
	})
}

var amountPlaceholder = regexp.MustCompile(`\{\{\s*(amount(?:_with_(?:comma|apostrophe|space)_separator)?)\s*\}\}`)

// strconvAbs writes |n| in decimal digits, the minimum int64 included.
func strconvAbs(n int64) string {
	if n < 0 {
		return strconv.FormatUint(uint64(-(n+1))+1, 10)
	}
	return strconv.FormatUint(uint64(n), 10)
}
