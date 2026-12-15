package products

import (
	"errors"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/language"
)

type UnitMeasurement struct {
	Quantity          string `json:"quantity,omitempty" maxLength:"16"`
	Unit              string `json:"unit,omitempty" enum:"g,kg,ml,cl,l,mm,cm,m,m²,m³"`
	ReferenceQuantity string `json:"reference_quantity,omitempty" maxLength:"16"`
}

var ErrMeasurement = errors.New("supply a measurement unit and positive net and reference quantities, or an empty object to clear")
var decimalMeasurement = regexp.MustCompile(`^[0-9]{1,9}(\.[0-9]{1,6})?$`)

func (m *UnitMeasurement) validate() error {
	if m == nil || *m == (UnitMeasurement{}) {
		return nil
	}
	switch m.Unit {
	case "g", "kg", "ml", "cl", "l", "mm", "cm", "m", "m²", "m³":
	default:
		return ErrMeasurement
	}
	for _, value := range []string{m.Quantity, m.ReferenceQuantity} {
		n, err := strconv.ParseFloat(value, 64)
		if err != nil || n <= 0 || !decimalMeasurement.MatchString(value) {
			return ErrMeasurement
		}
	}
	return nil
}

type DeliveryPeriod struct {
	Text     string `json:"text" minLength:"1" maxLength:"160"`
	Language string `json:"language,omitempty" maxLength:"35"`
	Country  string `json:"country,omitempty" pattern:"^[A-Z]{2}$"`
}

var ErrDeliveryPeriod = errors.New("supply up to 32 distinct country and language choices with plain-text delivery times")
var countryCode = regexp.MustCompile(`^[A-Z]{2}$`)

func validatePeriods(rows *[]DeliveryPeriod) error {
	if rows == nil {
		return nil
	}
	if len(*rows) > 32 {
		return ErrDeliveryPeriod
	}
	seen := make(map[string]bool)
	for _, p := range *rows {
		if strings.TrimSpace(p.Text) == "" || utf8.RuneCountInString(p.Text) > 160 || strings.ContainsAny(p.Text, "<>\r\n") || p.Country != "" && !countryCode.MatchString(p.Country) {
			return ErrDeliveryPeriod
		}
		if p.Language != "" {
			if _, err := language.Parse(p.Language); err != nil || len(p.Language) > 35 {
				return ErrDeliveryPeriod
			}
		}
		key := p.Country + "/" + strings.ToLower(strings.ReplaceAll(p.Language, "_", "-"))
		if seen[key] {
			return ErrDeliveryPeriod
		}
		seen[key] = true
	}
	return nil
}

// ProductPriceInformation describes effective values and separately editable catalog overrides.
type ProductPriceInformation struct {
	UnitMeasurement *EffectiveMeasurement     `json:"unit_measurement,omitempty"`
	DeliveryPeriods []EffectiveDeliveryPeriod `json:"delivery_periods"`
	// The fallbacks are what applies once the own value is cleared; present only while there is an own value.
	UnitMeasurementFallback *EffectiveMeasurement     `json:"unit_measurement_fallback,omitempty" doc:"While the measurement is the product's own: what applies once it is cleared; absent when nothing would"`
	DeliveryPeriodsFallback []EffectiveDeliveryPeriod `json:"delivery_periods_fallback,omitempty" doc:"While there are own delivery times: the rows that apply once they are cleared"`
	PriorPrices             []MarketPriorPrice        `json:"prior_prices" maxItems:"50"`
}

type EffectiveMeasurement struct {
	Source string          `json:"source" enum:"own,product,germanized"`
	Value  UnitMeasurement `json:"value"`
}

type EffectiveDeliveryPeriod struct {
	Source   string `json:"source" enum:"own,product,germanized"`
	Text     string `json:"text"`
	Country  string `json:"country" doc:"Country code, empty for all, or a Germanized EU-wide/Non-EU-wide region."`
	Language string `json:"language"`
}

type MarketPriorPrice struct {
	VariationID int64  `json:"variation_id,omitempty" doc:"Concrete variation supplying the variable product summary."`
	MarketID    string `json:"market_id"`
	Currency    string `json:"currency"`
	Decimals    int    `json:"decimals"`
	Kind        string `json:"kind" enum:"rolling,sale_reference,select_variation"`
	Amount      *int64 `json:"amount" nullable:"true" doc:"Minor units in this market on the merchant's catalog tax basis; null when the reference cannot be established."`
}

func effectivePriceInformation(own *UnitMeasurement, periods []DeliveryPeriod, parent *UnitMeasurement, parentPeriods []DeliveryPeriod) *ProductPriceInformation {
	info := &ProductPriceInformation{PriorPrices: []MarketPriorPrice{}}
	if parent != nil {
		info.UnitMeasurement = &EffectiveMeasurement{Source: "product", Value: *parent}
	}
	if own != nil {
		info.UnitMeasurementFallback = info.UnitMeasurement
		info.UnitMeasurement = &EffectiveMeasurement{Source: "own", Value: *own}
	}
	rows := func(source string, periods []DeliveryPeriod) []EffectiveDeliveryPeriod {
		out := make([]EffectiveDeliveryPeriod, 0, len(periods))
		for _, p := range periods {
			out = append(out, EffectiveDeliveryPeriod{Source: source, Text: p.Text, Language: p.Language, Country: p.Country})
		}
		return out
	}
	info.DeliveryPeriods = rows("product", parentPeriods)
	if len(periods) > 0 {
		info.DeliveryPeriodsFallback = info.DeliveryPeriods
		info.DeliveryPeriods = rows("own", periods)
	}
	return info
}
