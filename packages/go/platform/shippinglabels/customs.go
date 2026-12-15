package shippinglabels

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Shipments that cross a customs border carry a Shippo customs declaration
// (https://docs.goshippo.com/api-reference/customs-declarations). One between two EU member states
// crosses none: it is quoted like a domestic one. Special territories outside the EU customs union
// (Canary Islands, Åland, overseas departments…) are not told apart by country code: they are quoted
// as EU shipments, and a carrier's refusal is shown in Shippo's words.

const (
	scopeDomestic      = "domestic"
	scopeEU            = "eu"
	scopeInternational = "international"
)

var euCountries = map[string]bool{
	"AT": true, "BE": true, "BG": true, "HR": true, "CY": true, "CZ": true, "DK": true, "EE": true, "FI": true,
	"FR": true, "DE": true, "GR": true, "HU": true, "IE": true, "IT": true, "LV": true, "LT": true, "LU": true,
	"MT": true, "NL": true, "PL": true, "PT": true, "RO": true, "SK": true, "SI": true, "ES": true, "SE": true,
}

// shipmentScope classifies a shipment from its sender's and recipient's countries.
func shipmentScope(from, to string) string {
	from, to = strings.ToUpper(from), strings.ToUpper(to)
	switch {
	case from == to:
		return scopeDomestic
	case euCountries[from] && euCountries[to]:
		return scopeEU
	}
	return scopeInternational
}

var (
	contentsTypes      = map[string]bool{"DOCUMENTS": true, "GIFT": true, "SAMPLE": true, "MERCHANDISE": true, "HUMANITARIAN_DONATION": true, "RETURN_MERCHANDISE": true, "OTHER": true}
	nonDeliveryOptions = map[string]bool{"RETURN": true, "ABANDON": true}
	incoterms          = map[string]bool{"DDU": true, "DDP": true, "FCA": true}
	// US export filing (EEL/PFC): exemptions, or an AES ITN.
	eelPFCs       = map[string]bool{"NOEEI_30_37_a": true, "NOEEI_30_37_h": true, "NOEEI_30_37_f": true, "NOEEI_30_36": true, "AES_ITN": true}
	tariffPattern = regexp.MustCompile(`^[0-9]{6,10}$`)
	currencyCode  = regexp.MustCompile(`^[A-Z]{3}$`)
	aesITNPattern = regexp.MustCompile(`^X[0-9]{14}$`)
	tariffCleaner = regexp.MustCompile(`[\s.]`)
)

func cleanTariff(raw string) string {
	return tariffCleaner.ReplaceAllString(strings.TrimSpace(raw), "")
}

// defaultEELPFC is the usual US export exemption: Canada has its own.
func defaultEELPFC(to string) string {
	if strings.ToUpper(to) == "CA" {
		return "NOEEI_30_36"
	}
	return "NOEEI_30_37_a"
}

// validateCustoms cleans the declaration and names each problem by field. The items must describe exactly
// the lines in the parcel.
func validateCustoms(in Customs, items []Line, from, to string) (Customs, []customsIssue) {
	out := Customs{
		ContentsType:        strings.ToUpper(strings.TrimSpace(in.ContentsType)),
		ContentsExplanation: trimText(in.ContentsExplanation, 200),
		NonDeliveryOption:   strings.ToUpper(strings.TrimSpace(in.NonDeliveryOption)),
		Incoterm:            strings.ToUpper(strings.TrimSpace(in.Incoterm)),
		EELPFC:              strings.TrimSpace(in.EELPFC),
		AESITN:              strings.ToUpper(strings.TrimSpace(in.AESITN)),
		Signer:              trimText(in.Signer, 100),
	}
	var problems []customsIssue
	add := func(field, message string) { problems = append(problems, customsIssue{Field: field, Message: message}) }
	if out.Incoterm == "" {
		out.Incoterm = "DDU"
	}
	if !contentsTypes[out.ContentsType] {
		add("customs.contents_type", "Choose what the parcel contains.")
	} else if out.ContentsType == "OTHER" && out.ContentsExplanation == "" {
		add("customs.contents_explanation", "Describe the contents.")
	}
	if !nonDeliveryOptions[out.NonDeliveryOption] {
		add("customs.non_delivery_option", "Choose return or abandon.")
	}
	if !incoterms[out.Incoterm] {
		add("customs.incoterm", "Choose DDU, DDP or FCA.")
	}
	if out.Signer == "" {
		add("customs.signer", "Enter the name of the person certifying the declaration.")
	}
	usExport := strings.ToUpper(from) == "US"
	if usExport {
		if out.EELPFC == "" {
			out.EELPFC = defaultEELPFC(to)
		}
		if !eelPFCs[out.EELPFC] {
			add("customs.eel_pfc", "Choose an export filing option.")
		}
		if out.EELPFC == "AES_ITN" && !aesITNPattern.MatchString(out.AESITN) {
			add("customs.aes_itn", "Enter the ITN from your AES filing, for example X20261123123456.")
		}
		if out.EELPFC != "AES_ITN" {
			out.AESITN = ""
		}
	} else {
		out.EELPFC, out.AESITN = "", ""
	}

	want := map[int64]int{}
	for _, s := range items {
		want[s.LineItemID] += s.Quantity
	}
	got := map[int64]int{}
	euDestination := euCountries[strings.ToUpper(to)]
	// US exports: one kind of item (one tariff number) worth over 2,500 USD needs an AES filing.
	valueByKind := map[string]float64{}
	usdOnly := true
	for i, it := range in.Items {
		field := fmt.Sprintf("customs.items[%d]", i)
		item := CustomsItem{
			LineItemID:    it.LineItemID,
			Description:   trimText(it.Description, 100),
			Quantity:      it.Quantity,
			NetWeight:     strings.TrimSpace(it.NetWeight),
			MassUnit:      strings.TrimSpace(it.MassUnit),
			ValueAmount:   strings.TrimSpace(it.ValueAmount),
			ValueCurrency: strings.ToUpper(strings.TrimSpace(it.ValueCurrency)),
			OriginCountry: strings.ToUpper(strings.TrimSpace(it.OriginCountry)),
			TariffNumber:  cleanTariff(it.TariffNumber),
		}
		got[item.LineItemID] += item.Quantity
		if item.Description == "" {
			add(field+".description", "Describe the item.")
		}
		if item.Quantity <= 0 {
			add(field+".quantity", "Enter a quantity above 0.")
		}
		if !positiveDecimal(item.NetWeight) {
			add(field+".net_weight", "Enter the weight of these items.")
		}
		if !massUnit(item.MassUnit) {
			add(field+".mass_unit", "Choose g, kg, lb or oz.")
		}
		value, err := strconv.ParseFloat(item.ValueAmount, 64)
		if err != nil || !positiveDecimal(item.ValueAmount) {
			add(field+".value_amount", "Enter the value of these items.")
		}
		if !currencyCode.MatchString(item.ValueCurrency) {
			add(field+".value_currency", "Enter a 3-letter currency.")
		}
		if !countryPattern.MatchString(item.OriginCountry) {
			add(field+".origin_country", "Choose where the item was made.")
		}
		switch {
		case item.TariffNumber != "" && !tariffPattern.MatchString(item.TariffNumber):
			add(field+".tariff_number", "Enter 6 to 10 digits.")
		case item.TariffNumber == "" && euDestination:
			add(field+".tariff_number", "Shipments to the EU need an HS code for each item.")
		}
		if item.ValueCurrency != "USD" {
			usdOnly = false
		}
		kind := item.TariffNumber
		if kind == "" {
			kind = fmt.Sprintf("line-%d", item.LineItemID)
		}
		valueByKind[kind] += value
		out.Items = append(out.Items, item)
	}
	if len(in.Items) == 0 {
		add("customs.items", "Add the items in the parcel.")
	} else {
		match := len(got) == len(want)
		for id, q := range want {
			if got[id] != q {
				match = false
			}
		}
		if !match {
			add("customs.items", "Customs lines must match the items and quantities in the parcel.")
		}
	}
	if usExport && usdOnly && out.EELPFC != "AES_ITN" && !(out.EELPFC == "NOEEI_30_36" && strings.ToUpper(to) == "CA") {
		for _, v := range valueByKind {
			if v > 2500 {
				add("customs.eel_pfc", "Items of one kind worth over 2,500 USD need an AES filing. Choose AES ITN and enter the ITN.")
				break
			}
		}
	}
	return out, problems
}

type Line struct {
	LineItemID int64 `json:"line_id"`
	Quantity   int   `json:"quantity"`
}

type customsIssue struct{ Field, Message string }

var countryPattern = regexp.MustCompile("^[A-Z]{2}$")

func CustomsForShipment(in *Customs, items []Line, from, to string) (*Customs, error) {
	if shipmentScope(from, to) != scopeInternational {
		return nil, nil
	}
	if in == nil {
		return nil, errors.New("An international shipment requires a customs declaration")
	}
	out, issues := validateCustoms(*in, items, from, to)
	if len(issues) > 0 {
		return nil, errors.New(issues[0].Message)
	}
	return &out, nil
}

func trimText(s string, max int) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > max {
		return string(r[:max])
	}
	return s
}

func positiveDecimal(raw string) bool {
	v, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	return err == nil && v > 0 && v < 1e7
}

func massUnit(u string) bool { return u == "g" || u == "kg" || u == "lb" || u == "oz" }
