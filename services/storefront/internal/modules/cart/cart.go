package cart

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"tabcommerce.io/domain/commerce/pricing"
	"tabcommerce.io/domain/storefront/discovery"
	"tabcommerce.io/storefront/internal/modules/commerceread"
	"tabcommerce.io/storefront/internal/modules/markets"
	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
	"tabcommerce.io/storefront/internal/storeapi"
)

const (
	maxPermalinkLines = 50
	permalinkTimeout  = 15 * time.Second
)

// Line is one cart permalink entry: a concrete item id and a quantity.
type Line struct {
	ID       int64
	Quantity int
}

// summary is what the cart row keeps of its last quote, for the jobs that read carts.
type summary struct {
	Currency string `json:"currency"`
	Decimals int    `json:"decimals"`
	Total    int64  `json:"total"`
	Items    int64  `json:"items"`
}

func (qt *quote) summary() summary {
	s := summary{Currency: qt.market.Money.Currency, Decimals: qt.decimals, Total: qt.total}
	for _, l := range qt.lines {
		s.Items += l.Quantity
	}
	return s
}

// change runs one edit of a visit's cart: lock the cart, edit, price, store.
// check may refuse the edit after pricing; the cart then stays as it was.
func (s *Service) change(ctx context.Context, v visit, edit func(*selection) error, check func(*quote) error) (*quote, string, error) {
	var out *quote
	token := v.Token
	for attempt := 0; ; attempt++ {
		err := pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
			q := sqlc.New(tx)
			h, err := lock(ctx, q, v.store, v.Token)
			if err != nil {
				return err
			}
			// A failed order alone is insufficient: a retry needs a definitive
			// decline, released stock and the failed projection in the ledger.
			var original []byte
			if retry := h.state.Retry; retry != nil {
				p, err := readPayment(ctx, q, h.checkout, "stripe")
				if err != nil {
					return err
				}
				h.state.Retry = nil
				if waiting(p.order) && p.order.OrderState == "failed" && p.session.Original != nil && p.session.Original.Retryable {
					h.state = *retry
					original, err = json.Marshal(h.state)
					if err != nil {
						return err
					}
				} else if waiting(p.order) && edit == nil {
					// A cart read must not discard the token during confirmation.
					out, err = price(ctx, q, quoteInput{store: v.store, sel: v.sel, state: h.state, customer: v.customer, checkout: h.checkout, now: s.now()})
					return err
				}
			}
			previousLocation := h.state.LocationID
			// Match BuyerCatalog before the first edit can extend an expired
			// quote. Keep the lines, never the old company's prices or addresses.
			now := s.now()
			stale := previousLocation != "" && (h.state.Buyer != v.customer.ID || !h.quoteExpires.After(now))
			if stale {
				h.state.selectLocation("")
			}
			if edit != nil {
				if err := edit(&h.state); err != nil {
					return err
				}
				// An in-flight checkout update must not restore the old location
				// or copy its addresses to a personal order. Reload first.
				if stale && (h.state.LocationID == previousLocation || h.state.Billing != nil || h.state.Shipping != nil) {
					return errCompanyLocation
				}
			}
			out, err = price(ctx, q, quoteInput{pickup: v.Pickup, store: v.store, sel: v.sel, state: h.state, customer: v.customer, checkout: h.checkout, now: now, allowCatalogPreview: edit == nil})
			if err != nil {
				return err
			}
			if check != nil {
				if err := check(out); err != nil {
					return err
				}
			}
			var ids, products []int64
			for _, p := range out.lines {
				products = append(products, p.row.ProductID)
				if p.row.VariantID != 0 {
					ids = append(ids, p.row.VariantID)
				}
			}
			out.displayChoices, err = discovery.New(tx).DisplayChoices(ctx, v.sel.Market.ID, v.sel.Locale, ids)
			if err != nil {
				return err
			}
			if out.displayTitles, err = translatedTitles(ctx, q, v.sel, products); err != nil {
				return err
			}
			if out.catalogUnavailable {
				// A retail preview may omit company-only items. Do not report
				// them as removed or write this view back to the buyer's cart.
				out.problems = nil
				out.problem("company_catalog_unavailable", errCompanyCatalog.Message)
				return nil
			}
			h.state = out.state
			if original != nil {
				current, err := json.Marshal(h.state)
				if err != nil {
					return err
				}
				// The checkout refreshes the address even when it hasn't
				// changed. Keep the same checkout and its payment attempt.
				if bytes.Equal(original, current) {
					return nil
				}
				// A changed basket is a new purchase. Never charge the old
				// order for edited quantities, addresses or delivery choices.
				if h.checkout, err = q.RenewCartCheckout(ctx, sqlc.RenewCartCheckoutParams{SourceID: v.store, SessionHash: sessionHash(v.Token)}); err != nil {
					return err
				}
			}
			switch {
			case h.found && h.state.empty() && h.state.LocationID == "" && len(h.state.Codes) == 0 && h.state.Note == "":
				_, err = q.DeleteCart(ctx, sqlc.DeleteCartParams{SourceID: v.store, SessionHash: sessionHash(v.Token)})
				token = ""
			case h.found && original == nil && edit == nil && !out.changed && previousLocation == h.state.LocationID:
				// A read that dropped a revoked or previous buyer's selection
				// must persist the reset even when the prices are identical.
				token = v.Token
			case h.found || !h.state.empty() || h.state.LocationID != "":
				token, _, err = s.save(ctx, q, v.store, v.Token, h, out.summary())
			default:
				// Nothing to keep: an empty cart needs no row and no cookie.
				token = ""
			}
			return err
		})
		if errors.Is(err, errChanged) && attempt < changeRetries {
			continue
		}
		if err != nil {
			return nil, "", err
		}
		return out, token, nil
	}
}

// translatedTitles are the titles products have in the shopper's language, by product, where one is translated.
func translatedTitles(ctx context.Context, q *sqlc.Queries, sel markets.Selection, products []int64) (map[int64]string, error) {
	out := map[int64]string{}
	if len(products) == 0 || sel.Market.ID == "" && sel.Locale == "" {
		return out, nil
	}
	rows, err := q.ProjectTranslationFields(ctx, sqlc.ProjectTranslationFieldsParams{ObjectType: "product", Column2: products, MarketID: sel.Market.ID, Locale: sel.Locale})
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		if r.Field == "title" {
			out[r.ObjectID] = r.Value
		}
	}
	return out, nil
}

// title is a line's product title as the shopper reads it.
func (qt *quote) title(p priced) string {
	return cmp.Or(qt.displayTitles[p.row.ProductID], p.row.Title)
}

// Cart reads the visit's cart, after applying one change to it.
func (s *Service) Cart(ctx context.Context, v Visit, c Change) (*storeapi.Cart, string, error) {
	resolved, err := s.resolve(ctx, v)
	if err != nil {
		return nil, "", err
	}
	var edit func(*selection) error
	if !c.none() {
		edit = c.apply
	}
	key := ""
	if c.Add != 0 {
		if err := validateFiles(ctx, c.Customization); err != nil {
			return nil, "", err
		}
		key = c.key()
	} else if c.Update != "" {
		key = c.Update
	}
	check := func(qt *quote) error {
		switch code := qt.refused[key]; {
		case key == "" || code == "":
		case code == "customization_unavailable":
			return refusal(422, code, "Check the required fields and files for this product.")
		case code == "invalid_quantity":
			return refusal(409, code, "This download is limited to one per order.")
		case code == "insufficient_stock":
			return refusal(409, code, "There is not enough stock for this quantity. Try a smaller quantity or check your cart.")
		case code == "out_of_stock":
			return refusal(409, code, "This item is sold out.")
		default:
			return refusal(404, "product_unavailable", "This item can't be bought right now.")
		}
		if c.ApplyCode == "" {
			return nil
		}
		code := strings.ToLower(strings.TrimSpace(c.ApplyCode))
		if qt.refused["code:"+code] != "" {
			return refusal(400, "coupon_invalid", "This discount code is not valid.")
		}
		for _, p := range qt.promos {
			if strings.EqualFold(p.rule.Code, code) {
				return nil
			}
		}
		return refusal(400, "coupon_not_applicable", "This discount code doesn't apply to your cart.")
	}
	qt, token, err := s.change(ctx, resolved, edit, check)
	if err != nil {
		return nil, "", err
	}
	out := qt.cart(resolved.sel.Prefix)
	return &out, token, nil
}

// Permalink starts a new cart holding lines (and coupon, when it applies),
// like /cart/{variant}:{quantity} links. It never reads or reuses v.Token: a
// link always makes a fresh cart, so it cannot attach a browser to someone
// else's cart. Lines the store cannot sell are skipped. It returns the new
// cart's token ("" when nothing could be added) and the market's path prefix.
func (s *Service) Permalink(ctx context.Context, v Visit, lines []Line, coupon, note string) (string, string, error) {
	ctx, cancel := context.WithTimeout(ctx, permalinkTimeout)
	defer cancel()
	if len(lines) > maxPermalinkLines {
		lines = lines[:maxPermalinkLines]
	}
	v.Token = ""
	resolved, err := s.resolve(ctx, v)
	if err != nil {
		return "", "", err
	}
	edit := func(sel *selection) error {
		for _, l := range lines {
			_ = Change{Add: l.ID, Quantity: l.Quantity}.apply(sel)
		}
		if coupon != "" {
			_ = Change{ApplyCode: coupon}.apply(sel)
		}
		if note != "" {
			sel.Note = strings.TrimSpace(note)
		}
		return nil
	}
	qt, token, err := s.change(ctx, resolved, edit, nil)
	if err != nil {
		return "", "", err
	}
	if len(qt.lines) == 0 {
		return "", resolved.sel.Prefix, nil
	}
	return token, resolved.sel.Prefix, nil
}

// shown is a line's amounts before and after its discounts, with their tax when gross.
func (qt *quote) shown(i int, gross bool) (subtotal, total int64) {
	a := qt.amounts.Lines[i]
	subtotal, total = a.Subtotal, a.Total
	if gross {
		for _, r := range a.Rates {
			subtotal += r.Subtotal
			total += r.Total
		}
	}
	return roundMicros(subtotal), roundMicros(total)
}

// display is a line amount as the shopper sees it: with its tax when the cart shows prices with tax.
func (qt *quote) display(i int) (subtotal, total int64) { return qt.shown(i, qt.displayInclusive) }

// discountShares is what each promotion takes off the merchandise, with tax when gross. The rules
// allocate on the basis prices are entered in; a line's discount on the asked basis is split between
// its promotions in that proportion by the largest remainder method, so the shares add up to exactly
// what the lines show, whichever basis the store enters or shows its prices in.
func (qt *quote) discountShares(gross bool) ([]int64, error) {
	out := make([]int64, len(qt.promos))
	weights := make([]int64, len(qt.promos))
	for i := range qt.amounts.Lines {
		subtotal, total := qt.shown(i, gross)
		for p := range qt.promos {
			weights[p] = 0
			if i < len(qt.promos[p].offer.LineMinor) {
				weights[p] = qt.promos[p].offer.LineMinor[i]
			}
		}
		shares, err := pricing.ApportionMinor(max(subtotal-total, 0), weights)
		if err != nil {
			return nil, err
		}
		for p, n := range shares {
			out[p] += n
		}
	}
	return out, nil
}

// cart is the quote as the cart API answers it.
func (qt *quote) cart(prefix string) storeapi.Cart {
	out := storeapi.Cart{Items: []storeapi.Item{}, Discounts: []storeapi.Discount{}, Problems: qt.problems, Currency: qt.market.Money.Currency, CurrencyDecimals: qt.decimals,
		TaxIncluded: qt.displayInclusive, TaxTotal: qt.tax, Total: qt.total, NeedsShipping: qt.needsShipping, Note: qt.state.Note}
	if out.Problems == nil {
		out.Problems = []storeapi.Problem{}
	}
	if len(qt.locations) != 0 {
		out.LocationID = qt.state.LocationID
		out.Locations = make([]storeapi.CartCompanyLocation, len(qt.locations))
		for i, loc := range qt.locations {
			out.Locations[i] = storeapi.CartCompanyLocation{
				ID: loc.ID, Company: loc.Company, Name: loc.Name, Terms: loc.Terms,
				Review: loc.Review, Flexible: loc.Flexible, DepositPercent: loc.DepositPercent,
			}
		}
	}
	for i, p := range qt.lines {
		subtotal, total := qt.display(i)
		item := storeapi.Item{IsGift: p.giftRule != 0, Key: p.Key, ID: p.ID, Title: qt.title(p), Quantity: int(p.Quantity), Customization: p.visibleOptions(), Properties: p.Properties, Subtotal: subtotal, Total: total,
			Image: commerceread.ImageSrc(p.row.Images, p.row.VariantImage), URL: prefix + "/products/" + url.PathEscape(p.row.Slug), MaxQuantity: int(p.most)}
		if p.row.VariantID != 0 {
			item.URL += "?variant=" + strconv.FormatInt(p.row.VariantID, 10)
			var parts []string
			for _, c := range qt.displayChoices[p.row.VariantID] {
				item.Options = append(item.Options, storeapi.ItemOption{Name: c.OptionName, Value: c.ValueName})
				parts = append(parts, c.ValueName)
			}
			item.Characteristics = strings.Join(parts, " / ")
		}
		item.CompareAtSubtotal = p.compareSubtotal
		out.Items = append(out.Items, item)
		out.Subtotal += subtotal
		out.DiscountTotal += subtotal - total
	}
	// Discount rows are on the basis of the rows around them (tax_included), not the basis prices are entered in.
	// What an offer takes off delivery is already out of shipping_total: it is named, never subtracted twice.
	for _, p := range qt.promos {
		d := storeapi.Discount{Code: p.rule.Code, Method: p.rule.Method, Title: p.rule.Title, Amount: p.shown, ShippingAmount: p.deliveryNet}
		if qt.displayInclusive {
			d.ShippingAmount += p.deliveryTax
		}
		if d.Method != "code" {
			d.Code = ""
		}
		out.Discounts = append(out.Discounts, d)
	}
	// A code that earns nothing yet still shows, so the shopper can take it out.
	for _, code := range qt.state.Codes {
		applied := false
		for _, d := range out.Discounts {
			applied = applied || strings.EqualFold(d.Code, code)
		}
		if !applied {
			out.Discounts = append(out.Discounts, storeapi.Discount{Code: code, Method: "code", Title: code})
		}
	}
	if qt.delivery != nil {
		out.ShippingTotal = qt.delivery.CostMinor
		if qt.displayInclusive {
			out.ShippingTotal += qt.delivery.TaxMinor
		}
	}
	return out
}
