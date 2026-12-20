package translations

import (
	"context"
	"encoding/json"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"math"
	"strings"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

func catalogType(kind string) string {
	switch kind {
	case "page", "product", "image", "menu_item", "product_option", "product_option_value", "metafield_definition", "metafield_value", "post":
		return kind
	case "merqa_collection", "collection":
		return "merqa_collection"
	}
	return ""
}

func catalogLocale(ctx context.Context, q *sqlc.Queries, store uuid.UUID, locale string) error {
	if !localePattern.MatchString(locale) {
		return ErrInvalidField
	}
	shop, err := q.NativeShopFacts(ctx)
	if err != nil {
		return err
	}
	if locale == shop.Locale {
		return ErrInvalidField
	}
	return admitTitleLocale(ctx, q, store, locale)
}

func catalogTranslation(kind string, id int64, locale string, rows []sqlc.CatalogEditorFieldsRow) Translation {
	snapshot, _ := json.Marshal([]any{kind, id, locale, rows})
	out := Translation{ObjectType: kind, ObjectID: id, Locale: locale, Version: sourceDigest(string(snapshot))}
	for _, r := range rows {
		f := TranslationField{Field: r.Field, Source: r.Source, HTML: r.Field == "description" || r.Field == "short_description" || r.Field == "content"}
		if r.Value != "" {
			f.Value = &r.Value
			f.Outdated = sourceDigest(r.Source) != r.Digest
		}
		out.Fields = append(out.Fields, f)
	}
	return out
}

func (s *Service) catalogEdit(ctx context.Context, store uuid.UUID, kind string, id int64, locale, version string, values map[string]*string) (out Translation, err error) {
	if id <= 0 {
		return out, ErrInvalidField
	}
	err = pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := catalogLocale(ctx, q, store, locale); err != nil {
			return err
		}
		if values != nil {
			if err := q.LockTranslationFields(ctx); err != nil {
				return err
			}
		}
		args := sqlc.CatalogEditorFieldsParams{Kind: catalogType(kind), ID: id, Locale: locale, Size: 1}
		rows, err := q.CatalogEditorFields(ctx, args)
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			return ErrTitlePageMissing
		}
		out = catalogTranslation(kind, id, locale, rows)
		if values == nil {
			return nil
		}
		if out.Version != version {
			return ErrFieldConflict
		}
		edits := make([]importRow, 0, len(values))
		for _, r := range rows {
			v, ok := values[r.Field]
			if !ok {
				continue
			}
			f := ImportField{ObjectType: args.Kind, ObjectID: id, Locale: locale, Field: r.Field}
			if v != nil {
				f.Value, err = fieldValue(FieldTarget{ObjectType: f.ObjectType, Field: r.Field}, *v)
				if err != nil {
					return err
				}
			}
			edits = append(edits, importRow{f, sourceDigest(r.Source)})
		}
		if len(edits) != len(values) {
			return ErrInvalidField
		}
		if err := (writer{q}).write(ctx, edits); err != nil {
			return err
		}
		rows, err = q.CatalogEditorFields(ctx, args)
		if err == nil {
			out = catalogTranslation(kind, id, locale, rows)
		}
		return err
	})
	return
}

func (s *Service) catalogList(ctx context.Context, store uuid.UUID, kind, locale, search string, page, size int) (out TranslationList, err error) {
	if page < 1 || size < 1 || size > 50 || int64(page-1) > math.MaxInt64/int64(size) {
		return out, ErrInvalidField
	}
	err = pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := catalogLocale(ctx, q, store, locale); err != nil {
			return err
		}
		rows, err := q.CatalogEditorFields(ctx, sqlc.CatalogEditorFieldsParams{Kind: catalogType(kind), Locale: locale, Search: strings.TrimSpace(search), Size: int32(size + 1), StartAt: int64(page-1) * int64(size)})
		if err != nil {
			return err
		}
		for _, r := range rows {
			if len(out.Items) == 0 || out.Items[len(out.Items)-1].ObjectID != r.ID {
				if len(out.Items) == size {
					out.HasMore = true
					break
				}
				out.Items = append(out.Items, TranslationStatus{ObjectID: r.ID, Title: r.Title, Subtitle: r.Subtitle})
			}
			item := &out.Items[len(out.Items)-1]
			if r.Source != "" || r.Value != "" {
				item.Fields++
			}
			if r.Value != "" {
				item.Translated++
				item.Outdated = item.Outdated || r.Digest != sourceDigest(r.Source)
			}
		}
		return nil
	})
	return
}
