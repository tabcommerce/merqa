package marketpricing

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/markets"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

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
	if _, err := q.LockNativeCatalogSettings(ctx); err != nil {
		return settingsRow{}, err
	}
	row, err := q.GetNativeCatalogSettings(ctx)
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
	var dbErr *pgconn.PgError
	if errors.As(err, &dbErr) && dbErr.ConstraintName == "location_catalog" {
		return before, CatalogSettings{}, invalidList("Reassign company locations before deleting their catalog.")
	}
	if errors.As(err, &dbErr) && (dbErr.Code == "23503" || dbErr.Code == "23502" || dbErr.Code == "23505") {
		err = invalidList("Choose existing products and variants of the specified parent once.")
	}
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
		p := CatalogPrice{ProductID: row.ConcreteID, SaleItemID: row.SaleItemID, PriceVersion: row.PriceVersion}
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

func (s *Service) savePGCatalogPrices(ctx context.Context, a audit.Actor, catalog, version string, key uuid.UUID, prices []CatalogPrice) (out CatalogPrices, err error) {
	keep := make([]bool, len(prices))
	for i, p := range prices {
		keep[i] = p.PreserveCompareAt
	}
	intent := []any{"patch", catalog, version, prices, keep}
	err = s.priceCommand(ctx, a, key, intent, &out, func(q *sqlc.Queries, row settingsRow) error {
		store := a.StoreID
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
		ids := make([]uuid.UUID, len(prices))
		for i, p := range prices {
			ids[i] = p.SaleItemID
		}
		targets, e := q.NativeCatalogEditorItems(ctx, ids)
		if e != nil {
			return e
		}
		if len(targets) != len(prices) {
			return invalidList("Choose distinct active simple products or published variants.")
		}
		numbers := targetNumbers(targets)
		requestedIDs := make([]int64, len(prices))
		prices = slices.Clone(prices)
		for i, p := range prices {
			requestedIDs[i] = numbers[p.SaleItemID]
			prices[i].ProductID = requestedIDs[i]
		}
		current, e := readCatalogPrices(ctx, q, store, catalog, requestedIDs)
		if e != nil {
			return e
		}
		if e = writeCatalogPrices(ctx, q, settings.Catalogs[i], targets, current.Prices, prices); e != nil {
			return e
		}
		out, e = readCatalogPrices(ctx, q, store, catalog, requestedIDs)
		return e
	})
	return
}

// Both direct edits and preview/apply resolve and lock the owners before
// reading current prices. Only the immutable item key crosses the SQL write boundary.
func writeCatalogPrices(ctx context.Context, q *sqlc.Queries, catalog Catalog, targets []sqlc.NativeCatalogEditorItemsRow, current, changes []CatalogPrice) error {
	type patch struct {
		SaleItemID     uuid.UUID              `json:"sale_item_id"`
		Price          *string                `json:"price"`
		CompareAtPrice *string                `json:"compare_at_price"`
		QuantityPrices []CatalogQuantityPrice `json:"quantity_prices"`
	}
	ids := make(map[int64]uuid.UUID, len(targets))
	for _, t := range targets {
		ids[t.EntityID] = t.SaleItemID
	}
	before := make(map[int64]CatalogPrice, len(current))
	for _, p := range current {
		before[p.ProductID] = p
	}
	batch := make([]patch, 0, len(changes))
	for _, change := range changes {
		id, ok := ids[change.ProductID]
		if !ok {
			return invalidList("Select a distinct active simple product or published variant.")
		}
		delete(ids, change.ProductID)
		old := before[change.ProductID]
		if id != change.SaleItemID || old.SaleItemID != id || old.PriceVersion != change.PriceVersion {
			return ErrPriceListStale
		}
		if change.PreserveCompareAt {
			change.CompareAtPrice = old.CompareAtPrice
		}
		if change.QuantityPrices == nil {
			change.QuantityPrices = old.QuantityPrices
		}
		tiers := []CatalogQuantityPrice{}
		if change.QuantityPrices != nil && len(*change.QuantityPrices) > 0 {
			tiers = *change.QuantityPrices
		}
		row := PriceListRow{ProductID: change.ProductID, Price: change.Price, CompareAtPrice: change.CompareAtPrice, QuantityPrices: tiers}
		if issues := validatePriceRow(row, map[string]bool{PriceFieldPrice: true, PriceFieldCompareAt: true, PriceFieldTiers: true}, catalog); len(issues) > 0 {
			return invalidList("%s", issues[0])
		}
		if issue := firstBreakIssue(change, catalog.CurrencyDecimals); issue != "" {
			return invalidList("%s", issue)
		}
		batch = append(batch, patch{id, change.Price, change.CompareAtPrice, tiers})
	}
	raw, err := json.Marshal(batch)
	if err != nil {
		return err
	}
	if err := q.PatchNativeCatalogPrices(ctx, sqlc.PatchNativeCatalogPricesParams{CatalogID: catalog.ID, Prices: raw}); err != nil {
		return err
	}
	return q.InsertNativeCatalogTiers(ctx, sqlc.InsertNativeCatalogTiersParams{CatalogID: catalog.ID, Prices: raw})
}

// The catalog editor uses preview/apply even for an inline price edit: the apply must name the preview
// the merchant saw (optimistic concurrency), and its changed rows are written in the same transaction.
func (s *Service) pgCatalogPriceList(ctx context.Context, a audit.Actor, catalog string, in PriceListInput, token string) (out PriceListResult, err error) {
	store := a.StoreID
	if in.List == nil || in.CSV != "" || in.XLSX != nil || slices.Contains(in.List.Fields, PriceFieldPublished) {
		return out, invalidList("Supply a structured list of price changes.")
	}
	list, err := in.read()
	if err != nil {
		return out, err
	}
	list.Rows = slices.Clone(list.Rows)
	apply := func(q *sqlc.Queries, row settingsRow) error {
		if e := checkCatalogVersion(row, in.ExpectedVersion); e != nil {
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
		def := settings.Catalogs[i]
		keys := make([]uuid.UUID, len(list.Rows))
		for i, r := range list.Rows {
			keys[i] = r.SaleItemID
		}
		items, e := q.NativeCatalogEditorItems(ctx, keys)
		if e != nil {
			return e
		}
		numbers := targetNumbers(items)
		for i, key := range keys {
			list.Rows[i].ProductID = numbers[key]
		}
		var current []CatalogPrice
		lookup := func(ctx context.Context, store uuid.UUID, catalog string, ids []int64, _ []string) ([]priceItem, []priceItem, error) {
			prices, err := readCatalogPrices(ctx, q, store, catalog, ids)
			if err != nil {
				return nil, nil, err
			}
			current = prices.Prices
			byID := make(map[int64]CatalogPrice, len(prices.Prices))
			for _, p := range prices.Prices {
				byID[p.ProductID] = p
			}
			for _, r := range list.Rows {
				if p, ok := byID[r.ProductID]; ok && (r.ExpectedPriceVersion != p.PriceVersion || r.SaleItemID != p.SaleItemID) {
					return nil, nil, ErrPriceListStale
				}
			}
			out := make([]priceItem, 0, len(items))
			for _, item := range items {
				p := byID[item.EntityID]
				out = append(out, editorPriceItem(def, item, p))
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
			if e := writeCatalogPrices(ctx, q, def, items, current, changed); e != nil {
				return e
			}
			// Return the versions committed by this command, including clears.
			// Replay uses the stored receipt, not the versions of a later edit.
			ids := make([]int64, len(changed))
			for i, price := range changed {
				ids[i] = price.ProductID
			}
			saved, e := readCatalogPrices(ctx, q, store, catalog, ids)
			if e != nil {
				return e
			}
			versions := make(map[uuid.UUID]string, len(saved.Prices))
			for _, price := range saved.Prices {
				versions[price.SaleItemID] = price.PriceVersion
			}
			for i := range out.Rows {
				if out.Rows[i].priceChange {
					after := out.Rows[i].After
					after.PriceVersion = versions[after.SaleItemID]
					if after.PriceVersion == "" || after.PriceVersion == "absent" {
						return ErrPriceListStale
					}
				}
			}
		}
		out.Summary = summarize(out.Rows)
		return nil
	}
	if token == "" {
		err = s.catalogWrite(ctx, store, apply)
	} else {
		err = s.priceCommand(ctx, a, in.RequestKey, []any{"apply", catalog, in, token}, &out, apply)
	}
	if err != nil {
		return PriceListResult{}, err
	}
	return out, nil
}

func editorPriceItem(def Catalog, item sqlc.NativeCatalogEditorItemsRow, p CatalogPrice) priceItem {
	parent := item.ParentID
	included := slices.Contains(def.ProductIDs, parent) == (def.Selection == "selected")
	if included && item.Kind == "variation" {
		included = !slices.ContainsFunc(def.ExcludedVariants, func(ex CatalogVariantExclusion) bool {
			return ex.ProductID == parent && slices.Contains(ex.VariantIDs, item.EntityID)
		})
	}
	itemPrice := priceItem{PriceVersion: p.PriceVersion, SaleItemID: item.SaleItemID, ProductID: item.EntityID, ParentID: parent, SKU: item.Sku, Product: item.Product, Variant: item.Variant, Type: item.Kind, Included: included, Price: p.Price, CompareAtPrice: p.CompareAtPrice}
	if p.QuantityPrices != nil {
		itemPrice.QuantityPrices = *p.QuantityPrices
	}
	return itemPrice
}

func targetNumbers(items []sqlc.NativeCatalogEditorItemsRow) map[uuid.UUID]int64 {
	ids := make(map[uuid.UUID]int64, len(items))
	for _, t := range items {
		ids[t.SaleItemID] = t.EntityID
	}
	return ids
}

// The settings row also serializes first use of a request key. Replay before
// version checks so a lost response is recoverable after subsequent edits.
func (s *Service) priceCommand(ctx context.Context, a audit.Actor, key uuid.UUID, intent, out any, apply func(*sqlc.Queries, settingsRow) error) error {
	if key == uuid.Nil {
		return invalidList("Supply a request key.")
	}
	data, err := json.Marshal([]any{a.UserID, a.IntegrationID, intent})
	if err != nil {
		return err
	}
	digest := sha256.Sum256(data)
	return s.catalogWrite(ctx, a.StoreID, func(q *sqlc.Queries, row settingsRow) error {
		receipt, err := q.GetCatalogPriceReceipt(ctx, key)
		if err == nil {
			if !bytes.Equal(receipt.Intent, digest[:]) {
				return ErrPriceListStale
			}
			return json.Unmarshal(receipt.Response, out)
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if err := apply(q, row); err != nil {
			return err
		}
		response, err := json.Marshal(out)
		if err != nil {
			return err
		}
		return q.RecordCatalogPriceReceipt(ctx, sqlc.RecordCatalogPriceReceiptParams{RequestKey: key, Intent: digest[:], Response: response})
	})
}

// Resolve the inclusion policy and amounts at one consistent snapshot, then
// release the database connection before encoding the spreadsheet.
func (s *Service) ExportCatalogPriceList(ctx context.Context, store uuid.UUID, catalogID, scope, format string) (PriceListExport, error) {
	if !slices.Contains([]string{"all", "included", "priced"}, scope) || (format != "csv" && format != "xlsx") {
		return PriceListExport{}, invalidList("Choose a valid export scope and format.")
	}
	var def Catalog
	var items []priceItem
	err := pgx.BeginTxFunc(ctx, s.deps.DB, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		row, err := q.GetNativeCatalogSettings(ctx)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrCatalogMissing
		}
		if err != nil {
			return err
		}
		settings, err := catalogSettings(settingsRow{Version: row.Version, Catalogs: row.Catalogs})
		if err != nil {
			return err
		}
		index := slices.IndexFunc(settings.Catalogs, func(c Catalog) bool { return c.ID == catalogID })
		if index < 0 {
			return ErrCatalogMissing
		}
		def = settings.Catalogs[index]
		rows, err := q.NativeCatalogExport(ctx, sqlc.NativeCatalogExportParams{CatalogID: catalogID, Scope: scope})
		if err != nil {
			return err
		}
		if len(rows) > MaxPriceListRows {
			return invalidList("Select a smaller scope for this export.")
		}
		for _, r := range rows {
			item := priceItem{ProductID: r.ProductID, ParentID: r.ProductID, Product: r.Product, Variant: r.Variant, SKU: r.Sku, Included: r.Included}
			if r.VariantID > 0 {
				item.ProductID = r.VariantID
			}
			if r.Price.Valid {
				item.Price = &r.Price.String
			}
			if r.CompareAtPrice.Valid {
				item.CompareAtPrice = &r.CompareAtPrice.String
			}
			if err := json.Unmarshal(r.QuantityPrices, &item.QuantityPrices); err != nil {
				return err
			}
			items = append(items, item)
		}
		return nil
	})
	if err != nil {
		return PriceListExport{}, err
	}
	out := PriceListExport{Format: format, Filename: catalogID + "." + format, Rows: len(items)}
	if format == "csv" {
		out.CSV, err = encodePriceListCSV(def, items)
	} else {
		out.XLSX, err = encodePriceListXLSX(def, items)
	}
	return out, err
}
