package storefronturls

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

var ErrConversionConflict = errors.New("catalog conversion receipt already names another mapping")

// ConversionReceipt identifies the collection even after its handle changes.
// SourceID is the source the receipt was recorded under: the store's own (nativesource.ID).
type ConversionReceipt struct {
	SourceID     uuid.UUID `json:"source_id"`
	CategoryID   int64     `json:"category_id"`
	CollectionID int64     `json:"collection_id"`
	OriginalPath string    `json:"original_path"`
}

// RecordConversion participates in the caller's collection transaction. The
// caller rolls it back on conflict; recording a receipt never creates or edits
// a collection on its own. The restore writer uses the same insertion rule.
func RecordConversion(ctx context.Context, tx pgx.Tx, store uuid.UUID, r ConversionReceipt) error {
	path, ok := redirectPath(r.OriginalPath)
	if !ok || path == "/" || path == "/collections/all" {
		return errors.New("invalid conversion source path")
	}
	q := sqlc.New(tx)
	args := sqlc.InsertConversionReceiptParams{SourceID: r.SourceID, CategoryID: r.CategoryID, CollectionID: r.CollectionID, OriginalPath: path}
	n, err := q.InsertConversionReceipt(ctx, args)
	if err != nil || n != 0 {
		return err
	}
	same, err := q.MatchConversionReceipt(ctx, sqlc.MatchConversionReceiptParams(args))
	if err == nil && !same {
		return ErrConversionConflict
	}
	return err
}

// ExportConversions returns the next page in the owner export's consistent
// read snapshot. The zero UUID and category 0 start before any receipt.
func ExportConversions(ctx context.Context, db sqlc.DBTX, store, afterSource uuid.UUID, afterCategory int64) ([]ConversionReceipt, error) {
	rows, err := sqlc.New(db).ExportConversionReceipts(ctx, sqlc.ExportConversionReceiptsParams{AfterSource: afterSource, AfterCategory: afterCategory})
	if err != nil {
		return nil, err
	}
	out := make([]ConversionReceipt, len(rows))
	for i, r := range rows {
		out[i] = ConversionReceipt(r)
	}
	return out, nil
}
