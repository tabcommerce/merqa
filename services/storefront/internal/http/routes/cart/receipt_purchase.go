package cart

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"time"

	"tabcommerce.io/domain/merchantfeed"
	"tabcommerce.io/storefront/internal/storeapi"
)

var (
	purchaseNumber   = regexp.MustCompile(`^[A-Za-z0-9._-]{1,80}$`)
	purchaseCurrency = regexp.MustCompile(`^[A-Z]{3}$`)
)

// receiptPurchase is the Server-Timing entry the receipt page's Google tag reads from the page's
// resource timeline (analytics.md "Google tag purchase"): only a paid order created less than
// 24 hours ago by this server's clock, with its number, currency, minor-unit total, decimals and
// age. Nothing about the buyer, the key or the request.
func receiptPurchase(out *storeapi.OrderReceived, now time.Time) string {
	if out == nil || out.State != "order" || out.Order == nil {
		return ""
	}
	o := out.Order
	if o.Status != "processing" && o.Status != "completed" {
		return ""
	}
	created, err := time.Parse(time.RFC3339, o.CreatedAt)
	if err != nil {
		return ""
	}
	age := now.Sub(created)
	if age <= -5*time.Minute || age >= 24*time.Hour || !purchaseNumber.MatchString(o.Number) || !purchaseCurrency.MatchString(o.Currency) ||
		o.CurrencyDecimals < 0 || o.CurrencyDecimals > 6 || o.Totals.Total < 0 {
		return ""
	}
	// A bounded, base64url JSON list keeps arbitrary normalized IDs out of HTTP header syntax.
	extra := ""
	type line struct {
		ID       string `json:"item_id"`
		Quantity int    `json:"quantity"`
	}
	var lines []line
	mapped := false
	for _, l := range o.LineItems {
		id := l.FeedIDs["google"]
		if merchantfeed.ValidOfferID(id) {
			mapped = true
		} else if l.VariationID > 0 {
			id = strconv.FormatInt(l.VariationID, 10)
		} else {
			id = strconv.FormatInt(l.ProductID, 10)
		}
		lines = append(lines, line{id, l.Quantity})
	}
	if mapped {
		raw, _ := json.Marshal(lines)
		if len(raw) <= 4096 {
			extra = " " + base64.RawURLEncoding.EncodeToString(raw)
		}
	}
	return fmt.Sprintf(`merqa-purchase;dur=%d;desc="%s %s %d %d%s"`, max(age.Milliseconds(), 0), o.Number, o.Currency, o.Totals.Total, o.CurrencyDecimals, extra)
}
