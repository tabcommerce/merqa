package notifications

import (
	"errors"
	"github.com/google/uuid"
	"strings"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	domain "tabcommerce.io/domain/notifications"
	"tabcommerce.io/platform/pgtest"
	"testing"
	"time"
)

const key = "customer_invoice"
const marketLanguages = `[{"languages":["pl_PL","de_AT"]},{"primary":true,"languages":["de_DE","ja_JP"]},{"active":false,"languages":["es_ES"]}]`

func languageFixture(t *testing.T) (*Service, uuid.UUID) {
	t.Helper()
	pool := pgtest.Pool(t)
	store := pgtest.Store(t, pool)
	if _, err := pool.Exec(t.Context(), `INSERT INTO store_markets(markets) VALUES($1)`, marketLanguages); err != nil {
		t.Fatal(err)
	}
	return New(Deps{DB: pool}), store
}
func writeText(rev int64, subject string) LanguageTextInput {
	html := "<p>" + subject + "</p>"
	return LanguageTextInput{Revision: rev, Subject: &subject, HTML: &html}
}
func TestTemplateLanguagesDocument(t *testing.T) {
	s, store := languageFixture(t)
	peerDB := pgtest.IsolatedPool(t)
	other := pgtest.Store(t, peerDB)
	if _, err := peerDB.Exec(t.Context(), `INSERT INTO notification_template_texts(key,language,subject,html) VALUES('customer_invoice','zh','foreign','foreign')`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.deps.DB.Exec(t.Context(), `INSERT INTO notification_template_texts(key,language,subject,html) VALUES('customer_invoice','ar','saved','<p>saved</p>'), ('customer_note','fi','other','other')`); err != nil {
		t.Fatal(err)
	}
	doc, err := s.TemplateLanguages(t.Context(), store, key)
	if err != nil || doc.DefaultLanguage == nil || *doc.DefaultLanguage != "de" || len(doc.Languages) != 4 {
		t.Fatalf("document missing languages: %v", err)
	}
	for i, l := range []string{"de", "pl", "ja", "ar"} {
		x := doc.Languages[i]
		if x.Language != l || x.Default != (i == 0) || x.BuiltIn != (domain.ShippedOrderEmails.Language(l) != "") || x.Customized != (l == "ar") || (x.Uses != nil) != (l == "ja") {
			t.Errorf("invalid language entry %s", l)
		}
		if l == "ja" && (*x.Uses != "de" || x.Template != doc.Languages[0].Template) {
			t.Fatal("fallback draft mismatch")
		}
	}
	no, err := New(Deps{DB: peerDB}).TemplateLanguages(t.Context(), other, key)
	if err != nil || no.DefaultLanguage != nil || no.Languages == nil || len(no.Languages) != 0 {
		t.Fatal("no-markets document", err)
	}
	if _, err := s.TemplateLanguages(t.Context(), store, "form_email_code"); !errors.Is(err, ErrLanguageKey) {
		t.Fatal(err)
	}
}
func TestLegacyTextIsDefaultLanguage(t *testing.T) {
	s, store := languageFixture(t)
	live, _ := domain.Default(key)
	live.HTML = "<p>Old legal copy</p>"
	old, err := s.SaveTemplate(t.Context(), store, NotificationTemplateInput{Template: live})
	if err != nil {
		t.Fatal(err)
	}
	doc, err := s.TemplateLanguages(t.Context(), store, key)
	if err != nil {
		t.Fatal(err)
	}
	if doc.Languages[0].Template != live || !doc.Languages[0].Customized || doc.Languages[1].Template.HTML == live.HTML || doc.Languages[2].Template != live {
		t.Fatal("legacy precedence")
	}
	off := false
	doc, err = s.SaveLanguage(t.Context(), store, key, "de", LanguageTextInput{Revision: old.Revision, Enabled: &off})
	if err != nil || doc.Languages[0].Template.HTML != live.HTML || doc.Enabled {
		t.Fatal("switch lost legal copy", err)
	}
	doc, err = s.SaveLanguage(t.Context(), store, key, "de", writeText(doc.Revision, "new German"))
	if err != nil || doc.Languages[2].Template.Subject != "new German" {
		t.Fatal("new default missing", err)
	}
	doc, err = s.RestoreLanguage(t.Context(), store, key, "de", doc.Revision)
	if err != nil || doc.Languages[0].Customized || doc.Languages[0].Template.HTML == live.HTML || doc.Enabled {
		t.Fatal("old text reappeared", err)
	}
}
func TestSaveAndRestoreLanguageText(t *testing.T) {
	s, store := languageFixture(t)
	doc, err := s.SaveLanguage(t.Context(), store, key, "ja", writeText(0, "Japanese"))
	if err != nil || doc.Revision != 1 || !doc.Languages[2].Customized || doc.Languages[2].Template.Subject != "Japanese" {
		t.Fatal("save failed", err)
	}
	off := false
	doc, err = s.SaveLanguage(t.Context(), store, key, "pl", LanguageTextInput{Revision: 1, Enabled: &off})
	if err != nil || doc.Enabled || doc.Languages[1].Customized || doc.Languages[2].Template.Enabled {
		t.Fatal("global switch changed text", err)
	}
	for _, tc := range []struct {
		lang string
		in   LanguageTextInput
	}{
		{"es", writeText(2, "inactive")}, {"de_AT", writeText(2, "region")}, {"ja", writeText(2, "{% if")}, {"ja", writeText(2, strings.Repeat("a", 4097))}, {"ja", LanguageTextInput{Revision: 2}}, {"ja", LanguageTextInput{Revision: 2, Subject: new(string)}},
	} {
		if _, err := s.SaveLanguage(t.Context(), store, key, tc.lang, tc.in); !errors.Is(err, ErrInvalid) {
			t.Fatalf("invalid %s: %v", tc.lang, err)
		}
	}
	doc, err = s.RestoreLanguage(t.Context(), store, key, "ja", 2)
	if err != nil || doc.Revision != 3 || doc.Languages[2].Customized || doc.Languages[2].Uses == nil || *doc.Languages[2].Uses != "de" {
		t.Fatal("restore failed", err)
	}
}
func TestLanguageTextConflict(t *testing.T) {
	s, store := languageFixture(t)
	ctx := t.Context()
	ch := make(chan error, 2)
	for _, lang := range []string{"de", "ja"} {
		go func() { _, err := s.SaveLanguage(ctx, store, key, lang, writeText(0, lang)); ch <- err }()
	}
	a, b := <-ch, <-ch
	if !((a == nil && errors.Is(b, ErrConflict)) || (b == nil && errors.Is(a, ErrConflict))) {
		t.Fatalf("concurrent creation %v, %v", a, b)
	}
	tpl, _ := domain.Default(key)
	if _, err := s.SaveTemplate(ctx, store, NotificationTemplateInput{Template: tpl}); !errors.Is(err, ErrConflict) {
		t.Fatalf("old PUT conflict: %v", err)
	}
	if _, err := s.SaveTemplate(ctx, store, NotificationTemplateInput{Template: tpl, Revision: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RestoreLanguage(ctx, store, key, "ja", 1); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	doc, err := s.TemplateLanguages(ctx, store, key)
	if err != nil || doc.Revision != 2 || doc.Languages[0].Customized == doc.Languages[2].Customized {
		t.Fatal("conflicting write mutated text", err)
	}
}

func TestLegacyEditorUpdatesSavedDefaultLanguage(t *testing.T) {
	ctx := t.Context()
	s, store := languageFixture(t)
	first := writeText(0, "First terms")
	doc, err := s.SaveLanguage(ctx, store, key, "de", first)
	if err != nil {
		t.Fatal(err)
	}
	items, err := s.Templates(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	var editor NotificationTemplate
	for _, item := range items {
		if item.Template.Key == key {
			editor = item
			break
		}
	}
	if editor.Template != doc.Languages[0].Template || editor.Revision != doc.Revision {
		t.Fatal("legacy GET missed the saved default language")
	}
	updated := editor.Template
	updated.Subject = "Invoice {{ order.number }}"
	updated.HTML = "<p>Revised terms for {{ order.number }}</p>"
	saved, err := s.SaveTemplate(ctx, store, NotificationTemplateInput{Template: updated, Revision: editor.Revision})
	if err != nil || saved.Template != updated || saved.Revision != editor.Revision+1 {
		t.Fatal("legacy PUT did not save the revised terms", err)
	}
	doc, err = s.TemplateLanguages(ctx, store, key)
	if err != nil || doc.Languages[0].Template != saved.Template || doc.Revision != saved.Revision {
		t.Fatal("default-language editor disagrees with legacy PUT", err)
	}
	st, err := readLanguageState(ctx, sqlc.New(s.deps.DB), store, key)
	if err != nil {
		t.Fatal(err)
	}
	chosen, src := domain.ChooseOrderEmail(key, "de_AT", st.defaultLang, st.texts, st.live, domain.ShippedOrderEmails)
	delivery, err := domain.Render(ctx, chosen, domain.Sample())
	if err != nil || src.Kind != "own" || delivery.Subject != "Invoice 1001" || delivery.HTML != "<p>Revised terms for 1001</p>" {
		t.Fatal("order would receive stale terms", err)
	}
	var before, after time.Time
	timestamp := func(out *time.Time) {
		t.Helper()
		if err := s.deps.DB.QueryRow(ctx, `SELECT updated_at FROM notification_template_texts WHERE key=$1 AND language='de'`, key).Scan(out); err != nil {
			t.Fatal(err)
		}
	}
	timestamp(&before)
	updated.Enabled = false
	if _, err = s.SaveTemplate(ctx, store, NotificationTemplateInput{Template: updated, Revision: saved.Revision}); err != nil {
		t.Fatal(err)
	}
	timestamp(&after)
	doc, err = s.TemplateLanguages(ctx, store, key)
	if err != nil || !before.Equal(after) || doc.Enabled || doc.Languages[0].Template != updated {
		t.Fatal("switch-only legacy PUT rewrote the language text", err)
	}
	original, _ := domain.Default(key)
	st, err = readLanguageState(ctx, sqlc.New(s.deps.DB), store, key)
	if err != nil || st.live.Subject != original.Subject || st.live.HTML != original.HTML {
		t.Fatal("legacy PUT leaked revised terms back into the live row", err)
	}
}
