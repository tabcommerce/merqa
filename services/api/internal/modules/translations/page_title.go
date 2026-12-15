package translations

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"

	"tabcommerce.io/domain/storefront/data"
)

var (
	ErrScopeUnavailable       = errors.New("the requested translation operation is unavailable")
	ErrTitleSourceUnavailable = errors.New("the store's language directory is not ready")
	ErrTitlePageMissing       = errors.New("no published page with this id")
)

// The existing Admin version is an opaque string of at most 64 characters.
// Pack the exact field revision and source digest into it without changing
// the wire shape. A first edit uses the source-keyed missing revision.
func titleVersion(state FieldState) string {
	digest, _ := hex.DecodeString(state.SourceDigest) // ReadField always returns a SHA-256.
	return base64.RawURLEncoding.EncodeToString(append(state.Revision[:], digest...))
}

func (s *Service) pageTitle(ctx context.Context, store uuid.UUID, id int64, locale string, edit *FieldEdit) (out Translation, err error) {
	if id <= 0 || !localePattern.MatchString(locale) {
		return out, ErrInvalidField
	}
	if s.deps.DB == nil {
		return out, ErrTitleSourceUnavailable
	}
	err = pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		shop, err := q.NativeShopFacts(ctx)
		if err != nil {
			return err
		}
		title, err := q.LockPageTranslationContent(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrTitlePageMissing
		}
		if err != nil {
			return err
		}
		// The shop's own language is the source, not a translation of it.
		if locale == shop.Locale {
			return ErrInvalidField
		}
		if err := admitTitleLocale(ctx, q, store, locale); err != nil {
			return err
		}
		key := FieldTarget{StoreID: store, ObjectType: "page", ObjectID: id, Locale: locale, Field: "title"}
		source := SourceField{Text: title}
		if edit != nil {
			if _, err := WriteField(ctx, tx, key, source, *edit); err != nil {
				return err
			}
		}
		field, err := ReadField(ctx, tx, key, source)
		if err != nil {
			return err
		}
		out = Translation{ObjectType: key.ObjectType, ObjectID: id, Locale: locale, Version: titleVersion(field), Fields: []TranslationField{{
			Field: key.Field, Source: source.Text, Value: field.Value, Outdated: field.Outdated,
		}}}
		return nil
	})
	return out, err
}

func admitTitleLocale(ctx context.Context, q *sqlc.Queries, store uuid.UUID, locale string) error {
	directory, err := q.LockPageTranslationDirectory(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrTitleSourceUnavailable
	}
	if err != nil {
		return err
	}
	var applied data.MarketDirectory
	if json.Unmarshal(directory, &applied) != nil || applied.Markets == nil {
		return ErrTitleSourceUnavailable
	}
	for _, market := range applied.Markets {
		for _, path := range market.Paths {
			if path.Locale == locale {
				return nil
			}
		}
	}
	return ErrInvalidField
}

func (s *Service) listPageTitles(ctx context.Context, store uuid.UUID, locale, search string, page, perPage int) (out TranslationList, err error) {
	if !localePattern.MatchString(locale) || page < 1 || perPage < 1 || perPage > 50 || int64(page-1) > math.MaxInt64/int64(perPage) {
		return out, ErrInvalidField
	}
	if s.deps.DB == nil {
		return out, ErrTitleSourceUnavailable
	}
	// One read-committed transaction pins the language directory for both reads.
	err = pgx.BeginTxFunc(ctx, s.deps.DB, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		shop, err := q.NativeShopFacts(ctx)
		if err != nil {
			return err
		}
		if err := admitTitleLocale(ctx, q, store, locale); err != nil {
			return err
		}
		if locale == shop.Locale {
			return ErrInvalidField
		}
		rows, err := q.ListPageTitles(ctx, sqlc.ListPageTitlesParams{Locale: locale, Search: strings.TrimSpace(search),
			PageSize: int32(perPage + 1), StartAt: int64(page-1) * int64(perPage),
		})
		if err != nil {
			return err
		}
		out.HasMore = len(rows) > perPage
		for _, row := range rows[:min(len(rows), perPage)] {
			item := TranslationStatus{ObjectID: row.EntityID, Title: row.Title}
			if strings.TrimSpace(row.Title) != "" {
				item.Fields = 1
				if row.AcceptedDigest != "" {
					item.Translated = 1
				}
			}
			item.Outdated = row.AcceptedDigest != "" && row.AcceptedDigest != sourceDigest(row.Title)
			out.Items = append(out.Items, item)
		}
		return nil
	})
	return out, err
}

func (s *Service) savePageTitle(ctx context.Context, store uuid.UUID, objectType string, id int64, locale, version string, values map[string]*string) (Translation, error) {
	value, ok := values["title"]
	if objectType != "page" || !ok || len(values) != 1 {
		return Translation{}, ErrScopeUnavailable
	}
	if len(version) != 64 {
		return Translation{}, ErrFieldConflict
	}
	token, err := base64.RawURLEncoding.Strict().DecodeString(version)
	if err != nil || len(token) != 48 {
		return Translation{}, ErrFieldConflict
	}
	return s.pageTitle(ctx, store, id, locale, &FieldEdit{ExpectedRevision: uuid.UUID(token[:16]), SourceDigest: hex.EncodeToString(token[16:]), Value: value})
}
