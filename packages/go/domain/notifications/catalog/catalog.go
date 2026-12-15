package catalog

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

type Phrase struct {
	ID   string
	Text string
}

// Use an inferred [...]Phrase literal for each catalog. Registering an incomplete
// literal as Phrases fails at compile time, including when English gains a phrase.
type Phrases [len(English)]Phrase

var Shipped = map[string]Phrases{
	"en": English,
	"zh": Chinese,
	"de": German,
	"fr": French,
	"es": Spanish,
	"nl": Dutch,
	"pl": Polish,
	"it": Italian,
	"pt": Portuguese,
	"sv": Swedish,
	"da": Danish,
	"nb": Bokmal,
	"fi": Finnish,
	"cs": Czech,
}

var placeholder = regexp.MustCompile(`\{[a-z_]+\}`)
var marker = regexp.MustCompile(`\[\[([a-z_]+\.[a-z_]+)\]\]`)

func tokens(text string) []string {
	found := placeholder.FindAllString(text, -1)
	slices.Sort(found)
	return found
}

// Compile validates each translation independently so one bad phrase affects
// only the emails that contain it. Catalogs can move but cannot add or drop data.
func Compile(phrases Phrases) Lexicon {
	source := make(map[string]string, len(English))
	for _, p := range English {
		source[p.ID] = p.Text
	}
	out := Lexicon{}
	for _, p := range phrases {
		en, ok := source[p.ID]
		literal := placeholder.ReplaceAllString(p.Text, "")
		if _, duplicate := out[p.ID]; duplicate || !ok || strings.TrimSpace(p.Text) == "" || strings.ContainsAny(literal, "<>{}") || strings.Contains(p.Text, "[[") || !slices.Equal(tokens(p.Text), tokens(en)) {
			out[p.ID] = ""
			continue
		}
		out[p.ID] = p.Text
	}
	return out
}

type Lexicon map[string]string

var substitutions = strings.NewReplacer(
	"{number}", "{{ order.number }}",
	"{order_number}", "{{ order.number | escape }}",
	"{amount}", "{{ order.bank_transfer.amount_formatted | escape }}",
	"{reference}", "{{ order.bank_transfer.reference | escape }}",
	"{refund}", "{{ refund.amount_formatted | escape }}",
	"{emphasized_refund}", `<strong style="color:#18181b;font-weight:600;">{{ refund.amount_formatted | escape }}</strong>`,
	"{discount}", "{{ order.discount_formatted | escape }}",
	"{code}", "{{ code }}",
	"{shop_name}", "{{ shop.name }}",
	"{shop}", "{{ shop.name | escape }}",
)

// Expand runs on a source file before indentation, slot and part expansion.
// Quoted Liquid literals are checked in their original context.
func (l Lexicon) Expand(src string) (string, error) {
	var b strings.Builder
	end := 0
	for _, m := range marker.FindAllStringSubmatchIndex(src, -1) {
		start, stop := m[0], m[1]
		id := src[m[2]:m[3]]
		words := l[id]
		if words == "" {
			return "", fmt.Errorf("missing or invalid order email phrase %s", id)
		}
		if start > 0 && stop < len(src) && (src[start-1] == '\'' || src[start-1] == '"') && src[start-1] == src[stop] && strings.ContainsRune(words, rune(src[stop])) {
			return "", fmt.Errorf("invalid quote in order email phrase %s", id)
		}
		if strings.Contains(words, "{first_name}") {
			greeting := l["greeting.fallback"]
			if greeting == "" || strings.ContainsAny(greeting, "'\\") {
				return "", fmt.Errorf("invalid order email greeting fallback")
			}
			words = strings.ReplaceAll(words, "{first_name}", "{{ customer.first_name | default: '"+greeting+"' | escape }}")
		}
		b.WriteString(src[end:start])
		b.WriteString(substitutions.Replace(words))
		end = stop
	}
	b.WriteString(src[end:])
	return b.String(), nil
}
