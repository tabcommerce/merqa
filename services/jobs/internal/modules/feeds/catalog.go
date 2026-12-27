package feeds

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"html"
	"net/url"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"tabcommerce.io/domain/commerce/pricing"
	"tabcommerce.io/domain/commerce/richtext"
	"tabcommerce.io/domain/merchantfeed"
	"tabcommerce.io/domain/productfeed"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/email"
)

var errCatalogProjection = errors.New("incomplete published feed catalog")

type feedProduct struct {
	Kind, Status, Parent, Title, Description, Excerpt, Slug, SKU, Price string
	Regular                                                             string `json:"regular_price"`
	Sale                                                                string `json:"sale_price"`
	From                                                                string `json:"sale_price_dates_from"`
	Through                                                             string `json:"sale_price_dates_to"`
	Stock                                                               string `json:"stock_status"`
	GTIN                                                                string `json:"global_unique_id"`
	HideOutOfStock                                                      bool   `json:"hide_out_of_stock"`
	Shop                                                                struct {
		Currency string
		Decimals *int `json:"currency_decimals"`
	}
	Options    []feedOption
	Metafields []feedMetafield
	Terms      []struct{ Taxonomy, Slug, Name string }
	Shortcodes []string
	Media      []struct{ URL, Src string }
	Metadata   map[string]json.RawMessage
}

type feedOption struct {
	Name, Value string
	ValueID     int64 `json:"value_id"`
}

type feedMetafield struct {
	Key, Name string
	IsList    bool `json:"is_list"`
	Values    []struct {
		Value   string
		LabelID int64 `json:"label_id"`
	}
}

type feedTranslations struct {
	products        map[int64]map[string]string
	options, labels map[int64]string
}

func attributeKind(name string) string {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "color", "colour", "farbe", "couleur", "colore", "cor", "kleur", "kolor", "färg", "farve", "farge", "颜色", "顏色", "カラー", "色", "색상", "컬러":
		return "color"
	case "size", "größe", "groesse", "grösse", "taille", "talla", "tamaño", "tamano", "taglia", "misura", "tamanho", "maat", "rozmiar", "storlek", "størrelse", "尺码", "尺寸", "尺碼", "码数", "碼數", "サイズ", "사이즈", "크기":
		return "size"
	}
	return ""
}

func (p feedProduct) attribute(kind string, format func(...string) string, parent []feedMetafield, tr feedTranslations) string {
	for _, opt := range p.Options {
		if attributeKind(opt.Name) == kind {
			if v := format(html.UnescapeString(cmp.Or(tr.options[opt.ValueID], opt.Value))); v != "" {
				return v
			}
			break
		}
	}
	for _, fields := range [][]feedMetafield{p.Metafields, parent} {
		for _, meta := range fields {
			if attributeKind(meta.Key) != kind && attributeKind(meta.Name) != kind {
				continue
			}
			if !meta.IsList && len(meta.Values) > 1 {
				continue
			}
			values := make([]string, 0, len(meta.Values))
			for _, val := range meta.Values {
				values = append(values, html.UnescapeString(cmp.Or(tr.labels[val.LabelID], val.Value)))
			}
			if v := format(values...); v != "" {
				return v
			}
		}
	}
	return ""
}

func (p feedProduct) published() bool {
	if p.Status != "publish" || p.HideOutOfStock && p.Stock == "outofstock" {
		return false
	}
	for _, t := range p.Terms {
		if t.Taxonomy == "product_visibility" && (t.Slug == "exclude-from-catalog" || t.Slug == "exclude-from-search") {
			return false
		}
	}
	return true
}
func (p feedProduct) claim(rule merchantfeed.OfferRule, id, parent int64) (productfeed.ClaimFacts, error) {
	f := productfeed.ClaimFacts{ID: id, ParentID: parent, SKU: p.SKU}
	if rule.Base == "meta" {
		var value string
		if v := p.Metadata[strings.TrimPrefix(rule.Key, "_")]; v != nil && json.Unmarshal(v, &value) != nil {
			return f, errCatalogProjection
		}
		f.Meta = map[string]string{rule.Key: value}
	}
	return f, nil
}

type catalogItem struct {
	item      GenerationItem
	id, group productfeed.Candidate
}

type catalogRow struct {
	sqlc.FeedCatalogPageRow
	item, parent feedProduct
}

func projectFeedItem(row *catalogRow, m GenerationMarket, policy pricing.PublishedCatalogPolicy, translations feedTranslations) (catalogItem, bool, error) {
	item := row.item
	if !item.published() || item.Price == "" {
		return catalogItem{}, false, nil
	}
	parent, parentID, variant := row.parent, row.EntityID, int64(0)
	var parentFacts *productfeed.ClaimFacts
	if row.EntityType == "variation" {
		var err error
		parentID, err = strconv.ParseInt(item.Parent, 10, 64)
		if err != nil || parentID <= 0 || parentID == row.EntityID || item.Kind != "product_variation" || parent.Kind != "product" {
			return catalogItem{}, false, errCatalogProjection
		}
		// The variant already resolved its own or inherited stock policy.
		parent.Stock = item.Stock
		if !parent.published() {
			return catalogItem{}, false, nil
		}
		variant = row.EntityID
		f, err := parent.claim(m.Rule, parentID, 0)
		if err != nil {
			return catalogItem{}, false, err
		}
		parentFacts = &f
	}
	kind, brand := "", ""
	for _, term := range parent.Terms {
		if term.Taxonomy == "product_type" {
			kind = term.Slug
		}
		if term.Taxonomy == "product_brand" && (brand == "" || term.Name < brand) {
			brand = term.Name
		}
	}
	if variant == 0 && kind != "simple" {
		return catalogItem{}, false, nil
	}
	if parent.Kind != "product" || variant != 0 && kind != "variable" || item.Shop.Currency != policy.Shop.Currency || parent.Shop.Currency != policy.Shop.Currency || item.Shop.Decimals == nil || *item.Shop.Decimals != policy.Shop.Decimals || parent.Shop.Decimals == nil || *parent.Shop.Decimals != policy.Shop.Decimals {
		return catalogItem{}, false, errCatalogProjection
	}
	seconds := func(v string) (int64, error) {
		if v == "" {
			return 0, nil
		}
		return strconv.ParseInt(v, 10, 64)
	}
	from, err := seconds(item.From)
	if err != nil {
		return catalogItem{}, false, err
	}
	through, err := seconds(item.Through)
	if err != nil {
		return catalogItem{}, false, err
	}
	base, err := pricing.ResolveBaseOffer(row.IssuedAt.Time, item.Regular, item.Sale, item.Price, from, through)
	if err != nil {
		return catalogItem{}, false, err
	}
	offer, err := policy.PublishedOffer(m.Market, parentID, variant, base, item.Regular)
	if err != nil {
		return catalogItem{}, false, err
	}
	if !offer.Visible {
		return catalogItem{}, false, nil
	}
	if offer.Currency != m.Currency {
		return catalogItem{}, false, errCatalogProjection
	}
	field := func(k, original string) string {
		if v := translations.products[parentID][k]; v != "" {
			return v
		}
		return original
	}
	title, slug := field("title", parent.Title), field("slug", parent.Slug)
	if slug == "" || slug == "." || slug == ".." || strings.ContainsAny(slug, "/\\") {
		return catalogItem{}, false, errCatalogProjection
	}
	desc := field("description", parent.Description)
	if desc == "" {
		desc = field("short_description", parent.Excerpt)
	}
	if parent.Shortcodes == nil && strings.Contains(desc, "[") {
		return catalogItem{}, false, errCatalogProjection
	}
	out := catalogItem{item: GenerationItem{Title: html.UnescapeString(title), Description: email.PlainText(richtext.RenderHTML(desc, parent.Shortcodes)), Path: "/products/" + url.PathEscape(slug), GTIN: item.GTIN, Brand: brand, InStock: item.Stock == "instock" || item.Stock == "onbackorder", Decimals: offer.Decimals, Price: offer.UnitMinor, CompareAt: offer.CompareAt}}
	if item.Stock != "instock" && item.Stock != "outofstock" && item.Stock != "onbackorder" {
		return catalogItem{}, false, errCatalogProjection
	}
	var inherited []feedMetafield
	if variant != 0 {
		inherited = parent.Metafields
	}
	out.item.Color = item.attribute("color", feedColor, inherited, translations)
	out.item.Size = item.attribute("size", feedSize, inherited, translations)
	var pid int64
	if variant != 0 {
		pid = parentID
		out.group, err = productfeed.ClaimCandidate(m.Rule, *parentFacts, nil)
		if err != nil {
			return catalogItem{}, false, err
		}
		out.item.Path += "?variant=" + strconv.FormatInt(variant, 10)
		if suffix, ok := strings.CutPrefix(item.Title, parent.Title+" - "); ok && suffix != "" {
			out.item.Title += " - " + html.UnescapeString(suffix)
		}
	}
	f, err := item.claim(m.Rule, row.EntityID, pid)
	if err != nil {
		return catalogItem{}, false, err
	}
	out.id, err = productfeed.ClaimCandidate(m.Rule, f, parentFacts)
	if err != nil {
		return catalogItem{}, false, err
	}
	media := item.Media
	if variant != 0 {
		media = append(media, parent.Media...)
	}
	for _, pic := range media {
		if pic.Src != "" {
			pic.URL = pic.Src
		}
		u, err := url.Parse(pic.URL)
		if err != nil || u.Host == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
			continue
		}
		if out.item.Image == "" {
			out.item.Image = pic.URL
		} else {
			out.item.ExtraImages = append(out.item.ExtraImages, pic.URL)
		}
	}
	return out, true, nil
}

func (s *Service) reserveCatalogClaims(ctx context.Context, m GenerationMarket) error {
	if m.Rule.Base == "id" {
		return nil
	}
	var after int64
	for {
		var last int64
		err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
			var err error
			last, err = catalogPage(ctx, tx, m, after, true, nil)
			return err
		})
		if err != nil || last == after {
			return err
		}
		after = last
	}
}

// Decode each document once, collecting IDs for a single translation lookup per page.
func decodeCatalogPage(rows []sqlc.FeedCatalogPageRow, after int64, m GenerationMarket) ([]catalogRow, sqlc.FeedPageTranslationsParams, error) {
	params := sqlc.FeedPageTranslationsParams{SourceID: m.SourceID, MarketID: m.Market, Locale: m.Language,
		Ids: []int64{}, OptionValueIds: []int64{}, MetafieldValueIds: []int64{}}
	page := make([]catalogRow, len(rows))
	addLabels := func(fields []feedMetafield) {
		for _, f := range fields {
			for _, v := range f.Values {
				params.MetafieldValueIds = append(params.MetafieldValueIds, v.LabelID)
			}
		}
	}
	for i, row := range rows {
		r := &page[i]
		r.FeedCatalogPageRow = row
		if row.EntityID <= after || json.Unmarshal(row.Doc, &r.item) != nil {
			return nil, params, errCatalogProjection
		}
		after = row.EntityID
		params.Ids = append(params.Ids, row.EntityID)
		addLabels(r.item.Metafields)
		if row.EntityType == "variation" {
			if json.Unmarshal(row.ParentDoc, &r.parent) != nil {
				return nil, params, errCatalogProjection
			}
			if parent, err := strconv.ParseInt(r.item.Parent, 10, 64); err == nil {
				params.Ids = append(params.Ids, parent)
			}
			addLabels(r.parent.Metafields)
			for _, opt := range r.item.Options {
				params.OptionValueIds = append(params.OptionValueIds, opt.ValueID)
			}
		} else {
			r.parent = r.item
		}
	}
	return page, params, nil
}

func indexFeedTranslations(fields []sqlc.FeedPageTranslationsRow) feedTranslations {
	translations := feedTranslations{products: map[int64]map[string]string{}, options: map[int64]string{}, labels: map[int64]string{}}
	for _, t := range fields {
		switch t.ObjectType {
		case "product":
			if translations.products[t.ObjectID] == nil {
				translations.products[t.ObjectID] = map[string]string{}
			}
			translations.products[t.ObjectID][t.Field] = t.Value
		case "product_option_value":
			if t.Field == "name" {
				translations.options[t.ObjectID] = t.Value
			}
		case "metafield_value":
			if t.Field == "label" {
				translations.labels[t.ObjectID] = t.Value
			}
		}
	}
	return translations
}

func catalogPage(ctx context.Context, tx pgx.Tx, m GenerationMarket, after int64, reserve bool, emit func(GenerationItem) error) (int64, error) {
	q := sqlc.New(tx)
	scope := FeedClaimScope{m.Store, m.SourceID, m.Generation}
	if reserve {
		if _, err := q.FenceFeedClaims(ctx, sqlc.FenceFeedClaimsParams{ExpectedSourceID: m.SourceID, Generation: m.Generation}); err != nil {
			return 0, err
		}
	}
	rows, err := q.FeedCatalogPage(ctx, after)
	if err != nil || len(rows) == 0 {
		return after, err
	}
	page, params, err := decodeCatalogPage(rows, after, m)
	if err != nil {
		return 0, err
	}
	after = rows[len(rows)-1].EntityID
	cfg, err := q.FeedCatalogPolicy(ctx, params.Ids)
	if err != nil {
		return 0, err
	}
	policy, err := pricing.DecodeCatalogPolicy(cfg.Markets, cfg.Catalogs, cfg.ItemPrices)
	if err != nil {
		return 0, err
	}
	fields, err := q.FeedPageTranslations(ctx, params)
	if err != nil {
		return 0, err
	}
	translations := indexFeedTranslations(fields)
	var items []catalogItem
	var itemIDs, groupIDs []productfeed.Candidate
	for i := range page {
		p, include, err := projectFeedItem(&page[i], m, policy, translations)
		if err != nil {
			return 0, err
		}
		if !include {
			continue
		}
		items = append(items, p)
		itemIDs = append(itemIDs, p.id)
		if p.group.OwnerID != 0 {
			groupIDs = append(groupIDs, p.group)
		}
	}
	claims := func(kind string, candidates []productfeed.Candidate) (map[int64]string, error) {
		if len(candidates) == 0 {
			return nil, nil
		}
		if !reserve {
			return ReadFeedClaimPageTx(ctx, tx, scope, m.Rule, kind, candidates)
		}
		seen := map[int64]bool{}
		var owners []int64
		for _, v := range candidates {
			if !seen[v.OwnerID] {
				owners = append(owners, v.OwnerID)
				seen[v.OwnerID] = true
			}
		}
		return ResolveFeedClaimPageTx(ctx, tx, scope, m.Rule, kind, owners)
	}
	claimed, err := claims("item", itemIDs)
	if err != nil {
		return 0, err
	}
	groups, err := claims("group", groupIDs)
	if err != nil {
		return 0, err
	}
	if !reserve {
		for _, p := range items {
			p.item.ID = claimed[p.id.OwnerID]
			p.item.GroupID = groups[p.group.OwnerID]
			if err := emit(p.item); err != nil {
				return 0, err
			}
		}
	}
	return after, nil
}
