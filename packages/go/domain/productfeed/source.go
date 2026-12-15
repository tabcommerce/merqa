package productfeed

import (
	"sort"

	"github.com/google/uuid"
	"tabcommerce.io/domain/merchantfeed"
	"tabcommerce.io/domain/storefront"
	"tabcommerce.io/domain/storefront/data"
)

type Key struct {
	Market   string `json:"market"`
	Language string `json:"language"`
	RuleKey  string `json:"rule_key,omitempty"`
}
type Wanted struct {
	Key
	Origin  string                  `json:"origin"`
	Prefix  string                  `json:"prefix"`
	Version int                     `json:"version"`
	Rule    *merchantfeed.OfferRule `json:"rule,omitempty"`
}

// WantedConfig keeps a destination's current event IDs while its live files are being replaced.
type WantedConfig struct {
	Feeds      []Wanted `json:"feeds"`
	EventRules Rules    `json:"event_rules"`
	Hold       []string `json:"hold_event_rules,omitempty"`
}

func (k Key) Serves(store, link, object uuid.UUID) bool {
	return object == k.ObjectID(store) || (k.RuleKey == "" && (object == uuid.Nil || object == link))
}

// MaxFileBytes caps the complete uncompressed RSS, including framing.
const MaxFileBytes int64 = 768 << 20

type SourceFile struct {
	Key
	GeneratedAt int64  `json:"generated_at"`
	Items       int32  `json:"items"`
	Bytes       int64  `json:"bytes"`
	Digest      string `json:"digest"`
	Duration    int64  `json:"duration"`
	Current     bool   `json:"current"`
	State       string `json:"state"`
	Error       string `json:"error"`
}

func (k Key) ObjectID(store uuid.UUID) uuid.UUID {
	key := k.Market + "\x00" + k.Language
	if k.RuleKey != "" {
		key += "\x00" + k.RuleKey
	}
	return uuid.NewSHA1(store, []byte(key))
}
func WantedList(keys []Key, directory *data.MarketDirectory, host string, public bool, rules ...Rules) []Wanted {
	list := []Wanted{}
	if !public || host == "" {
		return list
	}
	seen := make(map[Key]bool)
	for _, key := range keys {
		sel, ok := storefront.Find(directory, key.Market, key.Language)
		if !ok || seen[key] {
			continue
		}
		seen[key] = true
		spec := Wanted{Key: key, Origin: "https://" + host, Prefix: sel.Prefix, Version: 1}
		if key.RuleKey != "" && len(rules) > 0 {
			for _, r := range rules[0] {
				if RuleKey(r) == key.RuleKey {
					spec.Rule = &r
					break
				}
			}
		}
		list = append(list, spec)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].Market != list[j].Market {
			return list[i].Market < list[j].Market
		}
		if list[i].Language == list[j].Language {
			return list[i].RuleKey < list[j].RuleKey
		}
		return list[i].Language < list[j].Language
	})
	return list
}
