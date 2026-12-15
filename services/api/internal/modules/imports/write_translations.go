package imports

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/modules/products"
	"tabcommerce.io/api/internal/modules/translations"
)

func writeTranslation(ctx context.Context, tx pgx.Tx, site uuid.UUID, base string, raw json.RawMessage, lookup func(string, int64) (int64, error)) error {
	var row struct {
		Kind, Locale string
		Original     int64
		Fields       []struct{ Name, Source, Value string }
	}
	if err := json.Unmarshal(raw, &row); err != nil {
		return err
	}
	if row.Original <= 0 || len(row.Fields) == 0 {
		return errors.New("translation group lacks source fields")
	}
	writer := translations.NewWriter(tx)
	kind, resource := row.Kind, ""
	switch kind {
	case "attribute_term":
		f := row.Fields[0]
		if f.Name != "title" {
			return errors.New("invalid attribute translation")
		}
		return products.ImportAttributeTranslations(ctx, tx, 0, sourceObjectKey(base, "terms", row.Original), []products.AttributeTranslation{{Name: f.Source, Locale: row.Locale, Value: f.Value}})
	case "product":
		resource = "products"
	case "page":
		resource = "content"
	case "collection":
	case "product_variant":
		resource = "variations"
	default:
		return errors.New("unknown translation object")
	}
	id := row.Original
	if resource != "" {
		var err error
		id, err = lookup(resource, id)
		if err != nil {
			return err
		}
		if id == 0 {
			return errors.New("translation original missing")
		}
	}
	var fields []translations.ImportField
	for _, f := range row.Fields {
		fields = append(fields, translations.ImportField{ObjectID: id, ObjectType: kind, Locale: row.Locale, Field: f.Name, Source: f.Source, Value: f.Value})
	}
	if kind == "collection" {
		missing, err := writer.UpsertCategories(ctx, site, fields)
		if err == nil && len(missing) > 0 {
			return errors.New("category translation original missing")
		}
		return err
	}
	return writer.Upsert(ctx, fields)
}
