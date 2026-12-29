package discovery

import (
	"context"
	"math/big"
	"slices"
	"strings"
	"time"

	"tabcommerce.io/domain/commerce/catalogstock"
	"tabcommerce.io/domain/commerce/pricing"
	"tabcommerce.io/domain/storefront/data"
)

// A condition occupies one bit. A concrete offer inherits the product bits.
// With exactly one missing bit it contributes only to that field's facet.
type fact struct {
	field *field
	value *value
}
type record struct {
	facts []fact
}

func (r *record) add(f *field, v *value) {
	r.facts = append(r.facts, fact{f, v})
}
func (r *record) matches() uint32 {
	var bits uint32
	for _, x := range r.facts {
		if x.value.selected {
			bits |= x.field.bit
		}
	}
	return bits
}
func (r *record) count(id int64, missing uint32) {
	for _, x := range r.facts {
		if missing&^x.field.bit == 0 {
			x.field.count(x.value, id)
		}
	}
}

type product struct {
	record
	offers []*record
	lowest int64
	priced bool
}

type Catalog struct {
	Q      *Queries
	Market catalogstock.Market
	Shop   catalogstock.NativeShopRow
	Locale string
}

func (c Catalog) match(ctx context.Context, ids []int64, fs *filters, catalogs bool, sort string) ([]int64, error) {
	rows, err := c.Q.Offers(ctx, OffersParams{Ids: ids, Track: c.Shop.ManageStockEnabled})
	if err != nil {
		return nil, err
	}
	var rules []pricing.TaxRule
	if c.Market.DisplayShop != c.Shop.PricesIncludeTax {
		rules, _, err = catalogstock.New(c.Q.db).TaxRules(ctx)
		if err != nil {
			return nil, err
		}
	}
	parents := map[int64]*product{}
	variants := make(map[int64]*record, len(rows))
	records := make([]record, len(rows))
	prices := map[string]catalogstock.Price{}
	formatted := map[int64]*value{}
	price, stock := fs.keys["price"], fs.keys["availability"]
	var yes, no *value
	if stock != nil {
		yes = stock.intern("1", data.FilterLabel(c.Locale, "In stock"), 0)
		no = stock.intern("0", data.FilterLabel(c.Locale, "Out of stock"), 0)
	}
	scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(c.Market.Money.Decimals)), nil)
	for i, r := range rows {
		offer, ok := prices[r.Amount]
		if !ok {
			var listed bool
			offer, listed, err = c.Market.StorefrontPrice(r.ProductID, r.VariantID, r.Amount, "")
			if err != nil {
				return nil, err
			}
			if !listed {
				continue
			}
			if !catalogs && r.Amount != "" {
				prices[r.Amount] = offer
			}
		}
		if offer.Visible && r.TaxClass != "-" && c.Market.DisplayShop != c.Shop.PricesIncludeTax {
			if err = catalogstock.DisplayPrice(&offer, c.Shop, c.Market, r.TaxClass, rules); err != nil {
				return nil, err
			}
		}
		p := parents[r.ProductID]
		if p == nil {
			p = &product{}
			parents[r.ProductID] = p
		}
		if offer.Visible && (!p.priced || offer.Unit < p.lowest) {
			p.lowest, p.priced = offer.Unit, true
		}
		v := &records[i]
		p.offers = append(p.offers, v)
		if r.VariantID != 0 {
			variants[r.VariantID] = v
		}
		if stock != nil {
			if offer.Visible && r.Available {
				v.add(stock, yes)
			} else {
				v.add(stock, no)
			}
		}
		if price != nil && offer.Visible {
			x := formatted[offer.Unit]
			if x == nil {
				amount := new(big.Rat).SetFrac(big.NewInt(offer.Unit), scale).FloatString(c.Market.Money.Decimals)
				x = price.intern(amount, amount, 0)
				formatted[offer.Unit] = x
			}
			v.add(price, x)
		}
	}
	if len(fs.options) > 0 {
		choices, e := c.Q.Choices(ctx, ChoicesParams{Ids: ids, Names: fs.options})
		if e != nil {
			return nil, e
		}
		for _, x := range choices {
			v := variants[x.VariantID]
			if v == nil {
				continue
			}
			f := fs.keys["option:"+strings.ToLower(x.OptionName)]
			if f == nil {
				continue
			}
			if f.source.id == 0 || x.OptionID < f.source.id {
				f.source = label{"product_option", x.OptionID, x.OptionName}
				if !f.custom {
					f.Label = x.OptionName
				}
			}
			v.add(f, f.intern(x.ValueName, x.ValueName, x.ValueID))
		}
	}
	if len(fs.ids) > 0 {
		fields, e := c.Q.Fields(ctx, FieldsParams{Ids: ids, Defs: fs.ids})
		if e != nil {
			return nil, e
		}
		for _, x := range fields {
			p := parents[x.ProductID]
			if p == nil {
				continue
			}
			r := &p.record
			if x.VariantID != 0 {
				r = variants[x.VariantID]
				if r == nil {
					continue
				}
			}
			f := fs.defs[x.DefinitionID]
			raw := x.ValueText
			if f.Type == "boolean" {
				switch raw {
				case "true":
					raw = "1"
				case "false":
					raw = "0"
				default:
					continue
				}
			}
			r.add(f, f.intern(raw, raw, 0))
		}
	}
	if fs.keys["brand"] != nil || fs.keys["tag"] != nil {
		terms, e := c.Q.Terms(ctx, ids)
		if e != nil {
			return nil, e
		}
		for _, x := range terms {
			f, p := fs.keys[x.Kind], parents[x.ProductID]
			if f != nil && p != nil {
				p.add(f, f.intern(x.Slug, x.Label, 0))
			}
		}
	}
	if err := fs.resolveLists(); err != nil {
		return nil, err
	}
	var found []int64
	for _, id := range ids {
		p := parents[id]
		if p == nil {
			continue
		}
		matched := false
		parentBits := p.matches()
		for _, v := range p.offers {
			missing := fs.required &^ (parentBits | v.matches())
			if missing == 0 {
				matched = true
			}
			if missing&(missing-1) != 0 {
				continue
			}
			p.count(id, missing)
			v.count(id, missing)
		}
		if matched {
			found = append(found, id)
		}
	}
	if sort == "price-ascending" || sort == "price-descending" {
		slices.SortStableFunc(found, func(a, b int64) int {
			if parents[a].priced != parents[b].priced {
				if parents[a].priced {
					return -1
				}
				return 1
			}
			if sort == "price-descending" {
				a, b = b, a
			}
			if parents[a].lowest < parents[b].lowest {
				return -1
			}
			if parents[a].lowest > parents[b].lowest {
				return 1
			}
			return 0
		})
	}
	return found, nil
}

func (c Catalog) List(ctx context.Context, in data.ProductQuery) (*data.ProductQueryResult, []int64, error) {
	out, ids, err := c.Window(ctx, in)
	if err != nil {
		return nil, nil, err
	}
	size := in.PerPage
	if in.First > 0 {
		size = in.First
	}
	if size <= 0 {
		size = 24
	}
	size = min(size, 48)
	page := max(in.Page, 1)
	out.Page = page
	out.Pages = (len(ids) + size - 1) / size
	if in.First > 0 || in.After != "" {
		out.PageInfo = &data.CatalogPageInfo{HasPreviousPage: page > 1, HasNextPage: page < out.Pages}
	}
	start := len(ids)
	if page <= out.Pages {
		start = (page - 1) * size
	}
	return out, ids[start:min(start+size, len(ids))], ctx.Err()
}

// Window returns matching IDs up to the discovery limit, before pagination.
// Callers load full product data for just the selected slice.
func (c Catalog) Window(ctx context.Context, in data.ProductQuery) (*data.ProductQueryResult, []int64, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := c.Q.Budget(ctx); err != nil {
		return nil, nil, err
	}
	settings, err := c.Q.Settings(ctx)
	if err != nil {
		return nil, nil, err
	}
	in = in.Normalized()
	fs, err := c.Q.configure(ctx, settings.Filters, c.Locale, settings.SourceLocale, in.Filters)
	if err != nil {
		return nil, nil, err
	}
	out := &data.ProductQueryResult{FiltersAvailable: true, ResultsLimit: 25000, Facets: []data.Facet{}, Products: []data.Product{}}
	if in.Search != "" {
		out.ResultsLimit = 1000
	}
	filter, err := c.Market.ListingFilter()
	if err != nil {
		return nil, nil, err
	}
	ids, err := c.Q.Candidates(ctx, CandidatesParams{
		OpenCatalog: filter.Open, ProductIds: filter.Products, ExcludedVariants: filter.ExcludedVariants,
		Prefix: in.Prefix, MarketID: c.Market.ID, Locale: c.Locale, Search: in.Search,
		CollectionID: in.Collection, Sort: in.Sort, WindowSize: int32(out.ResultsLimit + 1),
	})
	if err != nil {
		return nil, nil, err
	}
	out.ResultsLimited = len(ids) > out.ResultsLimit
	if len(ids) > 5000 {
		if len(in.Filters) > 0 {
			return nil, nil, ErrCapacity
		}
		out.FiltersAvailable = false
		out.FiltersUnavailableReason = "collection_limit"
	} else {
		ids, err = c.match(ctx, ids[:min(len(ids), out.ResultsLimit)], fs, settings.Catalogs, in.Sort)
		if err != nil {
			return nil, nil, err
		}
		out.Facets, err = c.Q.facets(ctx, fs, c.Market.ID, c.Locale)
		if err != nil {
			return nil, nil, err
		}
	}
	out.Total = len(ids)
	ids = ids[:min(len(ids), out.ResultsLimit)]
	return out, ids, ctx.Err()
}

// RelatedIDs uses the same visibility and manual ordering as the listing.
// Prices and stock are projected once when the caller loads these IDs.
func (q *Queries) RelatedIDs(ctx context.Context, market catalogstock.Market, collection, exclude int64) ([]int64, error) {
	filter, err := market.ListingFilter()
	if err != nil {
		return nil, err
	}
	rows, err := q.Candidates(ctx, CandidatesParams{
		OpenCatalog: filter.Open, ProductIds: filter.Products, ExcludedVariants: filter.ExcludedVariants,
		CollectionID: collection, Sort: "manual", WindowSize: 5,
	})
	if err != nil {
		return nil, err
	}
	var ids []int64
	for _, id := range rows {
		if id != exclude && len(ids) < 4 {
			ids = append(ids, id)
		}
	}
	return ids, nil
}
