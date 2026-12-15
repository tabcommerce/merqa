package sessions

import (
	"encoding/json"
	"os"
	"testing"
)

func TestChannelClassification(t *testing.T) {
	for _, tc := range []struct {
		name                     string
		referrer, source, medium string
		wantChannel, wantSource  string
	}{
		{"nothing is direct", "", "", "", "direct", ""},
		{"search engine referrer", "www.google.com", "", "", "organic_search", "google.com"},
		{"country search domain", "www.google.co.uk", "", "", "organic_search", "google.co.uk"},
		{"other search engines", "duckduckgo.com", "", "", "organic_search", "duckduckgo.com"},
		{"bing", "www.bing.com", "", "", "organic_search", "bing.com"},
		{"organic medium", "", "newsletter-x", "organic", "organic_search", "newsletter-x"},
		{"social referrer", "l.facebook.com", "", "", "organic_social", "l.facebook.com"},
		{"short social link", "t.co", "", "", "organic_social", "t.co"},
		{"instagram", "www.instagram.com", "", "", "organic_social", "instagram.com"},
		{"social medium", "", "Pinterest", "social", "organic_social", "pinterest"},
		{"sm medium", "", "fb", "sm", "organic_social", "fb"},
		{"webmail referrer", "mail.google.com", "", "", "email", "mail.google.com"},
		{"outlook webmail", "outlook.live.com", "", "", "email", "outlook.live.com"},
		{"email medium", "", "klaviyo", "email", "email", "klaviyo"},
		{"e-mail medium", "", "", "E-Mail", "email", ""},
		{"newsletter medium", "", "weekly", "newsletter", "email", "weekly"},
		{"cpc beats the search referrer", "www.google.com", "google", "cpc", "paid_search", "google"},
		{"ppc", "", "bing", "ppc", "paid_search", "bing"},
		{"display", "", "gdn", "display", "paid_other", "gdn"},
		{"paid prefix", "", "meta", "paid_social", "paid_social", "meta"},
		{"cpm", "", "", "cpm", "paid_other", ""},
		{"other referrer", "blog.example.org", "", "", "referral", "blog.example.org"},
		{"www is dropped from the source", "www.example.org", "", "", "referral", "example.org"},
		{"a utm source without a known medium", "", "partner", "affiliate", "referral", "partner"},
		{"utm source wins over the referrer as source", "www.google.com", "Spring_Promo", "", "organic_search", "spring_promo"},
		{"a google subdomain that is not webmail", "news.google.com", "", "", "organic_search", "news.google.com"},
		{"look-alike labels are not search engines", "googleusercontent.com", "", "", "referral", "googleusercontent.com"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			channel, source := classify(tc.referrer, tc.source, tc.medium)
			if channel != tc.wantChannel || source != tc.wantSource {
				t.Errorf("classify(%q, %q, %q) = %q, %q; want %q, %q", tc.referrer, tc.source, tc.medium, channel, source, tc.wantChannel, tc.wantSource)
			}
		})
	}
}

func TestDeviceFromUserAgent(t *testing.T) {
	for ua, want := range map[string]string{
		"Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Mobile/15E148 Safari/604.1": "mobile",
		"Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0 Mobile Safari/537.36":                       "mobile",
		"Mozilla/5.0 (iPad; CPU OS 17_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Mobile/15E148 Safari/604.1":          "tablet",
		"Mozilla/5.0 (Linux; Android 13; SM-X700) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0 Safari/537.36":                              "tablet",
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Safari/605.1.15":                   "desktop",
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36":                         "desktop",
	} {
		if got := device(ua); got != want {
			t.Errorf("device(%.40q) = %q, want %q", ua, got, want)
		}
	}
}

func TestAttributionChannelClassification(t *testing.T) {
	for _, tc := range []struct{ source, medium, want string }{{"google", "cpc", "paid_search"}, {"instagram", "paid_social", "paid_social"}, {"newsletter", "email", "email"}, {"facebook", "social", "organic_social"}, {"affiliate", "cpc", "paid_other"}} {
		got, _ := classify("", tc.source, tc.medium)
		if got != tc.want {
			t.Errorf("%s/%s: %s", tc.source, tc.medium, got)
		}
	}
}

func TestSharedAttributionChannels(t *testing.T) {
	raw, err := os.ReadFile("testdata/attribution-channels.json")
	if err != nil {
		t.Fatal(err)
	}
	var rows []struct{ R, Us, Um, Channel string }
	if err = json.Unmarshal(raw, &rows); err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		got, _ := classify(row.R, row.Us, row.Um)
		if got != row.Channel {
			t.Errorf("%+v: got %s", row, got)
		}
	}
}
