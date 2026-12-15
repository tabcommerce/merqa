package words

import (
	"maps"
	"regexp"
	"slices"
	"testing"
)

var verb = regexp.MustCompile(`%(\[\d\])?[a-z]`)

// A sentence added in one language only would leave the others in English without anyone noticing.
func TestEveryLanguageSaysEverySentence(t *testing.T) {
	if len(catalogs) != 13 {
		t.Fatalf("languages = %v", slices.Sorted(maps.Keys(catalogs)))
	}
	want := slices.Sorted(maps.Keys(catalogs["de"]))
	for language, catalog := range catalogs {
		if got := slices.Sorted(maps.Keys(catalog)); !slices.Equal(got, want) {
			t.Errorf("%s says other sentences than de", language)
		}
		for english, said := range catalog {
			a, b := verb.FindAllString(english, -1), verb.FindAllString(said, -1)
			slices.Sort(a)
			slices.Sort(b)
			if said == "" || !slices.Equal(a, b) {
				t.Errorf("%s: %q says %q", language, english, said)
			}
		}
	}
}

func TestSay(t *testing.T) {
	const left = "Only %[2]d of %[1]s are left; your cart was updated."
	for _, c := range []struct{ locale, want string }{
		{"de_DE", "Von 100% Wolle sind nur noch 2 verfügbar. Dein Warenkorb wurde angepasst."},
		{"de", "Von 100% Wolle sind nur noch 2 verfügbar. Dein Warenkorb wurde angepasst."},
		{"zh-CN", "100% Wolle 仅剩 2 件，购物车已更新。"},
		{"ja", "Only 2 of 100% Wolle are left; your cart was updated."},
		{"", "Only 2 of 100% Wolle are left; your cart was updated."},
	} {
		if got := Say(c.locale, left, "100% Wolle", 2); got != c.want {
			t.Errorf("Say(%q) = %q, want %q", c.locale, got, c.want)
		}
	}
	if got := Say("de_DE", "A sentence nobody translated."); got != "A sentence nobody translated." {
		t.Errorf("unknown sentence = %q", got)
	}
}
