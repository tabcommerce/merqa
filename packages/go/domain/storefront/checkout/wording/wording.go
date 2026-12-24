// Package wording resolves the same checkout and receipt messages for the
// Admin editor and the trusted storefront. No theme is required.
package wording

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"tabcommerce.io/starter"
	"tabcommerce.io/themeproto"
	"tabcommerce.io/themeproto/settings"
)

// Supplement the versioned, built-in Base locale files with system messages
// added after that theme release. All consumers use the resulting catalog.
//
//go:embed supplement.json
var supplement []byte

type catalog struct {
	languages map[string]map[string]string
	keys      map[string]bool
	privacy   map[string]string
}

var messages = sync.OnceValue(func() catalog {
	c := catalog{keys: map[string]bool{}, privacy: map[string]string{}}
	if err := json.Unmarshal(supplement, &c.languages); err != nil {
		panic(err)
	}
	dir, err := starter.LocaleFiles()
	if err != nil {
		panic(err)
	}
	for language, values := range c.languages {
		file := language + ".json"
		switch language {
		case "en":
			file = "en.default.json"
		case "zh":
			file = "zh-CN.json"
		}
		raw, err := fs.ReadFile(dir, file)
		if err != nil {
			panic(err)
		}
		var tree struct {
			Consent struct {
				Policy string `json:"policy"`
			} `json:"consent"`
			Checkout map[string]string `json:"checkout"`
			Receipt  map[string]string `json:"order_received"`
			Customer struct {
				Order map[string]json.RawMessage `json:"order"`
			} `json:"customer"`
		}
		if err := json.Unmarshal(raw, &tree); err != nil {
			panic(fmt.Errorf("%s: %w", file, err))
		}
		c.privacy[language] = tree.Consent.Policy
		for k, v := range tree.Checkout {
			values["checkout."+k] = v
		}
		for k, v := range tree.Receipt {
			values["order_received."+k] = v
		}
		for k, raw := range tree.Customer.Order {
			if customerOrderWord(k) {
				var text string
				if err := json.Unmarshal(raw, &text); err != nil {
					panic(err)
				}
				values["order_received."+k] = text
			}
		}
		values["checkout.policies_close"] = values["checkout.close"]
		for k := range values {
			c.keys[k] = true
		}
	}
	return c
})

func language(code string) string {
	lang, _, _ := strings.Cut(strings.ToLower(strings.ReplaceAll(code, "_", "-")), "-")
	if lang == "no" || lang == "nn" {
		return "nb"
	}
	return lang
}

// Default returns the platform text for a trusted shell without a theme.
func Default(locale, key string) string {
	c := messages()
	if v := c.languages[language(locale)][key]; v != "" {
		return v
	}
	return c.languages["en"][key]
}

// NoticeLabels supplies plain text when a referenced policy is unpublished.
func NoticeLabels(locale string) (privacy, terms string) {
	c := messages()
	lang := language(locale)
	if c.privacy[lang] == "" {
		lang = "en"
	}
	return c.privacy[lang], c.languages[lang]["checkout.purchase_terms"]
}

// Editable excludes platform-controlled payment warnings and agreements
// even if a theme or an imported archive provides its own value.
func Editable(key string) bool {
	if strings.HasPrefix(key, "checkout.test_") || strings.HasPrefix(key, "checkout.purchase_consent") {
		return false
	}
	switch key {
	case "checkout.purchase_test", "checkout.purchase_agree", "checkout.purchase_notice", "checkout.acknowledgement_required":
		return false
	}
	return messages().keys[key]
}

var variable = regexp.MustCompile(`\{\{\s*(\w+)\s*\}\}|\{(\w+)\}`)

// PayTitle fills the only variable of checkout.pay_title using the same two
// placeholder syntaxes as the editor. Treat the order number as literal text.
func PayTitle(text, number string) string {
	return strings.TrimSpace(variable.ReplaceAllStringFunc(text, func(match string) string {
		if strings.TrimSpace(strings.Trim(match, "{}")) == "number" {
			return number
		}
		return match
	}))
}

func arguments(text string) ([]string, bool) {
	if !strings.ContainsAny(text, "{}") {
		return nil, true
	}
	var names []string
	end := 0
	for _, m := range variable.FindAllStringSubmatchIndex(text, -1) {
		if strings.ContainsAny(text[end:m[0]], "{}") {
			return nil, false
		}
		from, to := m[2], m[3]
		if from < 0 {
			from, to = m[4], m[5]
		}
		names = append(names, text[from:to])
		end = m[1]
	}
	slices.Sort(names)
	return names, !strings.ContainsAny(text[end:], "{}")
}

// Valid accepts only plain text with the same variables as the displayed
// baseline. Emptying an override uses a separate explicit clear operation.
func Valid(key, baseline, value string) bool {
	if !Editable(key) || baseline == "" || len(value) > 4096 || !utf8.ValidString(value) || strings.TrimSpace(value) == "" || strings.ContainsAny(value, "<>") || strings.IndexFunc(value, unicode.IsControl) >= 0 {
		return false
	}
	want, ok := arguments(baseline)
	if !ok {
		return false
	}
	got, ok := arguments(value)
	return ok && slices.Equal(want, got)
}

// Resolve returns fresh, dotted checkout.* and order_received.* entries.
// Resolve a whole language before falling back to another: a theme with
// only an English file must not override platform French with English.
func Resolve(ctx context.Context, reader themeproto.Reader, locale, sourceLocale string, overrides, sourceOverrides map[string]string) (map[string]string, error) {
	if reader == nil {
		reader = themeproto.NoopReader{}
	}
	if locale == "" {
		locale = sourceLocale
	}
	c := messages()
	out := maps.Clone(c.languages["en"])
	base, err := settings.LoadLocale(ctx, reader, "")
	if err != nil {
		return nil, err
	}
	themeWords(out, base)
	apply := func(code string, edits map[string]string) error {
		maps.Copy(out, c.languages[language(code)])
		local, err := settings.LoadSelectedLocale(ctx, reader, code)
		if err != nil {
			return err
		}
		themeWords(out, local)
		for key, value := range edits {
			if Valid(key, out[key], value) {
				out[key] = value
			}
		}
		return nil
	}
	if sourceLocale != "" && sourceLocale != locale {
		if err := apply(sourceLocale, sourceOverrides); err != nil {
			return nil, err
		}
	}
	if err := apply(locale, overrides); err != nil {
		return nil, err
	}
	return out, nil
}

func customerOrderWord(name string) bool {
	return strings.HasPrefix(name, "status_") || name == "net_payment"
}

func themeWords(out, local map[string]string) {
	if local["checkout.cart"] == "" && Valid("checkout.cart", out["checkout.cart"], local["cart.title"]) {
		out["checkout.cart"] = local["cart.title"]
	}
	for key, value := range local {
		if name, ok := strings.CutPrefix(key, "customer.order."); ok && customerOrderWord(name) {
			key = "order_received." + name
			if local[key] != "" {
				continue
			}
		}
		if out[key] != value && Valid(key, out[key], value) {
			out[key] = value
		}
	}
}
