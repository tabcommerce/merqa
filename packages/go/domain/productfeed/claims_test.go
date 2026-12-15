package productfeed

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"tabcommerce.io/domain/merchantfeed"
)

func TestFeedClaimCandidates(t *testing.T) {
	parent := ClaimFacts{ID: 7, SKU: "  Sock  Red ", Meta: map[string]string{"ad": " A   B "}}
	item := ClaimFacts{ID: 8, ParentID: 7, Meta: map[string]string{"ad": ""}}
	for _, tc := range []struct {
		rule merchantfeed.OfferRule
		want string
	}{
		{merchantfeed.DefaultOfferRule, "8"},
		{merchantfeed.OfferRule{Base: "id", Prefix: "gla_"}, "gla_8"},
		{merchantfeed.OfferRule{Base: "sku"}, "Sock Red"},
		{merchantfeed.OfferRule{Base: "sku_or_id"}, "Sock Red"},
		{merchantfeed.OfferRule{Base: "sku_and_id"}, "Sock Red_8"},
		{merchantfeed.OfferRule{Base: "meta", Key: "ad", Inherit: true}, "A B"},
		{merchantfeed.OfferRule{Base: "meta", Key: "ad"}, "8"},
	} {
		c, err := ClaimCandidate(tc.rule, item, &parent)
		if err != nil || c.Preferred != tc.want || c.OwnerID != 8 {
			t.Fatalf("%+v: %+v %v", tc.rule, c, err)
		}
	}
	for _, sku := range []string{"merqa-fallback-2", "MERQA-FALLBACK-8", strings.Repeat("a", 51), "x\x01y"} {
		c, err := ClaimCandidate(merchantfeed.OfferRule{Base: "sku"}, ClaimFacts{ID: 8, SKU: sku}, nil)
		if err != nil || c.Preferred != "8" {
			t.Fatalf("%q: %+v %v", sku, c, err)
		}
	}
	legacy, _ := KnownRule("facebook_legacy")
	c, err := ClaimCandidate(legacy, ClaimFacts{ID: 8}, nil)
	if err != nil || c.Preferred != "wc_post_id_8" {
		t.Fatalf("empty legacy SKU: %+v %v", c, err)
	}
	if _, err := ClaimCandidate(merchantfeed.OfferRule{Base: "meta", Key: "not_mirrored"}, item, &parent); err == nil {
		t.Fatal("unprojected metadata silently treated as a cleared field")
	}
	if _, err := ClaimCandidate(merchantfeed.OfferRule{Base: "sku"}, item, &ClaimFacts{ID: 3, SKU: "wrong"}); err == nil {
		t.Fatal("unrelated parent supplied inherited SKU")
	}
}

func TestFeedClaimsOnlyRetireConfirmedObsoleteOwners(t *testing.T) {
	old := Claim{Candidate: Candidate{42, "8"}, OfferID: "8"}
	page := []Candidate{{8, "8"}, {99, "8"}}
	plan, err := AllocateClaims(page, []Claim{old}, nil)
	if err != nil || len(plan.Release) != 0 || plan.Offers[8] != "merqa-fallback-8" || plan.Offers[99] != "99" {
		t.Fatalf("unknown owner evicted: %+v %v", plan, err)
	}
	// A new generation and different page order do not drift either existing ID.
	retry, err := AllocateClaims([]Candidate{page[1], page[0]}, append(plan.Insert, old), nil)
	if err != nil || len(retry.Release)+len(retry.Insert) != 0 || retry.Offers[8] != plan.Offers[8] || retry.Offers[99] != plan.Offers[99] {
		t.Fatalf("retry: %+v %v", retry, err)
	}
	for _, now := range []string{"", "new-sku"} {
		p, err := AllocateClaims(page, []Claim{old}, map[int64]string{42: now})
		if err != nil || len(p.Release) != 1 || p.Release[0] != old || p.Offers[8] != "8" || p.Offers[99] != "99" {
			t.Fatalf("confirmed old owner (%q): %+v %v", now, p, err)
		}
	}
}

func TestFeedClaimRetryAfterReclaimChain(t *testing.T) {
	// 9 disappears; 1 gets blue back, freeing the old fallback "1". A
	// second visit to this unchanged page must not produce different RSS.
	old := []Claim{{Candidate{9, "blue"}, "blue"}, {Candidate{1, "blue"}, "1"}, {Candidate{2, "1"}, "2"}}
	page := []Candidate{{2, "1"}, {1, "blue"}}
	p, err := AllocateClaims(page, old, map[int64]string{9: ""})
	if err != nil {
		t.Fatal(err)
	}
	var after []Claim
	for _, r := range old {
		if !slices.Contains(p.Release, r) {
			after = append(after, r)
		}
	}
	after = append(after, p.Insert...)
	retry, err := AllocateClaims(page, after, nil)
	if err != nil || !maps.Equal(p.Offers, retry.Offers) || len(retry.Insert)+len(retry.Release) > 0 {
		t.Fatalf("unstable: %+v then %+v: %v", p, retry, err)
	}
}
