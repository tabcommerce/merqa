package translations

import (
	"context"
	"encoding/json"
	"slices"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

// Writer participates in the caller's migration transaction. Roll it back on any error.
type Writer interface {
	Upsert(context.Context, []ImportField) error
	DeleteObject(context.Context, string, int64) error
	UpsertCategories(context.Context, uuid.UUID, []ImportField) ([]int64, error)
}

type ImportField struct {
	ObjectType string `json:"object_type"`
	ObjectID   int64  `json:"object_id"`
	Locale     string `json:"locale"`
	Field      string `json:"field"`
	Source     string `json:"-"`
	Value      string `json:"value"`
}

type writer struct{ q *sqlc.Queries }

func NewWriter(tx pgx.Tx) Writer { return writer{sqlc.New(tx)} }

func storageType(kind string) string {
	switch kind {
	case "collection":
		return "merqa_collection"
	case "product", "page", "product_variant", "image", "menu_item", "product_option", "product_option_value", "metafield_definition", "metafield_value", "post":
		return kind
	}
	return ""
}

type importRow struct {
	ImportField
	Digest string `json:"source_digest"`
}

func (w writer) Upsert(ctx context.Context, fields []ImportField) error {
	if len(fields) == 0 {
		return nil
	}

	rows := make([]importRow, 0, len(fields))
	for _, f := range fields {
		f.ObjectType = storageType(f.ObjectType)
		if f.ObjectID <= 0 || !localePattern.MatchString(f.Locale) || !slices.Contains(fieldsByType[f.ObjectType], f.Field) || !utf8.ValidString(f.Source) {
			return ErrInvalidField
		}
		value, err := fieldValue(FieldTarget{ObjectType: f.ObjectType, Field: f.Field}, f.Value)
		if err != nil {
			return err
		}
		f.Value = value
		rows = append(rows, importRow{f, sourceDigest(f.Source)})
	}
	return w.write(ctx, rows)
}

func (w writer) write(ctx context.Context, rows []importRow) error {
	batch, err := json.Marshal(rows)
	if err != nil {
		return err
	}
	if err = w.q.LockTranslationFields(ctx); err != nil {
		return err
	}
	present, err := w.q.PinImportObjects(ctx, batch)
	if err != nil {
		return err
	}
	if !present {
		return ErrInvalidField
	}
	claimed, err := w.q.ImportSlugUsesNativeRoute(ctx, batch)
	if err != nil {
		return err
	}
	if claimed {
		return ErrFieldConflict
	}
	if err = w.q.UpsertImportTranslations(ctx, batch); err != nil {
		return err
	}
	overlap, err := w.q.HasOverlappingTranslationSlugs(ctx)
	if overlap {
		return ErrFieldConflict
	}
	return err
}

func (w writer) DeleteObject(ctx context.Context, kind string, id int64) error {
	kind = storageType(kind)
	if kind == "" || id <= 0 {
		return ErrInvalidField
	}
	if err := w.q.LockTranslationFields(ctx); err != nil {
		return err
	}
	return w.q.DeleteObjectTranslations(ctx, sqlc.DeleteObjectTranslationsParams{ObjectType: kind, ObjectID: id})
}

func (w writer) UpsertCategories(ctx context.Context, source uuid.UUID, fields []ImportField) ([]int64, error) {
	ids := make([]int64, 0, len(fields))
	if source == uuid.Nil {
		return nil, ErrInvalidField
	}
	for _, f := range fields {
		if f.ObjectID <= 0 {
			return nil, ErrInvalidField
		}
		ids = append(ids, f.ObjectID)
	}
	rows, err := w.q.ImportCategoryReceipts(ctx, sqlc.ImportCategoryReceiptsParams{SourceID: source, Ids: ids})
	if err != nil {
		return nil, err
	}
	mapped := map[int64]int64{}
	for _, r := range rows {
		mapped[r.CategoryID] = r.CollectionID
	}
	var missing []int64
	var batch []ImportField
	for _, f := range fields {
		id, ok := mapped[f.ObjectID]
		if !ok {
			missing = append(missing, f.ObjectID)
			continue
		}
		f.ObjectType, f.ObjectID = "collection", id
		batch = append(batch, f)
	}
	slices.Sort(missing)
	return slices.Compact(missing), w.Upsert(ctx, batch)
}
