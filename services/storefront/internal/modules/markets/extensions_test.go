package markets

import (
	"testing"

	shared "tabcommerce.io/domain/storefront"
)

func TestMarketExtensions(t *testing.T) {
	dir := directory()
	dir.Markets[1].Countries = []string{"DE"}
	dir.Markets[1].Domain = "europe.example.com"
	if got := shared.CanonicalMarketURL(dir, "eu", "/eu/products/tee"); got != "https://europe.example.com/eu/products/tee" {
		t.Fatal(got)
	}
	if got := shared.MarketDomainHome(dir, "europe.example.com"); got != "/eu/" {
		t.Fatal(got)
	}
	for _, path := range []string{"/eu/", "/eu/products/tee", "/fr/"} {
		if shared.RecommendMarket(dir, "DE", path) != nil {
			t.Fatalf("explicit context changed for %s", path)
		}
	}
	r := shared.RecommendMarket(dir, "DE", "/products/tee")
	if r == nil || r.Market != "eu" || r.URL != "https://europe.example.com/eu/" {
		t.Fatalf("recommendation %+v", r)
	}
	if shared.RecommendMarket(dir, "US", "/") != nil || shared.RecommendMarket(dir, "XX", "/") != nil {
		t.Fatal("spurious recommendation")
	}
	safe := shared.WithVerifiedMarketDomains(dir, []string{"other.example.com"})
	if safe.Markets[1].Domain != "" || dir.Markets[1].Domain == "" {
		t.Fatal("authority leaked or cached directory mutated")
	}
	one := PrimaryOnly(dir)
	if shared.RecommendMarket(one, "DE", "/") != nil {
		t.Fatal("edition leak")
	}

}
