package pages

import (
	"html"
	"math"
	"net/url"
	"strconv"
	"strings"

	"github.com/google/uuid"
)

func consentHead(mode string, store uuid.UUID, market string) string {
	return `<meta name="merqa-consent" content="` + html.EscapeString(mode) + `" data-store="` + store.String() + `" data-market="` + html.EscapeString(market) + `"><script src="/__merqa/consent.js"></script>`
}

func (r Request) consentHead(loc located) string {
	if r.AnalyticsScript == "" {
		return ""
	}
	return consentHead(loc.sel.ConsentMode(), r.StoreID, loc.sel.Market.ID)
}

// AnalyticsHead loads the first-party runtime on a live page. There is no
// merchant switch (analytics.md "Always on"): each visitor's consent is what
// stops collection. scriptURL is "" in previews.
func AnalyticsHead(scriptURL string) string {
	if scriptURL == "" {
		return ""
	}
	return `<script src="` + scriptURL + `" defer></script>`
}

// Two existing script requests: the immutable first-party runtime loads the
// synchronous private consent bootstrap. Only public market/catalog facts enter HTML.
func funnelHead(head, script, market, id, currency string, minor int64, decimals int) string {
	q := url.Values{"market": {market}, "view": {"1"}}
	if id != "" {
		q.Set("item", id)
		if decimals >= 0 && decimals <= 6 {
			q.Set("value", strconv.FormatFloat(float64(minor)/math.Pow10(decimals), 'f', decimals, 64))
			q.Set("currency", currency)
		}
	}
	tag := `<script src="` + html.EscapeString(script) + `" data-view="` + html.EscapeString(q.Encode()) + `"></script>`
	return strings.Replace(head, `<script src="/__merqa/consent.js"></script>`, tag, 1)
}
