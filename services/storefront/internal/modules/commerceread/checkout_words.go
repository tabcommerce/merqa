package commerceread

import (
	"encoding/json"
	"strings"

	"tabcommerce.io/domain/storefront/checkout/wording"
	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/storefront/internal/modules/markets"
)

// Source and selected language edits are separate until the checkout shell
// resolves them against the current theme. The normal catalog translation
// chain would skip the primary language and lose fallback provenance.
func (s *snapshot) checkoutWords(page *data.PageData) error {
	primary, _ := markets.Find(s.dir, "", "")
	page.SourceLocale = primary.Locale
	rows, err := s.q.CheckoutWording(s.ctx, []string{s.locale(), page.SourceLocale})
	if err != nil {
		return err
	}
	page.CheckoutWords = map[string]string{}
	page.SourceCheckoutWords = map[string]string{}
	for _, row := range rows {
		if row.Locale == s.locale() {
			page.CheckoutWords[row.Field] = row.Value
		}
		if row.Locale == page.SourceLocale {
			page.SourceCheckoutWords[row.Field] = row.Value
		}
	}
	var settings struct {
		Privacy struct {
			Notice string `json:"checkout_notice"`
		} `json:"privacy"`
	}
	if json.Unmarshal(s.shop.CheckoutSettings, &settings) == nil && strings.TrimSpace(settings.Privacy.Notice) != "" {
		notice := settings.Privacy.Notice
		if translated := page.CheckoutWords["privacy.checkout_notice"]; !s.sourceLanguage && translated != "" {
			notice = translated
		}
		privacyLabel, termsLabel := wording.NoticeLabels(s.locale())
		page.Shop.CheckoutNoticeHTML = data.ResolvePrivacyNotice(notice, page.Shop.Policies, privacyLabel, termsLabel)
	}
	return nil
}
