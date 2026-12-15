package storefront

import (
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestStoreConsentPermissions(t *testing.T) {
	now := time.Unix(1800000000, 0)
	store := "9ff62b48-2ba3-4dc7-9c47-d2fedbf2cee1"
	grant := "__Host-merqa_consent=v1." + store + ".11.1800000000"
	for _, c := range []struct {
		header              string
		required, gpc, a, m bool
	}{
		{"", true, false, false, false}, {"merqa_tracking=granted", true, false, false, false},
		{grant, true, false, true, true}, {grant, true, true, false, false},
		// A market that does not ask: allowed until the shopper opts out. Global Privacy Control is an
		// opt-out of marketing there; a choice the shopper made on this store outranks it either way.
		{"", false, false, true, true}, {"", false, true, true, false},
		{"merqa_tracking=granted", false, false, true, true}, {"merqa_tracking=granted", false, true, true, true},
		{"merqa_tracking=denied", false, false, false, false},
		{"__Host-merqa_consent=v1." + store + ".00.1800000000", false, false, false, false},
		{"__Host-merqa_consent=v1." + store + ".10.1800000000", false, false, true, false},
		{"__Host-merqa_consent=v1." + store + ".11.1800000000", false, true, true, true},
		{"__Host-merqa_consent=v1." + store + ".00.1800000000; merqa_tracking=granted", false, false, false, false},
		{"__Host-merqa_consent=v1.other.11.1800000000", false, false, false, false},
		// There a choice does not age out: an opt-out made 463 days or 25 years ago still holds, and so does a grant.
		{"__Host-merqa_consent=v1." + store + ".00.1760000000", false, false, false, false},
		{"__Host-merqa_consent=v1." + store + ".10.1760000000", false, false, true, false},
		{"__Host-merqa_consent=v1." + store + ".10.1000000000", false, false, true, false},
		{"__Host-merqa_consent=v1." + store + ".11.1760000000", false, false, true, true},
		{"merqa_tracking=denied; __Host-merqa_consent=v1." + store + ".00.1760000000", false, false, false, false},
		// A decision dated in the future, or without a date, is not a choice anywhere.
		{"__Host-merqa_consent=v1." + store + ".11.1800000301", false, false, false, false},
		{"__Host-merqa_consent=v1." + store + ".11.0", false, false, false, false},
		{"__Host-merqa_consent=v1." + store + ".11.-5", false, false, false, false},
		{grant + "; " + grant, true, false, false, false}, {"__Host-merqa_consent=v1.other.11.1800000000", true, false, false, false},
		{"__Host-merqa_consent=v1." + store + ".10.1800000000", true, false, true, false},
		{"__Host-merqa_consent=v1." + store + ".01.1800000000", true, false, false, true},
		{"__Host-merqa_consent=v1." + store + ".11.1760000000", true, false, false, false},
	} {
		r := httptest.NewRequest("GET", "https://shop.example/", nil)
		r.Header.Set("Cookie", c.header)
		if c.gpc {
			r.Header.Set("Sec-GPC", "1")
		}
		got := ReadConsent(r, store, c.required, true, now)
		if got.Analytics != c.a || got.Marketing != c.m {
			t.Errorf("%+v => %+v", c, got)
		}
	}
}

// A grant where the market asks is dated: it ends 180 days after the decision. Where the market does not
// ask nothing is dated, so followers such as the checkout's marketing window use their own limit.
func TestConsentExpiryIsDatedOnlyWhereTheMarketAsks(t *testing.T) {
	now := time.Unix(1800000000, 0)
	store := "9ff62b48-2ba3-4dc7-9c47-d2fedbf2cee1"
	day := int64(86400)
	for _, c := range []struct {
		at       int64
		required bool
		m        bool
		expires  int64
	}{
		{now.Unix() - 179*day, true, true, now.Unix() + day},
		{now.Unix() - 180*day, true, false, 0},
		{now.Unix() - 400*day, true, false, 0},
		{now.Unix() - 179*day, false, true, 0},
		{now.Unix() - 180*day, false, true, 0},
		{now.Unix() - 4000*day, false, true, 0},
	} {
		r := httptest.NewRequest("GET", "https://shop.example/", nil)
		r.Header.Set("Cookie", "__Host-merqa_consent=v1."+store+".11."+strconv.FormatInt(c.at, 10))
		if got := ReadConsent(r, store, c.required, true, now); got.Marketing != c.m || got.Expires != c.expires {
			t.Errorf("%+v => %+v", c, got)
		}
	}
}

// The server stores the visitor's own record again, for the period its market gives it.
func TestKeepConsentReissuesOnlyTheVisitorsOwnChoice(t *testing.T) {
	now := time.Unix(1800000000, 0)
	store := "9ff62b48-2ba3-4dc7-9c47-d2fedbf2cee1"
	day := int64(86400)
	at := func(bits string, days int64) string {
		return "v1." + store + "." + bits + "." + strconv.FormatInt(now.Unix()-days*day, 10)
	}
	for _, c := range []struct {
		name, header     string
		required, secure bool
		want             string
	}{
		{"no-ask: an old opt-out for 400 days", "__Host-merqa_consent=" + at("00", 3000), false, true, "__Host-merqa_consent=" + at("00", 3000) + "; Path=/; Max-Age=34560000; Secure; SameSite=Lax"},
		{"no-ask: a fresh grant the same", "__Host-merqa_consent=" + at("11", 0), false, true, "__Host-merqa_consent=" + at("11", 0) + "; Path=/; Max-Age=34560000; Secure; SameSite=Lax"},
		{"no-ask: with the older answer", "__Host-merqa_consent=" + at("10", 5) + "; merqa_tracking=denied", false, true, "__Host-merqa_consent=" + at("10", 5) + "; Path=/; Max-Age=34560000; Secure; SameSite=Lax|merqa_tracking=denied; Path=/; Max-Age=34560000; Secure; SameSite=Lax"},
		{"no-ask: the older answer alone", "merqa_tracking=denied", false, true, "merqa_tracking=denied; Path=/; Max-Age=34560000; Secure; SameSite=Lax"},
		{"no-ask: plain HTTP", "merqa_consent=" + at("00", 200), false, false, "merqa_consent=" + at("00", 200) + "; Path=/; Max-Age=34560000; SameSite=Lax"},
		{"asking: what is left of 180 days", "__Host-merqa_consent=" + at("11", 100), true, true, "__Host-merqa_consent=" + at("11", 100) + "; Path=/; Max-Age=6912000; Secure; SameSite=Lax"},
		{"asking: a refusal the same", "__Host-merqa_consent=" + at("00", 179) + "; merqa_tracking=denied", true, true, "__Host-merqa_consent=" + at("00", 179) + "; Path=/; Max-Age=86400; Secure; SameSite=Lax|merqa_tracking=denied; Path=/; Max-Age=86400; Secure; SameSite=Lax"},
		{"asking: nothing after 180 days", "__Host-merqa_consent=" + at("11", 180), true, true, ""},
		{"asking: the older answer alone is not kept", "merqa_tracking=denied", true, true, ""},
		{"nobody chose", "", false, true, ""},
		{"an unknown older answer", "merqa_tracking=maybe", false, true, ""},
		{"two older answers", "merqa_tracking=denied; merqa_tracking=granted", false, true, ""},
		{"another store", "__Host-merqa_consent=v1.other.00.1800000000; merqa_tracking=denied", false, true, ""},
		{"duplicated", "__Host-merqa_consent=" + at("00", 1) + "; __Host-merqa_consent=" + at("11", 1), false, true, ""},
		{"dated ahead", "__Host-merqa_consent=" + at("00", -1), false, true, ""},
		{"malformed", "__Host-merqa_consent=v1." + store + ".2x.1800000000", false, true, ""},
		{"the other scheme's name", "merqa_consent=" + at("00", 1), false, true, ""},
	} {
		r := httptest.NewRequest("GET", "https://shop.example/", nil)
		r.Header.Set("Cookie", c.header)
		var got []string
		for _, k := range KeepConsent(r, store, c.required, c.secure, now) {
			got = append(got, k.String())
		}
		if strings.Join(got, "|") != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.name, strings.Join(got, "|"), c.want)
		}
	}
}
