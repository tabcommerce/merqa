package merchantfeed

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// OfferRule is how a store's Google offer IDs are formed (imports.md "The product ID rule"). Merqa's
// default sends a simple product under its Woo product ID and each variation under its variation
// ID. A store that advertised before Merqa can keep the rule its earlier feed plugin used: a
// constant prefix and suffix around the product ID, its SKU, its SKU or else its ID, or a custom
// field. The Bridge applies the rule to live Woo data; per-product values never reach the platform.
type OfferRule struct {
	// Base is id, sku (the product's SKU as WooCommerce shows it: a variation without its own
	// inherits its parent's), sku_or_id (that SKU, else the ID; CTX Feed's sku_id), sku_and_id
	// (SKU, underscore, ID, else the ID; Product Feed PRO's sku_id) or meta (a custom field).
	Base           string `json:"base" enum:"id,sku,sku_or_id,sku_and_id,meta"`
	Prefix         string `json:"prefix"`
	Suffix         string `json:"suffix"`
	FallbackPrefix string `json:"fallback_prefix,omitempty"`
	// Key is the custom field of a meta rule; Inherit makes a variation without a value use its parent's.
	Key     string `json:"key"`
	Inherit bool   `json:"inherit"`
}

var affixPattern = regexp.MustCompile(`^[A-Za-z0-9_.:/-]{0,32}$`)
var keyPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// DefaultOfferRule is Merqa's own rule.
var DefaultOfferRule = OfferRule{Base: "id"}

func (r OfferRule) Valid() bool {
	switch r.Base {
	case "id", "sku", "sku_or_id", "sku_and_id":
		if r.Key != "" || r.Inherit {
			return false
		}
	case "meta":
		if !keyPattern.MatchString(r.Key) {
			return false
		}
	default:
		return false
	}
	return (r.FallbackPrefix == "" || (r.FallbackPrefix == "wc_post_id_" && r.Base == "sku_and_id")) && affixPattern.MatchString(r.Prefix) && affixPattern.MatchString(r.Suffix)
}

// Default reports whether the rule sends exactly the IDs Merqa sends without a rule.
func (r OfferRule) Default() bool { return r == DefaultOfferRule }

// ForID is the offer ID of a product or variation under an ID-based rule.
func (r OfferRule) ForID(id int64) (string, bool) {
	if r.Base != "id" || id <= 0 {
		return "", false
	}
	return NormalizeOfferID(r.Prefix + strconv.FormatInt(id, 10) + r.Suffix)
}

// Ident identifies the rule; a sync cursor restarts when it changes.
func (r OfferRule) Ident() string {
	inherit := "0"
	if r.Inherit {
		inherit = "1"
	}
	id := strings.Join([]string{r.Base, r.Prefix, r.Suffix, r.Key, inherit}, "|")
	if r.FallbackPrefix != "" {
		id += "|" + r.FallbackPrefix
	}
	return id
}

// NormalizeOfferID mirrors how Google stores an offer ID: surrounding whitespace removed and
// inner whitespace runs collapsed to one space. At most 50 characters, no control characters.
func NormalizeOfferID(s string) (string, bool) {
	if !utf8.ValidString(s) {
		return "", false
	}
	var b strings.Builder
	space := false
	for _, r := range s {
		switch {
		case unicode.IsSpace(r):
			space = b.Len() > 0
			continue
		case unicode.IsControl(r) || r == unicode.ReplacementChar:
			return "", false
		}
		if space {
			b.WriteByte(' ')
			space = false
		}
		b.WriteRune(r)
	}
	out := b.String()
	if out == "" || utf8.RuneCountInString(out) > 50 {
		return "", false
	}
	return out, true
}

// ValidOfferID accepts an offer ID already in normalized form.
func ValidOfferID(s string) bool {
	n, ok := NormalizeOfferID(s)
	return ok && n == s
}
