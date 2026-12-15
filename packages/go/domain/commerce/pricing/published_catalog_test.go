package pricing

import (
	"testing"
	"time"
)

func TestPublishedOfferUsesCurrentMarketAndScheduledNativePrice(t *testing.T) {
	p, err := DecodeCatalogPolicy([]byte(`[{"id":"us","currency":"USD","currency_decimals":2,"rate":"1","rounding":"none","active":true,"primary":true}]`), []byte("[]"), []byte("{}"))
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		at      int64
		want    int64
		compare bool
	}{{99, 2000, false}, {100, 1500, true}, {201, 2000, false}} {
		base, err := ResolveBaseOffer(time.Unix(test.at, 0), "20", "15", "20", 100, 200)
		if err != nil {
			t.Fatal(err)
		}
		offer, err := p.PublishedOffer("us", 1, 0, base, "20")
		if err != nil || !offer.Visible || offer.UnitMinor != test.want || (offer.CompareAt != nil) != test.compare {
			t.Fatalf("%d: %+v %v", test.at, offer, err)
		}
	}
}
