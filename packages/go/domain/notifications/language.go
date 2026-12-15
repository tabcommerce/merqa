package notifications

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sync"

	"tabcommerce.io/domain/notifications/catalog"
)

// LocalizedOrderTemplate covers customer order mail, the customer sign-in code and the store owner’s new-order
// notice.
func LocalizedOrderTemplate(key string) bool {
	switch key {
	case "customer_code", "new_order", "customer_cancelled_order", "customer_failed_order", "customer_on_hold_order", "customer_processing_order", "customer_completed_order", "customer_refunded_order", "customer_invoice", "customer_note", "customer_fulfillment_created", "customer_fulfillment_updated", "customer_fulfillment_deleted", "customer_withdrawal":
		return true
	}
	return false
}

type templateLoaders map[string]func() (EmailTemplate, error)

// Publish a fixed index. First use compiles one lexicon per language and
// caches both the assembled template and any error for that key alone.
func newTemplateLoaders(lang string, phrases catalog.Phrases) templateLoaders {
	lexicon := sync.OnceValue(func() catalog.Lexicon { return catalog.Compile(phrases) })
	loaders := make(templateLoaders)
	for _, key := range keys {
		if lang != "en" && !LocalizedOrderTemplate(key) {
			continue
		}
		loaders[key] = sync.OnceValues(func() (EmailTemplate, error) {
			t, err := assemble(key, lang, lexicon())
			if err == nil && lang != "en" {
				err = Validate(t)
			}
			return t, err
		})
	}
	return loaders
}

type OrderEmails struct {
	languages map[string]templateLoaders
}

func NewOrderEmails(languages map[string]catalog.Phrases) *OrderEmails {
	out := &OrderEmails{languages: map[string]templateLoaders{"en": nil}}
	for lang, phrases := range languages {
		if lang != "en" {
			out.languages[lang] = newTemplateLoaders(lang, phrases)
		}
	}
	return out
}

var ShippedOrderEmails = NewOrderEmails(catalog.Shipped)

// Order emails use the same Bokmål fallback as the Base storefront.
func orderEmailLanguages(base string) []string {
	if base == "nn" || base == "no" {
		return []string{base, "nb"}
	}
	return []string{base}
}

// Language returns the shipped language of a Woo locale, or empty.
func (o *OrderEmails) Language(locale string) string {
	for _, lang := range orderEmailLanguages(BaseLanguage(locale)) {
		if _, ok := o.languages[lang]; ok {
			return lang
		}
	}
	return ""
}

func (o *OrderEmails) Template(lang, key string) (EmailTemplate, error) {
	if lang == "en" {
		if en, ok := Default(key); ok {
			return en, nil
		}
	}
	if load, ok := o.languages[lang][key]; ok {
		return load()
	}
	return EmailTemplate{}, fmt.Errorf("missing order email %s/%s", lang, key)
}

// Customized ignores enabled and compares the whole subject/body pair. Old
// built-ins were persisted on ordinary saves (including a switch-only edit).
func Customized(t EmailTemplate) bool {
	current, _ := Default(t.Key)
	if t.Subject == current.Subject && t.HTML == current.HTML {
		return false
	}
	if !LocalizedOrderTemplate(t.Key) {
		return true
	}
	sum := sha256.Sum256([]byte(t.Subject + "\x00" + t.HTML))
	return !historicalEnglish[t.Key][hex.EncodeToString(sum[:])]
}
