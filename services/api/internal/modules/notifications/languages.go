package notifications

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	domain "tabcommerce.io/domain/notifications"
)

var ErrLanguageKey = errors.New("this notification does not have language texts")

type TemplateLanguages struct {
	Key             string                    `json:"key"`
	Enabled         bool                      `json:"enabled"`
	Revision        int64                     `json:"revision"`
	DefaultLanguage *string                   `json:"default_language" nullable:"true"`
	Languages       []domain.TemplateLanguage `json:"languages" nullable:"false"`
}

type LanguageTextInput struct {
	Revision int64   `json:"revision" minimum:"0"`
	Enabled  *bool   `json:"enabled,omitempty"`
	Subject  *string `json:"subject,omitempty"`
	HTML     *string `json:"html,omitempty"`
}

type languageState struct {
	live        domain.EmailTemplate
	revision    int64
	defaultLang string
	languages   []string
	texts       map[string]domain.EmailTemplate
}

func readLanguageState(ctx context.Context, q *sqlc.Queries, store uuid.UUID, key string) (languageState, error) {
	row, err := q.ReadOrderEmailState(ctx, key)
	if err != nil {
		return languageState{}, err
	}
	st := languageState{revision: row.Revision, live: domain.LiveOrderEmail(key, row.Revision, row.Enabled, row.Subject, row.Html)}
	var markets []struct {
		Primary   bool
		Active    *bool
		Languages []string
	}
	if err = json.Unmarshal(row.Markets, &markets); err != nil {
		return st, err
	}
	if markets == nil {
		return st, nil
	}
	if err = json.Unmarshal(row.Texts, &st.texts); err != nil {
		return st, err
	}
	st.defaultLang = "en"
	for _, m := range markets {
		if m.Primary {
			if len(m.Languages) > 0 {
				if l := domain.BaseLanguage(m.Languages[0]); l != "" {
					st.defaultLang = l
				}
			}
			break
		}
	}
	seen := map[string]bool{}
	add := func(lang string) {
		if lang != "" && !seen[lang] {
			st.languages = append(st.languages, lang)
			seen[lang] = true
		}
	}
	add(st.defaultLang)
	for _, m := range markets {
		if m.Active != nil && !*m.Active {
			continue
		}
		for _, locale := range m.Languages {
			add(domain.BaseLanguage(locale))
		}
	}
	for _, lang := range slices.Sorted(maps.Keys(st.texts)) {
		add(lang)
	}
	return st, nil
}

func (st languageState) document() TemplateLanguages {
	doc := TemplateLanguages{Key: st.live.Key, Enabled: st.live.Enabled, Revision: st.revision, Languages: make([]domain.TemplateLanguage, 0, len(st.languages))}
	if st.defaultLang != "" {
		doc.DefaultLanguage = &st.defaultLang
	}
	for _, lang := range st.languages {
		doc.Languages = append(doc.Languages, domain.OrderEmailEditor(lang, st.defaultLang, st.texts, st.live, domain.ShippedOrderEmails))
	}
	return doc
}

func (s *Service) TemplateLanguages(ctx context.Context, store uuid.UUID, key string) (TemplateLanguages, error) {
	if !domain.LocalizedOrderTemplate(key) {
		return TemplateLanguages{}, ErrLanguageKey
	}
	st, err := readLanguageState(ctx, sqlc.New(s.deps.DB), store, key)
	if err != nil {
		return TemplateLanguages{}, err
	}
	return st.document(), nil
}

func (s *Service) SaveLanguage(ctx context.Context, store uuid.UUID, key, lang string, in LanguageTextInput) (TemplateLanguages, error) {
	if !domain.LocalizedOrderTemplate(key) {
		return TemplateLanguages{}, ErrLanguageKey
	}
	if (in.Subject == nil) != (in.HTML == nil) || (in.Enabled == nil && in.Subject == nil) {
		return TemplateLanguages{}, ErrInvalid
	}
	if in.Subject != nil && domain.Validate(domain.EmailTemplate{Key: key, Subject: *in.Subject, HTML: *in.HTML}) != nil {
		return TemplateLanguages{}, ErrInvalid
	}
	return s.writeLanguage(ctx, store, key, lang, in, false)
}

func (s *Service) RestoreLanguage(ctx context.Context, store uuid.UUID, key, lang string, revision int64) (TemplateLanguages, error) {
	if !domain.LocalizedOrderTemplate(key) {
		return TemplateLanguages{}, ErrLanguageKey
	}
	return s.writeLanguage(ctx, store, key, lang, LanguageTextInput{Revision: revision}, true)
}

// An older editor submits both text fields even when it changed only the switch.
func (s *Service) saveLegacyOrderTemplate(ctx context.Context, store uuid.UUID, in NotificationTemplateInput) (NotificationTemplate, error) {
	draft := in.Template
	var saved NotificationTemplate
	err := pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := q.LockNotificationMarkets(ctx); err != nil {
			return err
		}
		rows, err := q.ListLegacyEditorTemplates(ctx, draft.Key)
		if err != nil {
			return err
		}
		live := draft
		hasText := len(rows) > 0 && rows[0].TextLanguage != ""
		if hasText {
			live.Subject, live.HTML = rows[0].NotificationTemplate.Subject, rows[0].NotificationTemplate.Html
		}
		revision, err := saveLiveTemplate(ctx, q, store, live, in.Revision)
		if err != nil {
			return err
		}
		saved = readTemplate(draft, revision)
		if hasText {
			row := rows[0]
			saved.Customized = true
			if draft.Subject != row.DefaultSubject || draft.HTML != row.DefaultHtml {
				return q.SaveNotificationLanguageText(ctx, sqlc.SaveNotificationLanguageTextParams{Key: draft.Key, Language: row.TextLanguage, Subject: draft.Subject, Html: draft.HTML})
			}
		}
		return nil
	})
	return saved, err
}

func (s *Service) writeLanguage(ctx context.Context, store uuid.UUID, key, lang string, in LanguageTextInput, restore bool) (TemplateLanguages, error) {
	var doc TemplateLanguages
	err := pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := q.LockNotificationMarkets(ctx); err != nil {
			return err
		}
		st, err := readLanguageState(ctx, q, store, key)
		if err != nil {
			return err
		}
		if st.revision != in.Revision {
			return ErrConflict
		}
		if !slices.Contains(st.languages, lang) {
			return ErrInvalid
		}
		live := st.live
		if lang == st.defaultLang && (restore || in.Subject != nil) {
			original, _ := domain.Default(key)
			live.Subject, live.HTML = original.Subject, original.HTML
		}
		if in.Enabled != nil {
			live.Enabled = *in.Enabled
		}
		// This conditional write is the concurrency check shared with the original PUT,
		// including two first writes on different languages when no live row exists.
		_, err = saveLiveTemplate(ctx, q, store, live, in.Revision)
		if err != nil {
			return err
		}
		switch {
		case restore:
			err = q.DeleteNotificationLanguageText(ctx, sqlc.DeleteNotificationLanguageTextParams{Key: key, Language: lang})
		case in.Subject != nil:
			err = q.SaveNotificationLanguageText(ctx, sqlc.SaveNotificationLanguageTextParams{Key: key, Language: lang, Subject: *in.Subject, Html: *in.HTML})
		}
		if err != nil {
			return err
		}
		st, err = readLanguageState(ctx, q, store, key)
		if err != nil {
			return err
		}
		doc = st.document()
		return nil
	})
	return doc, err
}
