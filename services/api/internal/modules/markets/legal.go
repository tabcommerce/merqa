package markets

import (
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The checkout's legal settings of a market (checkout-legal.md): what may be stored, and what applies to
// a market that stores nothing (the regional default of the countries its storefront sells to).

// orderButtonLabels are the order button's wording where an order obliges the customer to pay.
var orderButtonLabels = map[string]string{
	"bg": "поръчка със задължение за плащане", "cs": "objednávka zavazující k platbě", "da": "ordre med betalingsforpligtelse",
	"de": "zahlungspflichtig bestellen", "el": "παραγγελία με υποχρέωση πληρωμής", "en": "order with obligation to pay",
	"es": "pedido con obligación de pago", "et": "tellimus koos maksekohustusega", "fi": "tilaukseen liittyy maksuvelvollisuus",
	"fr": "commande avec obligation de paiement", "ga": "ordú le hoibleagáid íocaíochta", "hr": "narudžba s obvezom plaćanja",
	"hu": "fizetési kötelezettséggel járó megrendelés", "is": "pöntun og skuldbinding um greiðslu", "it": "ordine con obbligo di pagare",
	"lt": "užsakymas su mokėjimo pareiga", "lv": "pasūtījums ar pienākumu maksāt", "mt": "ordni b'obbligu ta’ pagament",
	"nb": "bestilling med forpliktelse til å betale", "nl": "bestelling met betalingsverplichting", "no": "bestilling med forpliktelse til å betale",
	"pl": "zamówienie z obowiązkiem zapłaty", "pt": "encomenda com obrigação de pagar", "ro": "comandă ce implică o obligație de plată",
	"sk": "objednávka s povinnosťou platby", "sl": "naročilo z obveznostjo plačila", "sv": "beställning förenad med betalningsskyldighet",
}

// buttonCountries are the destinations where the order button and the policy summary are on by default.
var buttonCountries = strings.Fields("AT BE BG CH CY CZ DE DK EE ES FI FR GR HR HU IE IS IT LI LT LU LV MT NL NO PL PT RO SE SI SK")

// eea are the countries whose regional disclosures are on by default.
var eea = strings.Fields("AT BE BG HR CY CZ DK EE FI FR DE GR HU IE IT LV LT LU MT NL PL PT RO SK SI ES SE IS LI NO")

var policyTypes = []string{"terms", "privacy", "returns", "shipping"}

var acknowledgementID = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,39}$`)

// plainText: a non-blank text of at most limit characters without markup or control characters.
func plainText(text string, limit int) bool {
	if strings.TrimSpace(text) == "" || utf8.RuneCountInString(text) > limit {
		return false
	}
	return !strings.ContainsFunc(text, func(r rune) bool { return r == '<' || r == '>' || unicode.Is(unicode.C, r) })
}

func validTranslations(values map[string]string, limit int) bool {
	if len(values) > 20 {
		return false
	}
	for locale, text := range values {
		if !marketLocale.MatchString(locale) || !plainText(text, limit) {
			return false
		}
	}
	return true
}

func validPolicyTypes(types []string) bool {
	if len(types) > len(policyTypes) {
		return false
	}
	seen := map[string]bool{}
	for _, kind := range types {
		if !slices.Contains(policyTypes, kind) || seen[kind] {
			return false
		}
		seen[kind] = true
	}
	return true
}

func validButton(b CheckoutButton) bool { return validTranslations(b.Labels, 100) }

func validBoxes(boxes []CheckoutAcknowledgementDefinition) bool {
	if len(boxes) > 10 {
		return false
	}
	seen := map[string]bool{}
	for _, box := range boxes {
		if !acknowledgementID.MatchString(box.ID) || seen[box.ID] {
			return false
		}
		seen[box.ID] = true
		if !plainText(box.Text, 500) || !validTranslations(box.Translations, 500) || !validPolicyTypes(box.Policies) {
			return false
		}
	}
	return true
}

func validPolicies(p CheckoutPolicies) bool {
	return (p.Links == nil || validPolicyTypes(*p.Links)) && validTranslations(p.Introductions, 500)
}

func validModes(modes map[string]string) bool {
	for kind, mode := range modes {
		if !slices.Contains(policyTypes, kind) || (mode != "text" && mode != "link" && mode != "omit") {
			return false
		}
	}
	return true
}

func validConfirmation(p ConfirmationPolicies) bool {
	if !validModes(p.Default) || len(p.Locales) > 20 {
		return false
	}
	for locale, modes := range p.Locales {
		if !marketLocale.MatchString(locale) || !validModes(modes) {
			return false
		}
	}
	return true
}

func validShippingText(values map[string]string) bool {
	if len(values) > 10 {
		return false
	}
	for locale, text := range values {
		if !marketLocale.MatchString(locale) || utf8.RuneCountInString(text) > 160 || strings.TrimSpace(text) == "" || strings.ContainsAny(text, "<>\r\n") {
			return false
		}
	}
	return true
}

// book is a resolved list with the answers the read rules ask for repeatedly.
type book struct {
	rows         []row
	byID         map[string]row
	storefronts  map[string]string
	destinations map[string][]string
	covered      map[string][]string
}

func newBook(rows []row) *book {
	return &book{rows: rows, byID: index(rows), storefronts: map[string]string{}, destinations: map[string][]string{}, covered: map[string][]string{}}
}

func (b *book) storefrontOf(id string) string {
	if found, ok := b.storefronts[id]; ok {
		return found
	}
	found := storefrontID(b.rows, id)
	b.storefronts[id] = found
	return found
}

func (b *book) destinationsOf(code string) []string {
	if found, ok := b.destinations[code]; ok {
		return found
	}
	country, state := region(code)
	found := destinationMarkets(b.rows, country, state)
	b.destinations[code] = found
	return found
}

func (b *book) coveredBy(storefront string) []string {
	if found, ok := b.covered[storefront]; ok {
		return found
	}
	found := coveredCountries(b.rows, storefront)
	b.covered[storefront] = found
	return found
}

// regional is a market's regional setting: its own choice, else whether any destination it serves has the
// setting on, by that destination market's choice or by the region's default (a country of defaults). A
// storefront serves the destinations of the markets below it; any other market only its own members.
func (b *book) regional(m row, choice func(row) *bool, defaults []string) bool {
	if own := choice(m); own != nil {
		return *own
	}
	storefront := m.storefront()
	for _, member := range b.rows {
		if !member.Active {
			continue
		}
		if member.ID != m.ID && (!storefront || b.storefrontOf(member.ID) != m.ID) {
			continue
		}
		for _, code := range member.Countries {
			country, _ := region(code)
			if !storefront {
				if slices.Contains(defaults, country) {
					return true
				}
				continue
			}
			for _, id := range b.destinationsOf(code) {
				if b.storefrontOf(id) != m.ID {
					continue
				}
				if override := choice(b.byID[id]); override != nil {
					if *override {
						return true
					}
				} else if slices.Contains(defaults, country) {
					return true
				}
			}
		}
	}
	return false
}

// consentRequired: the market asks for consent before optional tracking. A market without countries does.
func (b *book) consentRequired(m row) bool {
	choice := func(r row) *bool {
		if r.ConsentMode == "" {
			return nil
		}
		required := r.ConsentMode == "required"
		return &required
	}
	if choice(m) == nil && len(m.Countries) == 0 {
		return true
	}
	return b.regional(m, choice, append(slices.Clone(eea), "CH", "GB"))
}

// europeanDestinations: the market sells to a country where the order button and policy summary are due.
func (b *book) europeanDestinations(m row) bool {
	countries := []string{}
	if m.storefront() {
		countries = b.coveredBy(m.ID)
	} else {
		for _, code := range m.Countries {
			country, _ := region(code)
			countries = append(countries, country)
		}
	}
	return slices.ContainsFunc(countries, func(c string) bool { return slices.Contains(buttonCountries, c) })
}

// baseLanguage is a locale's language: fr of fr_FR.
func baseLanguage(locale string) string {
	base, _, _ := strings.Cut(locale, "_")
	return base
}

func (b *book) checkoutButton(m row) *CheckoutButton {
	var settings CheckoutButton
	if m.CheckoutButton != nil {
		settings = *m.CheckoutButton
	}
	enabled := b.europeanDestinations(m)
	if settings.Enabled != nil {
		enabled = *settings.Enabled
	}
	labels := map[string]string{}
	for _, locale := range m.Languages {
		labels[locale] = orderButtonLabels["en"]
		for _, candidate := range []string{settings.Labels[locale], settings.Labels[baseLanguage(locale)], orderButtonLabels[baseLanguage(locale)]} {
			if candidate != "" {
				labels[locale] = candidate
				break
			}
		}
	}
	return &CheckoutButton{Enabled: &enabled, Labels: labels}
}

func (b *book) checkoutPolicies(m row) *CheckoutPolicies {
	var settings CheckoutPolicies
	if m.CheckoutPolicies != nil {
		settings = *m.CheckoutPolicies
	}
	european := b.europeanDestinations(m)
	links := []string{}
	if european {
		links = []string{"terms", "returns", "privacy"}
	}
	if settings.Links != nil {
		links = *settings.Links
	}
	summary := european
	if settings.ShowSummary != nil {
		summary = *settings.ShowSummary
	}
	out := &CheckoutPolicies{Links: &links, ShowSummary: &summary, Introductions: map[string]string{}}
	for _, locale := range m.Languages {
		text, ok := settings.Introductions[locale]
		if !ok {
			text = settings.Introductions[baseLanguage(locale)]
		}
		out.Introductions[locale] = text
	}
	return out
}

func (b *book) confirmationPolicies(m row) *ConfirmationPolicies {
	var settings ConfirmationPolicies
	if m.ConfirmationPolicies != nil {
		settings = *m.ConfirmationPolicies
	}
	base := map[string]string{}
	for _, kind := range policyTypes {
		base[kind] = "omit"
	}
	if b.europeanDestinations(m) {
		base["terms"], base["returns"] = "text", "text"
	}
	maps.Copy(base, settings.Default)
	out := &ConfirmationPolicies{Default: base, Locales: map[string]map[string]string{}}
	for _, locale := range m.Languages {
		modes := maps.Clone(base)
		maps.Copy(modes, settings.Locales[baseLanguage(locale)])
		maps.Copy(modes, settings.Locales[locale])
		out.Locales[locale] = modes
	}
	return out
}
