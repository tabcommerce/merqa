package productfeed

import (
	"crypto/sha256"
	"encoding/hex"

	"tabcommerce.io/domain/merchantfeed"
)

// Rules contains only explicit choices. The empty key is the store default.
type Rules map[string]merchantfeed.OfferRule

func (r Rules) Effective(destination string) merchantfeed.OfferRule {
	if rule, ok := r[destination]; ok {
		return rule
	}
	if rule, ok := r[""]; ok {
		return rule
	}
	return merchantfeed.DefaultOfferRule
}

// RuleKey leaves pre-migration file keys intact for Woo's built-in IDs.
func RuleKey(rule merchantfeed.OfferRule) string {
	if rule.Default() {
		return ""
	}
	sum := sha256.Sum256([]byte(rule.Ident()))
	return hex.EncodeToString(sum[:])
}

func (r Rules) EventRules() Rules {
	out := Rules{}
	for _, destination := range []string{"google", "meta"} {
		if rule := r.Effective(destination); !rule.Default() {
			out[destination] = rule
		}
	}
	return out
}

// Known choices are trusted presets. Custom fields and arbitrary affixes come only from a signed import.
func KnownRule(kind string) (merchantfeed.OfferRule, bool) {
	r, ok := map[string]merchantfeed.OfferRule{
		"woo_id": {Base: "id"}, "sku": {Base: "sku"}, "gla_id": {Base: "id", Prefix: "gla_"},
		"sku_or_id": {Base: "sku_or_id"}, "sku_and_id": {Base: "sku_and_id"},
		"gpf_id": {Base: "id", Prefix: "woocommerce_gpf_"}, "wc_post_id": {Base: "id", Prefix: "wc_post_id_"},
		"facebook_legacy": {Base: "sku_and_id", FallbackPrefix: "wc_post_id_"},
	}[kind]
	return r, ok
}
