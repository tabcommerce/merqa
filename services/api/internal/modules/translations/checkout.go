package translations

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/themes"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/storefront/checkout/wording"
	"tabcommerce.io/themeproto"
)

const checkoutNotice = "privacy.checkout_notice"

func checkoutKey(k string) bool { return k == checkoutNotice || wording.Editable(k) }

func (s *Service) DefaultCheckout(ctx context.Context, store uuid.UUID) (Translation, error) {
	return s.checkout(ctx, store, 1, "", true, "", nil)
}

func (s *Service) SaveCheckout(ctx context.Context, a audit.Actor, locale, version string, values map[string]*string) (Translation, error) {
	return s.save(ctx, a, "checkout", 1, locale, version, values, true)
}

func (s *Service) checkoutList(ctx context.Context, store uuid.UUID, locale, query string, page, size int) (TranslationList, error) {
	out := TranslationList{Items: []TranslationStatus{}}
	if page < 1 || size < 1 || size > 50 {
		return out, ErrInvalidField
	}
	v, err := s.Get(ctx, store, "checkout", 1, locale)
	if err != nil {
		return out, err
	}
	item := TranslationStatus{ObjectID: 1, Title: "Checkout and system", Fields: len(v.Fields)}
	if page != 1 || !strings.Contains(strings.ToLower(item.Title), strings.ToLower(strings.TrimSpace(query))) {
		return out, nil
	}
	for _, f := range v.Fields {
		if f.Value != nil {
			item.Translated++
		}
		item.Outdated = item.Outdated || f.Outdated
	}
	out.Items = append(out.Items, item)
	return out, nil
}

// Obtain any externally stored documents before taking locks. Recheck the
// live theme and its version under the same transaction as the edits.
type checkoutTheme struct {
	sqlc.CheckoutContentThemeRow
	reader themeproto.Reader
}

func (s *Service) checkoutTheme(ctx context.Context, store uuid.UUID) (checkoutTheme, error) {
	var t checkoutTheme
	row, err := sqlc.New(s.deps.DB).CheckoutContentTheme(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return t, nil
	}
	if err != nil {
		return t, err
	}
	if s.deps.Themes == nil {
		return t, ErrScopeUnavailable
	}
	th, docs, err := s.deps.Themes.Documents(ctx, store, row.ID)
	if err != nil {
		return t, err
	}
	if th.Role != "main" || th.Version != row.Version {
		return t, ErrFieldConflict
	}
	return checkoutTheme{row, themes.LocaleDocuments(docs)}, nil
}

func (s *Service) checkout(ctx context.Context, store uuid.UUID, id int64, locale string, primary bool, version string, values map[string]*string) (out Translation, err error) {
	if s.deps.DB == nil {
		return out, ErrScopeUnavailable
	}
	if id != 1 || (!primary && !localePattern.MatchString(locale)) {
		return out, ErrInvalidField
	}
	theme, err := s.checkoutTheme(ctx, store)
	if err != nil {
		return out, err
	}
	err = pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		// Pin the source language while checking the resource version. This
		// also prevents a translator racing a switch of the primary market.
		if values != nil {
			if err := q.LockCheckoutLanguages(ctx); err != nil {
				return err
			}
		}
		shop, err := q.NativeShopFacts(ctx)
		if err != nil {
			return err
		}
		if primary {
			if locale == "" {
				locale = shop.Locale
			}
			if locale != shop.Locale {
				return ErrFieldConflict
			}
		} else {
			if locale == shop.Locale {
				return ErrInvalidField
			}
			if err := admitTitleLocale(ctx, q, store, locale); err != nil {
				return err
			}
		}
		if values != nil {
			if err := q.LockTranslationFields(ctx); err != nil {
				return err
			}
		}
		live, err := q.CheckoutContentTheme(ctx)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if live != theme.CheckoutContentThemeRow {
			return ErrFieldConflict
		}
		out, err = theme.content(ctx, q, shop.Locale, locale)
		if err != nil || values == nil {
			return err
		}
		if out.Version != version {
			return ErrFieldConflict
		}
		edits, err := checkoutEdits(out, values)
		if err != nil {
			return err
		}
		if len(edits) == 0 {
			return nil
		}
		batch, err := json.Marshal(edits)
		if err != nil {
			return err
		}
		if err = q.UpsertImportTranslations(ctx, batch); err != nil {
			return err
		}
		out, err = theme.content(ctx, q, shop.Locale, locale)
		return err
	})
	return out, err
}

func (t checkoutTheme) content(ctx context.Context, q *sqlc.Queries, sourceLocale, locale string) (Translation, error) {
	out := Translation{ObjectType: "checkout", ObjectID: 1, Locale: locale}
	rows, err := q.CheckoutOverrides(ctx, sqlc.CheckoutOverridesParams{SourceLocale: sourceLocale, TargetLocale: locale})
	if err != nil {
		return out, err
	}
	sourceEdits := map[string]string{}
	local := map[string]sqlc.CheckoutOverridesRow{}
	for _, row := range rows {
		if row.Locale == locale {
			local[row.Field] = row
		} else {
			sourceEdits[row.Field] = row.Value
		}
	}
	fallback, err := wording.Resolve(ctx, t.reader, locale, sourceLocale, nil, sourceEdits)
	if err != nil {
		return out, err
	}
	source := fallback
	if locale != sourceLocale {
		source, err = wording.Resolve(ctx, t.reader, sourceLocale, sourceLocale, sourceEdits, nil)
		if err != nil {
			return out, err
		}
		notice, err := q.CheckoutNoticeSource(ctx)
		if err != nil {
			return out, err
		}
		if notice != "" {
			source[checkoutNotice] = notice
			fallback[checkoutNotice] = notice
		}
	}
	for _, k := range slices.Sorted(maps.Keys(fallback)) {
		if !checkoutKey(k) {
			continue
		}
		f := TranslationField{Field: k, Source: source[k], Fallback: fallback[k]}
		if f.Source == "" {
			f.Source = f.Fallback
		}
		if row := local[k]; row.Value != "" {
			f.Value = &row.Value
			f.Outdated = row.SourceDigest != referenceDigest(f)
		}
		out.Fields = append(out.Fields, f)
	}
	snapshot, _ := json.Marshal([]any{t.ID, t.Version, sourceLocale, rows, out})
	out.Version = sourceDigest(string(snapshot))
	return out, nil
}

func referenceDigest(f TranslationField) string {
	// Both the wording the translator saw and the text restored by clearing
	// an override matter. Never discard a translation on a source change.
	return sourceDigest(f.Source + "\x00" + f.Fallback)
}

func checkoutEdits(v Translation, values map[string]*string) ([]importRow, error) {
	edits := make([]importRow, 0, len(values))
	for _, f := range v.Fields {
		value, ok := values[f.Field]
		if !ok {
			continue
		}
		edit := ImportField{ObjectType: "checkout", ObjectID: 1, Locale: v.Locale, Field: f.Field}
		if value != nil {
			text, err := fieldValue(FieldTarget{ObjectType: "checkout", Field: f.Field}, *value)
			if err != nil || !validWording(f, text) {
				return nil, ErrInvalidField
			}
			edit.Value = text
		}
		edits = append(edits, importRow{edit, referenceDigest(f)})
	}
	if len(edits) != len(values) {
		return nil, ErrInvalidField
	}
	return edits, nil
}

func validWording(f TranslationField, text string) bool {
	if f.Field == checkoutNotice {
		return len(text) <= 4096 && !strings.ContainsAny(text, "<>") && strings.Count(text, "[privacy_policy]") == strings.Count(f.Source, "[privacy_policy]") && strings.Count(text, "[terms]") == strings.Count(f.Source, "[terms]")
	}
	return wording.Valid(f.Field, f.Fallback, text)
}

// Checkout is one resource. Use exactly the same validation and version
// token as the interactive editor, including on preview and explicit clear.
func (s *Service) transferCheckout(ctx context.Context, key FieldTarget, rows []CSVRow, mode string, apply bool) (TransferResult, error) {
	r := TransferResult{ObjectType: "checkout", ObjectID: key.ObjectID, Locale: key.Locale, Changes: []TransferChange{}}
	v, err := s.Get(ctx, key.StoreID, "checkout", key.ObjectID, key.Locale)
	if err != nil {
		return r, err
	}
	r.planCSV(v, "checkout", rows, mode)
	if r.Status != "" {
		return r, nil
	}
	changes := map[string]*string{}
	for _, change := range r.Changes {
		changes[change.Field] = change.Value
	}
	_, err = checkoutEdits(v, changes)
	if err == nil && apply {
		_, err = s.checkout(ctx, key.StoreID, 1, key.Locale, false, v.Version, changes)
	}
	switch {
	case errors.Is(err, ErrInvalidField):
		r.Status, r.Message = "error", "Invalid checkout text or placeholders."
	case errors.Is(err, ErrFieldConflict):
		r.Status, r.Message = "conflict", "Checkout content changed. Export again."
	case err != nil:
		return r, err
	case apply:
		r.Status = "applied"
	default:
		r.Status = "ready"
	}
	return r, nil
}
