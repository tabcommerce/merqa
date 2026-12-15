package markets

import (
	"slices"
	"testing"

	"github.com/google/uuid"

	"tabcommerce.io/domain/storefront"
	"tabcommerce.io/domain/storefront/data"
)

func TestReadinessDirectory(t *testing.T) {
	m := data.Market{ID: "eu", Domain: "eu.test", Languages: []string{"fr", "de"}, Paths: []data.MarketPath{{Locale: "fr", Prefix: "/eu"}, {Locale: "de", Prefix: "/eu/de"}}}
	dir := data.MarketDirectory{Markets: []data.Market{m}}
	for _, tc := range []struct {
		hosts []string
		want  string
	}{{[]string{"eu.test"}, "ok"}, {nil, "warning"}} {
		if c := directoryReadiness(storefront.WithVerifiedMarketDomains(&dir, tc.hosts), m); c.State != tc.want {
			t.Fatalf("hosts %v: %+v", tc.hosts, c)
		}
	}
	dir.Markets[0].Paths = dir.Markets[0].Paths[:1]
	if c := directoryReadiness(&dir, m); c.State != "blocking" || len(c.Locales) != 1 || c.Locales[0] != "de" {
		t.Fatal(c)
	}
}

func TestReadinessTranslationLocales(t *testing.T) {
	states := map[string]string{"fr_FR": "warning", "es_ES": "ok"}
	for _, tc := range []struct {
		locales  []string
		want     string
		affected []string
	}{
		{[]string{"en_US", "es_ES"}, "ok", nil},
		{[]string{"en_US", "fr_FR"}, "warning", []string{"fr_FR"}},
		{[]string{"it_IT", "fr_FR"}, "unknown", []string{"it_IT", "fr_FR"}},
	} {
		c := translationsCheck("en_US", tc.locales, uuid.Nil, states)
		if c.State != tc.want || !slices.Equal(c.Locales, tc.affected) {
			t.Fatalf("locales %v: %+v", tc.locales, c)
		}
	}
}
