package marketpricing

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/markets"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

var ErrCatalogLegacyRoute = errors.New("use the Catalogs editor for this store")

// settingsRow is the store's catalog settings: their version and the catalog definitions.
type settingsRow struct {
	Version  uuid.UUID
	Catalogs []byte
}

func catalogSettings(row settingsRow) (CatalogSettings, error) {
	out := CatalogSettings{Version: row.Version.String()}
	err := json.Unmarshal(row.Catalogs, &out.Catalogs)
	return out, err
}

// catalogWrite runs f in a transaction that holds the store's catalog settings, which are created on first
// use: catalog writes, price patches and a market save's reconciliation run one at a time.
func (s *Service) catalogWrite(ctx context.Context, store uuid.UUID, f func(*sqlc.Queries, settingsRow) error) error {
	return pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		row, err := lockCatalogSettings(ctx, q, store)
		if err != nil {
			return err
		}
		return f(q, row)
	})
}

func lockCatalogSettings(ctx context.Context, q *sqlc.Queries, store uuid.UUID) (settingsRow, error) {
	if err := q.EnsureNativeCatalogSettings(ctx); err != nil {
		return settingsRow{}, err
	}
	row, err := q.LockNativeCatalogSettings(ctx)
	return settingsRow{Version: row.Version, Catalogs: row.Catalogs}, err
}

func (s *Service) pgCatalogs(ctx context.Context, store uuid.UUID) (out CatalogSettings, err error) {
	err = s.catalogWrite(ctx, store, func(_ *sqlc.Queries, row settingsRow) error {
		var e error
		out, e = catalogSettings(row)
		return e
	})
	return
}

func (s *Service) savePGCatalogs(ctx context.Context, actor audit.Actor, in SaveCatalogsInput) (before, out CatalogSettings, err error) {
	err = s.catalogWrite(ctx, actor.StoreID, func(q *sqlc.Queries, row settingsRow) error {
		if e := checkCatalogVersion(row, in.ExpectedVersion); e != nil {
			return e
		}
		var e error
		if before, e = catalogSettings(row); e != nil {
			return e
		}
		marketRow, e := q.GetStoreMarkets(ctx)
		if e != nil {
			if errors.Is(e, pgx.ErrNoRows) {
				return invalidList("Save Markets before assigning catalogs.")
			}
			return e
		}
		var rows []Market
		if e := json.Unmarshal(marketRow.Markets, &rows); e != nil {
			return e
		}
		if e := validateCatalogs(in.Catalogs, before.Catalogs, rows); e != nil {
			return e
		}
		if err := audit.CheckSupportReplacement(actor, before.Catalogs, in.Catalogs, func(c Catalog) string { return c.ID }); err != nil {
			return err
		}
		if in.Catalogs == nil {
			in.Catalogs = []Catalog{}
		}
		raw, e := json.Marshal(in.Catalogs)
		if e != nil {
			return e
		}
		version, e := q.ReplaceNativeCatalogSettings(ctx, sqlc.ReplaceNativeCatalogSettingsParams{ExpectedVersion: row.Version, Catalogs: raw})
		if e != nil {
			return e
		}
		out = CatalogSettings{Version: version.String(), Catalogs: in.Catalogs}
		return nil
	})
	return
}

func directCatalogMarkets(markets []Market) map[string]Market {
	eligible := make(map[string]Market)
	for _, m := range markets {
		if !m.Primary && (m.Inheritance == nil || m.Inheritance.Catalogs != "inherit") {
			eligible[m.ID] = m
		}
	}
	return eligible
}

// ReconcileCatalogs runs first in the market save's transaction, holding the catalog settings: a market
// that is gone, or no longer has catalogs of its own, loses its catalog assignment.
func (p *Policy) ReconcileCatalogs(ctx context.Context, tx pgx.Tx, store uuid.UUID, before, after []Market) error {
	q := sqlc.New(tx)
	if _, err := lockCatalogSettings(ctx, q, store); err != nil {
		return err
	}
	// A newly custom or recreated market cannot reclaim a dormant assignment.
	prior := directCatalogMarkets(before)
	var keep []string
	for id := range directCatalogMarkets(after) {
		if _, ok := prior[id]; ok {
			keep = append(keep, id)
		}
	}
	return q.RetainCatalogMarketAssignments(ctx, keep)
}

var _ markets.Policy = (*Policy)(nil)

func validateCatalogs(catalogs, prior []Catalog, markets []Market) error {
	eligible := directCatalogMarkets(markets)
	seen := make(map[string]bool)
	for i := range catalogs {
		c := &catalogs[i]
		c.Name = strings.TrimSpace(c.Name)
		if seen[c.ID] || c.Name == "" {
			return invalidList("Catalog IDs must be distinct and names cannot be empty.")
		}
		seen[c.ID] = true
		if i := slices.IndexFunc(prior, func(old Catalog) bool { return old.ID == c.ID }); i >= 0 &&
			(prior[i].Currency != c.Currency || prior[i].CurrencyDecimals != c.CurrencyDecimals) {
			return invalidList("Existing catalog currency and precision cannot change.")
		}
		if c.ProductIDs == nil {
			c.ProductIDs = []int64{}
		}
		if c.MarketIDs == nil {
			c.MarketIDs = []string{}
		}
		if slices.ContainsFunc(c.ProductIDs, func(id int64) bool { return id < 1 }) {
			return invalidList("Catalog product IDs must be positive.")
		}
		parents, variants := make(map[int64]bool), make(map[int64]bool)
		for _, ex := range c.ExcludedVariants {
			if parents[ex.ProductID] {
				return invalidList("List each product's excluded variants once.")
			}
			parents[ex.ProductID] = true
			for _, id := range ex.VariantIDs {
				if id < 1 || variants[id] || id == ex.ProductID {
					return invalidList("Excluded variant IDs must be positive and distinct.")
				}
				variants[id] = true
			}
		}
		for _, id := range c.MarketIDs {
			m, ok := eligible[id]
			if !ok || m.Currency != c.Currency || m.CurrencyDecimals != c.CurrencyDecimals {
				return invalidList("Assign a custom non-primary market once, using its currency and precision.")
			}
			delete(eligible, id)
		}
	}
	if len(eligible) != 0 {
		return invalidList("Every non-primary market with custom catalogs needs a direct assignment.")
	}
	return nil
}

func checkCatalogVersion(row settingsRow, version string) error {
	if row.Version.String() != version {
		return &adminerr.ConflictError{CurrentVersion: row.Version.String()}
	}
	return nil
}

func readCatalogPrices(ctx context.Context, q *sqlc.Queries, store uuid.UUID, catalog string, ids []int64) (CatalogPrices, error) {
	rows, err := q.GetNativeCatalogPrices(ctx, sqlc.GetNativeCatalogPricesParams{CatalogID: catalog, Ids: ids})
	if err != nil {
		return CatalogPrices{}, err
	}
	byID := make(map[int64]CatalogPrice, len(rows))
	for _, row := range rows {
		p := CatalogPrice{ProductID: row.ConcreteID}
		if row.Price.Valid {
			p.Price = &row.Price.String
		}
		if row.CompareAtPrice.Valid {
			p.CompareAtPrice = &row.CompareAtPrice.String
		}
		var tiers []CatalogQuantityPrice
		if err := json.Unmarshal(row.QuantityPrices, &tiers); err != nil {
			return CatalogPrices{}, err
		}
		if len(tiers) > 0 {
			p.QuantityPrices = &tiers
		}
		byID[row.ConcreteID] = p
	}

	out := CatalogPrices{Catalog: catalog, Prices: make([]CatalogPrice, 0, len(ids))}
	seen := make(map[int64]bool, len(ids))
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		p := byID[id]
		p.ProductID = id
		out.Prices = append(out.Prices, p)
	}
	return out, nil
}

func (s *Service) pgCatalogPrices(ctx context.Context, store uuid.UUID, catalog string, ids []int64) (out CatalogPrices, err error) {
	if len(ids) == 0 {
		return out, invalidList("Provide at least one product ID.")
	}
	if slices.ContainsFunc(ids, func(id int64) bool { return id < 1 }) {
		return out, invalidList("Product IDs must be positive.")
	}
	err = pgx.BeginTxFunc(ctx, s.deps.DB, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		row, e := q.GetNativeCatalogSettings(ctx)
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrCatalogMissing
		}
		if e != nil {
			return e
		}
		settings, e := catalogSettings(settingsRow{Version: row.Version, Catalogs: row.Catalogs})
		if e != nil {
			return e
		}
		if !slices.ContainsFunc(settings.Catalogs, func(c Catalog) bool { return c.ID == catalog }) {
			return ErrCatalogMissing
		}
		out, e = readCatalogPrices(ctx, q, store, catalog, ids)
		return e
	})
	return
}

func (s *Service) savePGCatalogPrices(ctx context.Context, store uuid.UUID, catalog, version string, prices []CatalogPrice) (out CatalogPrices, err error) {
	err = s.catalogWrite(ctx, store, func(q *sqlc.Queries, row settingsRow) error {
		if e := checkCatalogVersion(row, version); e != nil {
			return e
		}
		settings, e := catalogSettings(row)
		if e != nil {
			return e
		}
		i := slices.IndexFunc(settings.Catalogs, func(c Catalog) bool { return c.ID == catalog })
		if i < 0 {
			return ErrCatalogMissing
		}
		decimals := settings.Catalogs[i].CurrencyDecimals
		seen := make(map[int64]bool, len(prices))
		requestedIDs := make([]int64, 0, len(prices))
		patch := make([]map[string]any, 0, len(prices))
		for _, p := range prices {
			if p.ProductID < 1 || seen[p.ProductID] {
				return invalidList("Use distinct, positive product or variant IDs.")
			}
			seen[p.ProductID] = true
			requestedIDs = append(requestedIDs, p.ProductID)
			item := map[string]any{"product_id": p.ProductID, "price": p.Price}
			if !p.PreserveCompareAt {
				item["compare_at_price"] = p.CompareAtPrice
			}
			for _, amount := range []*string{p.Price, p.CompareAtPrice} {
				if amount != nil {
					if _, ok := minorUnits(*amount, decimals); !ok {
						return invalidList("Use the catalog currency precision for fixed prices.")
					}
				}
			}
			if p.QuantityPrices != nil {
				quantity, last := 1, int64(1<<63-1)
				for _, tier := range *p.QuantityPrices {
					n, ok := minorUnits(tier.Price, decimals)
					if !ok || tier.MinimumQuantity <= quantity || tier.MinimumQuantity > 999 || n > last {
						return invalidList("Price breaks need increasing quantities and nonincreasing prices in the catalog currency.")
					}
					quantity, last = tier.MinimumQuantity, n
				}
				item["quantity_prices"] = *p.QuantityPrices
			}
			patch = append(patch, item)
		}
		raw, e := json.Marshal(patch)
		if e != nil {
			return e
		}
		if _, e = q.PatchNativeCatalogPrices(ctx, sqlc.PatchNativeCatalogPricesParams{ExpectedVersion: row.Version, CatalogID: catalog, Prices: raw}); e != nil {
			return e
		}
		out, e = readCatalogPrices(ctx, q, store, catalog, requestedIDs)
		return e
	})
	return
}

// The catalog editor uses preview/apply even for an inline price edit: the apply must name the preview
// the merchant saw (optimistic concurrency), and its changed rows are written in the same transaction.
func (s *Service) pgCatalogPriceList(ctx context.Context, store uuid.UUID, catalog string, in PriceListInput, token string) (out PriceListResult, err error) {
	if in.List == nil || in.CSV != "" || in.XLSX != nil || slices.Contains(in.List.Fields, PriceFieldPublished) ||
		slices.ContainsFunc(in.List.Rows, func(r PriceListRow) bool { return r.ProductID < 1 }) {
		return out, ErrCatalogLegacyRoute
	}
	list, err := in.read()
	if err != nil {
		return out, err
	}
	err = s.catalogWrite(ctx, store, func(q *sqlc.Queries, row settingsRow) error {
		settings, e := catalogSettings(row)
		if e != nil {
			return e
		}
		i := slices.IndexFunc(settings.Catalogs, func(c Catalog) bool { return c.ID == catalog })
		if i < 0 {
			return ErrCatalogMissing
		}
		def := settings.Catalogs[i]
		lookup := func(ctx context.Context, store uuid.UUID, catalog string, ids []int64, _ []string) ([]priceItem, []priceItem, error) {
			// The items are the store's own products and variants.
			items, err := q.NativeCatalogEditorItems(ctx, ids)
			if err != nil {
				return nil, nil, err
			}
			prices, err := readCatalogPrices(ctx, q, store, catalog, ids)
			if err != nil {
				return nil, nil, err
			}
			byID := make(map[int64]CatalogPrice, len(prices.Prices))
			for _, p := range prices.Prices {
				byID[p.ProductID] = p
			}
			out := make([]priceItem, 0, len(items))
			for _, item := range items {
				p := byID[item.EntityID]
				parent := item.EntityID
				if item.Kind == "variation" {
					parent = item.ParentID
				}
				included := slices.Contains(def.ProductIDs, parent) == (def.Selection == "selected")
				if included && item.Kind == "variation" {
					included = !slices.ContainsFunc(def.ExcludedVariants, func(ex CatalogVariantExclusion) bool {
						return ex.ProductID == parent && slices.Contains(ex.VariantIDs, item.EntityID)
					})
				}
				itemPrice := priceItem{ProductID: item.EntityID, ParentID: parent, SKU: item.Sku, Product: item.Product, Variant: item.Variant, Type: item.Kind, Included: included, Price: p.Price, CompareAtPrice: p.CompareAtPrice}
				if p.QuantityPrices != nil {
					itemPrice.QuantityPrices = *p.QuantityPrices
				}
				out = append(out, itemPrice)
			}
			return out, nil, nil
		}
		out, e = previewPriceList(ctx, store, settings.Version, def, list, lookup)
		if e != nil || token == "" {
			return e
		}
		if subtle.ConstantTimeCompare([]byte(out.Token), []byte(token)) != 1 {
			return ErrPriceListStale
		}
		if !out.Valid {
			return invalidList("Fix the rows with errors and preview again. Nothing was saved.")
		}
		out.Token = ""
		var changed []CatalogPrice
		for i := range out.Rows {
			if out.Rows[i].priceChange {
				changed = append(changed, *out.Rows[i].After)
				out.Rows[i].Status = RowSaved
			}
		}
		if len(changed) > 0 {
			raw, e := json.Marshal(changed)
			if e != nil {
				return e
			}
			if _, e := q.PatchNativeCatalogPrices(ctx, sqlc.PatchNativeCatalogPricesParams{ExpectedVersion: row.Version, CatalogID: catalog, Prices: raw}); e != nil {
				return e
			}
		}
		out.Summary = summarize(out.Rows)
		return nil
	})
	if err != nil {
		return PriceListResult{}, err
	}
	return out, nil
}
