package marketpricing

import (
	"context"
	"errors"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

// ResolveCatalogPriceList parses before opening the transaction. Only the
// structured list returned for a fully valid file can go to the apply path.
func (s *Service) ResolveCatalogPriceList(ctx context.Context, store uuid.UUID, catalog string, in PriceListInput) (PriceListResult, *PriceList, error) {
	if in.List != nil || in.RequestKey != uuid.Nil {
		return PriceListResult{}, nil, invalidList("Supply a CSV file or an Excel workbook.")
	}
	list, err := in.read()
	if err != nil {
		return PriceListResult{}, nil, err
	}
	list.Fields = slices.DeleteFunc(list.Fields, func(f string) bool { return f == PriceFieldPublished })
	if len(list.Fields) == 0 {
		return PriceListResult{}, nil, invalidList("Use the catalog editor to change availability.")
	}
	var preview PriceListResult
	err = pgx.BeginTxFunc(ctx, s.deps.DB, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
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
		if settings.Version != in.ExpectedVersion {
			return ErrPriceListStale
		}
		i := slices.IndexFunc(settings.Catalogs, func(c Catalog) bool { return c.ID == catalog })
		if i < 0 {
			return ErrCatalogMissing
		}
		def := settings.Catalogs[i]
		lookup := func(ctx context.Context, store uuid.UUID, catalog string, ids []int64, skus []string) ([]priceItem, []priceItem, error) {
			for i, sku := range skus {
				skus[i] = skuKey(sku)
			}
			rows, e := q.NativeCatalogFileItems(ctx, sqlc.NativeCatalogFileItemsParams{Ids: ids, Skus: skus})
			if e != nil {
				return nil, nil, e
			}
			numbers := make([]int64, len(rows))
			for i, r := range rows {
				numbers[i] = r.EntityID
			}
			prices, e := readCatalogPrices(ctx, q, store, catalog, numbers)
			if e != nil {
				return nil, nil, e
			}
			if len(prices.Prices) != len(rows) {
				return nil, nil, ErrPriceListStale
			}
			items := make([]priceItem, len(rows))
			for i, r := range rows {
				if prices.Prices[i].SaleItemID != r.SaleItemID {
					return nil, nil, ErrPriceListStale
				}
				items[i] = editorPriceItem(def, sqlc.NativeCatalogEditorItemsRow(r), prices.Prices[i])
			}
			return items, items, nil
		}
		preview, err = previewPriceList(ctx, store, settings.Version, def, list, lookup)
		return err
	})
	if err != nil {
		return PriceListResult{}, nil, err
	}
	for i, row := range list.Rows {
		outcome := &preview.Rows[i]
		if row.Published != nil && outcome.Before != nil && *row.Published != outcome.IncludedBefore {
			outcome.Issues = append(outcome.Issues, "Published differs from the current catalog. Change availability in the catalog editor.")
			outcome.Status, outcome.After, outcome.IncludedAfter = RowInvalid, nil, nil
			preview.Valid = false
		}
		if outcome.Before != nil {
			list.Rows[i] = PriceListRow{Line: i + 1, SaleItemID: outcome.Before.SaleItemID, ExpectedPriceVersion: outcome.Before.PriceVersion, Price: row.Price, CompareAtPrice: row.CompareAtPrice, QuantityPrices: row.QuantityPrices}
		}
	}
	if !preview.Valid {
		preview.Token = ""
		preview.Summary = summarize(preview.Rows)
		return preview, nil, nil
	}
	return preview, &list, nil
}
