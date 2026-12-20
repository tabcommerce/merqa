package storefront

import (
	"html/template"
	"strings"

	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/themeproto/settings"
)

type policyDocument struct {
	Type, Title, URL string
	Body             template.HTML
}

// Content and translations can contain arbitrary page markup. Only the
// checkout rich text allowlist may cross into the trusted payment shell.
func checkoutDocuments(policies []data.Policy) []policyDocument {
	docs := make([]policyDocument, 0, len(policies))
	for _, p := range policies {
		body := settings.SanitizeCheckoutPolicyHTML(p.ContentHTML)
		docs = append(docs, policyDocument{Type: p.Type, Title: p.Title, URL: p.URL, Body: template.HTML(body)})
	}
	return docs
}

type footerWords struct {
	policies, close, selectLabel string
}

// The shell renders before checkout scripts load. Existing themes may not
// provide the three checkout labels, even when the rest of the page is translated.
var footerLabels = map[string]footerWords{
	"ar": {"الشروط والسياسات", "إغلاق", "السياسة"},
	"cs": {"Podmínky a zásady", "Zavřít", "Zásady"},
	"da": {"Vilkår og politikker", "Luk", "Politik"},
	"de": {"Bedingungen und Richtlinien", "Schließen", "Richtlinie"},
	"en": {"Terms and policies", "Close", "Policy"},
	"es": {"Términos y políticas", "Cerrar", "Política"},
	"fi": {"Ehdot ja käytännöt", "Sulje", "Käytäntö"},
	"fr": {"Conditions et politiques", "Fermer", "Politique"},
	"it": {"Termini e condizioni", "Chiudi", "Informativa"},
	"ja": {"利用規約とポリシー", "閉じる", "ポリシー"},
	"nb": {"Vilkår og retningslinjer", "Lukk", "Retningslinjer"},
	"nl": {"Voorwaarden en beleid", "Sluiten", "Beleid"},
	"pl": {"Warunki i zasady", "Zamknij", "Zasady"},
	"pt": {"Termos e políticas", "Fechar", "Política"},
	"sv": {"Villkor och policyer", "Stäng", "Policy"},
	"zh": {"条款与政策", "关闭", "政策"},
}

func checkoutFooterWords(locale string) footerWords {
	lang, _, _ := strings.Cut(strings.ToLower(locale), "-")
	lang, _, _ = strings.Cut(lang, "_")
	if lang == "no" || lang == "nn" {
		lang = "nb"
	}
	if labels, ok := footerLabels[lang]; ok {
		return labels
	}
	return footerLabels["en"]
}
