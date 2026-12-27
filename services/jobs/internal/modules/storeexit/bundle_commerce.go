package storeexit

import (
	"context"
	"encoding/json"
	"io"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"tabcommerce.io/jobs/internal/persistence/postgres/exitrestore"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
)

type commerceRow struct {
	Section string          `json:"section"`
	RowKey  json.RawMessage `json:"row_key"`
	Fact    json.RawMessage `json:"fact"`
}

func writeCommerceSections(w io.Writer, sections []string, fetch func(string, json.RawMessage) ([]commerceRow, error)) (int64, error) {
	var after json.RawMessage
	return writeRows(w, func() ([]commerceRow, error) {
		for len(sections) > 0 {
			page, err := fetch(sections[0], after)
			if err != nil {
				return nil, err
			}
			if len(page) > 0 {
				after = page[len(page)-1].RowKey
				return page, nil
			}
			sections = sections[1:]
			after = nil
		}
		return nil, nil
	})
}
func restoreCommerceRows(r io.Reader, n int64, insert func([]byte) (int64, error)) error {
	return restoreCommerceAt(r, n, time.Time{}, insert)
}

func restoreCommerceAt(r io.Reader, n int64, cutoff time.Time, insert func([]byte) (int64, error)) error {
	// Component triggers read their parent order. Separate the statements so a
	// child never depends on a sibling data-modifying CTE's execution order.
	group := func(row commerceRow) string {
		switch row.Section {
		case "orders", "order_refunds", "stock_holds":
			return row.Section
		}
		return ""
	}
	validate := func(row commerceRow) bool {
		if row.Section == "stock_holds" {
			return validStockHold(row, cutoff)
		}
		return validCommerceRow(row)
	}
	return restoreGroupedRows(r, n, validate, group, func(batch []byte, count int) error {
		wrote, err := insert(batch)
		if err == nil && wrote != int64(count) {
			return ErrInvalidBundle
		}
		return err
	})
}

func writeInventory(ctx context.Context, q *sqlc.Queries, store uuid.UUID, _ time.Time, w io.Writer) (int64, error) {
	return writeCommerceSections(w, []string{"stock_locations", "stock_identities", "stock_owners", "stock_balances", "stock_commands"}, func(section string, after json.RawMessage) ([]commerceRow, error) {
		rows, err := q.ExitInventoryPage(ctx, sqlc.ExitInventoryPageParams{Section: section, AfterKey: after})
		page := make([]commerceRow, len(rows))
		for i, r := range rows {
			page[i] = commerceRow{section, r.RowKey, r.Fact}
		}
		return page, err
	})
}

func restoreInventory(ctx context.Context, q *exitrestore.Queries, store uuid.UUID, _ time.Time, r io.Reader, n int64) error {
	return restoreCommerceRows(r, n, func(entries []byte) (int64, error) {
		return q.RestoreExitInventory(ctx, entries)
	})
}

func writeCatalogs(ctx context.Context, q *sqlc.Queries, store uuid.UUID, _ time.Time, w io.Writer) (int64, error) {
	return writeCommerceSections(w, []string{"catalog_settings", "sale_items", "catalogs", "catalog_products", "catalog_markets", "catalog_exclusions", "catalog_prices", "catalog_price_tiers", "catalog_price_receipts", "collection_publications"}, func(section string, after json.RawMessage) ([]commerceRow, error) {
		rows, err := q.ExitCatalogsPage(ctx, sqlc.ExitCatalogsPageParams{Section: section, AfterKey: after})
		page := make([]commerceRow, len(rows))
		for i, r := range rows {
			page[i] = commerceRow{section, r.RowKey, r.Fact}
		}
		return page, err
	})
}

func restoreCatalogs(ctx context.Context, q *exitrestore.Queries, store uuid.UUID, _ time.Time, r io.Reader, n int64) error {
	return restoreCommerceRows(r, n, func(entries []byte) (int64, error) {
		return q.RestoreExitCatalogs(ctx, entries)
	})
}

func writePriceHistory(ctx context.Context, q *sqlc.Queries, store uuid.UUID, _ time.Time, w io.Writer) (int64, error) {
	return writeCommerceSections(w, []string{"price_intervals"}, func(section string, after json.RawMessage) ([]commerceRow, error) {
		rows, err := q.ExitPriceHistoryPage(ctx, sqlc.ExitPriceHistoryPageParams{Section: section, AfterKey: after})
		page := make([]commerceRow, len(rows))
		for i, r := range rows {
			page[i] = commerceRow{section, r.RowKey, r.Fact}
		}
		return page, err
	})
}

func restorePriceHistory(ctx context.Context, q *exitrestore.Queries, store uuid.UUID, _ time.Time, r io.Reader, n int64) error {
	return restoreCommerceRows(r, n, func(entries []byte) (int64, error) {
		return q.RestoreExitPriceHistory(ctx, entries)
	})
}

func writePayments(ctx context.Context, q *sqlc.Queries, store uuid.UUID, _ time.Time, w io.Writer) (int64, error) {
	return writeCommerceSections(w, []string{"connections", "captures", "refunds", "checkout_attempts", "checkout_commands", "cart_commits"}, func(section string, after json.RawMessage) ([]commerceRow, error) {
		rows, err := q.ExitPaymentsPage(ctx, sqlc.ExitPaymentsPageParams{Section: section, AfterKey: after})
		page := make([]commerceRow, len(rows))
		for i, r := range rows {
			page[i] = commerceRow{section, r.RowKey, r.Fact}
		}
		return page, err
	})
}

func restorePayments(ctx context.Context, q *exitrestore.Queries, store uuid.UUID, _ time.Time, r io.Reader, n int64) error {
	return restoreCommerceRows(r, n, func(entries []byte) (int64, error) {
		return q.RestoreExitPayments(ctx, entries)
	})
}

func writeNativeCommerce(ctx context.Context, q *sqlc.Queries, store uuid.UUID, cutoff time.Time, w io.Writer) (int64, error) {
	return writeCommerceSections(w, []string{
		"store_settings",
		"tax_rates",
		"media_files",
		"products",
		"product_media",
		"product_options",
		"product_option_values",
		"product_variants",
		"variant_option_values",
		"product_brands",
		"product_brand_links",
		"product_tags",
		"product_tag_links",
		"collections",
		"collection_products",
		"content_entries",
		"menus",
		"customers",
		"customer_addresses",
		"stock_movements",
		"stock_documents",
		"stock_document_lines",
		"orders",
		"stock_holds",
		"order_lines",
		"order_shipping_lines",
		"order_discounts",
		"order_fulfillment_plans",
		"stock_restock_pending",
		"order_fulfillments",
		"order_fulfillment_lines",
		"order_returns",
		"order_refunds",
		"order_refund_allocations",
		"order_notes",
		"withdrawal_receipts",
		"order_return_lines",
		"order_attachments",
		"digital_files",
		"digital_product_offers",
		"digital_item_offers",
		"digital_product_files",
		"digital_item_files",
		"download_grants",
		"download_events",
		"purchase_plans",
		"purchase_plan_versions",
		"purchase_contracts",
		"recurring_authorizations",
		"purchase_cycles",
		"purchase_events",
		"support_conversations", "support_files", "support_messages",
		"support_origins", "support_records", "support_daily", "support_capacity", "support_duty",
	}, func(section string, after json.RawMessage) ([]commerceRow, error) {
		rows, err := q.ExitNativeCommercePage(ctx, sqlc.ExitNativeCommercePageParams{Cutoff: pgtype.Timestamptz{Time: cutoff, Valid: true}, Section: section, AfterKey: after})
		page := make([]commerceRow, len(rows))
		for i, r := range rows {
			page[i] = commerceRow{section, r.RowKey, r.Fact}
		}
		return page, err
	})
}

func restoreNativeCommerce(ctx context.Context, q *exitrestore.Queries, store uuid.UUID, cutoff time.Time, r io.Reader, n int64) error {
	return restoreCommerceAt(r, n, cutoff, func(entries []byte) (int64, error) {
		return q.RestoreExitNativeCommerce(ctx, entries)
	})
}
