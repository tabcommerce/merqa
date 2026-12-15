package notifications

import (
	"slices"
	"strings"
)

// BaseLanguage maps WordPress locales to the language key shared by regional variants.
func BaseLanguage(locale string) string {
	base, _, _ := strings.Cut(strings.ToLower(strings.ReplaceAll(locale, "_", "-")), "-")
	if len(base) < 2 || len(base) > 3 {
		return ""
	}
	for _, r := range base {
		if r < 'a' || r > 'z' {
			return ""
		}
	}
	return base
}

type Source struct {
	Kind           string
	Language       string
	BuiltIn        bool
	FallbackReason string
}

// ChooseOrderEmail selects from the two languages in priority order. A delivery
// can exclude a built-in that failed to render with its order's variables.
func ChooseOrderEmail(key, lang, defaultLang string, texts map[string]EmailTemplate, live EmailTemplate, emails *OrderEmails, failedBuiltIns ...string) (EmailTemplate, Source) {
	defaultLang = BaseLanguage(defaultLang)
	if defaultLang == "" {
		defaultLang = "en"
	}
	lang = BaseLanguage(lang)
	if lang == "" {
		lang = defaultLang
	}
	reason := ""
	candidates := []string{lang}
	if defaultLang != lang {
		candidates = append(candidates, defaultLang)
	}
	for i, requested := range candidates {
		for _, l := range orderEmailLanguages(requested) {
			t, own := texts[l]
			if !own && l == defaultLang && Customized(live) {
				t, own = live, true
			}
			kind := "default_language"
			if own {
				if l == lang {
					kind = "own"
				} else if i == 0 {
					kind = "language_fallback"
				}
				t.Enabled = live.Enabled
				return t, Source{Kind: kind, Language: l, FallbackReason: reason}
			}
			if _, shipped := emails.languages[l]; !shipped || slices.Contains(failedBuiltIns, l) {
				continue
			}
			t, err := emails.Template(l, key)
			if err != nil {
				reason = "order_email_catalog_fallback"
				continue
			}
			if i == 0 {
				kind = "built_in"
			}
			t.Enabled = live.Enabled
			return t, Source{Kind: kind, Language: l, BuiltIn: true, FallbackReason: reason}
		}
	}
	en, _ := Default(key)
	en.Enabled = live.Enabled
	return en, Source{Kind: "english", Language: "en", BuiltIn: true, FallbackReason: reason}
}

// TemplateLanguage describes the same resolved draft for display, preview and test.
type TemplateLanguage struct {
	Language   string        `json:"language"`
	Default    bool          `json:"default"`
	BuiltIn    bool          `json:"built_in"`
	Customized bool          `json:"customized"`
	Uses       *string       `json:"uses" nullable:"true"`
	Template   EmailTemplate `json:"template"`
}

func OrderEmailEditor(lang, defaultLang string, texts map[string]EmailTemplate, live EmailTemplate, emails *OrderEmails) TemplateLanguage {
	template, source := ChooseOrderEmail(live.Key, lang, defaultLang, texts, live, emails)
	item := TemplateLanguage{Language: lang, Default: lang == defaultLang, BuiltIn: emails.Language(lang) != "", Customized: source.Kind == "own", Template: template}
	if source.Language != lang {
		item.Uses = &source.Language
	}
	return item
}

// LiveOrderEmail restores the unsaved default for revision zero.
func LiveOrderEmail(key string, revision int64, enabled bool, subject, html string) EmailTemplate {
	if revision == 0 {
		template, _ := Default(key)
		return template
	}
	return EmailTemplate{Key: key, Enabled: enabled, Subject: subject, HTML: html}
}
