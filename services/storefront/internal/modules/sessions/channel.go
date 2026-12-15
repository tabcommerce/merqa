package sessions

import (
	"regexp"
	"strings"
)

// Channel rules (packages/contracts/analytics.md, "Collection"): UTM medium
// first, then the referrer host, then "referral" for any other source.
//
// ponytail: short fixed host lists, matched by whole host label; extend the
// lists when merchants report a misfiled source.
var (
	paidMedium   = regexp.MustCompile(`^(cpc|ppc|cpm|cpv|cpa|cpp|display|banner|retargeting|paid.*)$`)
	emailMedium  = map[string]bool{"email": true, "e-mail": true, "e_mail": true, "newsletter": true}
	socialMedium = map[string]bool{"social": true, "sm": true, "social-network": true, "social-media": true, "social_media": true, "social network": true, "social media": true}

	// Matched as the host or a parent of it.
	webmailHosts = []string{"mail.google.com", "outlook.live.com", "outlook.office.com", "outlook.office365.com", "mail.yahoo.com", "mail.aol.com",
		"mail.proton.me", "mail.zoho.com", "mail.yandex.ru", "e.mail.ru", "mail.qq.com", "mail.163.com", "webmail.gmx.net", "navigator.web.de"}
	socialHosts = []string{"t.co", "x.com", "lnkd.in", "youtu.be", "pin.it", "threads.net", "vk.com", "ok.ru"}
	// Matched against any label of the host: facebook matches l.facebook.com.
	socialLabels = map[string]bool{"facebook": true, "fb": true, "instagram": true, "twitter": true, "linkedin": true, "pinterest": true, "reddit": true,
		"tiktok": true, "youtube": true, "snapchat": true, "tumblr": true, "whatsapp": true, "telegram": true, "weibo": true, "discord": true,
		"quora": true, "xiaohongshu": true, "douyin": true}
	searchLabels = map[string]bool{"google": true, "bing": true, "duckduckgo": true, "yahoo": true, "baidu": true, "yandex": true, "ecosia": true,
		"naver": true, "seznam": true, "qwant": true, "startpage": true, "sogou": true, "daum": true, "ask": true}
	searchHosts = []string{"search.brave.com", "search.aol.com"}
)

// classify returns the channel and source of a session from its referrer
// host and UTM source and medium. The source is the UTM source in lower case,
// else the referrer host without www.; "" for direct.
func classify(referrer, utmSource, utmMedium string) (channel, source string) {
	referrer = strings.TrimPrefix(strings.ToLower(referrer), "www.")
	source = strings.ToLower(strings.TrimSpace(utmSource))
	if source == "" {
		source = referrer
	}
	medium := strings.ToLower(strings.TrimSpace(utmMedium))
	switch {
	case medium != "" && paidMedium.MatchString(medium):
		if medium == "paid_social" || hostIn(source, socialHosts) || hasLabel(source, socialLabels) {
			return "paid_social", source
		}
		if medium == "paid_search" || hostIn(source, searchHosts) || hasLabel(source, searchLabels) {
			return "paid_search", source
		}
		return "paid_other", source
	case emailMedium[medium]:
		return "email", source
	case socialMedium[medium]:
		return "organic_social", source
	case medium == "organic":
		return "organic_search", source
	}
	switch {
	case referrer == "":
	case hostIn(referrer, webmailHosts):
		return "email", source
	case hostIn(referrer, socialHosts) || hasLabel(referrer, socialLabels):
		return "organic_social", source
	case hostIn(referrer, searchHosts) || hasLabel(referrer, searchLabels):
		return "organic_search", source
	}
	if source != "" {
		return "referral", source
	}
	return "direct", ""
}

func hostIn(host string, hosts []string) bool {
	for _, h := range hosts {
		if host == h || strings.HasSuffix(host, "."+h) {
			return true
		}
	}
	return false
}

func hasLabel(host string, labels map[string]bool) bool {
	for _, label := range strings.Split(host, ".") {
		if labels[label] {
			return true
		}
	}
	return false
}

var mobileUA = regexp.MustCompile(`(?i)mobi|iphone|ipod|android|windows phone|blackberry|opera mini|iemobile`)

// device is tablet, mobile or desktop from a UA, which is then discarded.
// Android without "Mobile" is a tablet.
func device(ua string) string {
	lower := strings.ToLower(ua)
	switch {
	case strings.Contains(lower, "ipad"), strings.Contains(lower, "tablet"), strings.Contains(lower, "kindle"), strings.Contains(lower, "silk/"),
		strings.Contains(lower, "playbook"), strings.Contains(lower, "android") && !strings.Contains(lower, "mobile"):
		return "tablet"
	case mobileUA.MatchString(ua):
		return "mobile"
	}
	return "desktop"
}

// ponytail: substring list of crawlers, headless browsers, link-preview
// fetchers and HTTP libraries; a bot faking a browser UA is counted (plan
// risk RISK-INFLATION).
var botUA = regexp.MustCompile(`(?i)bot\b|bot[/_;-]|crawl|spider|slurp|headless|phantomjs|puppeteer|playwright|selenium|lighthouse|pagespeed|` +
	`preview|externalhit|facebookcatalog|embedly|whatsapp/|skypeuripreview|bitlybot|curl/|wget|python|httpclient|http-client|okhttp|` +
	`go-http-client|java/|libwww|axios|node-fetch|undici|postman|insomnia|scrapy|feedfetcher|mediapartners|adsbot|apis-google|ahrefs|semrush|` +
	`petalbot|bytespider|gptbot|ccbot|claudebot|perplexity|^mozilla/5\.0$`)

func isBot(ua string) bool {
	ua = strings.TrimSpace(ua)
	if ua == "" {
		return true
	}
	// CUBOT phones are browsers.
	return botUA.MatchString(strings.ReplaceAll(strings.ToLower(ua), "cubot", "cu"))
}
