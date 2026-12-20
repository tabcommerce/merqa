package translations

import (
	"bytes"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/platform/pgtest"
)

func TestCheckoutLanguageLifecycle(t *testing.T) {
	ctx, db := t.Context(), pgtest.IsolatedPool(t)
	store := pgtest.Store(t, db)
	if _, err := db.Exec(ctx, `INSERT INTO store_markets(markets) VALUES('[{"id":"cn","primary":true,"languages":["zh_CN","fr_FR"]}]');
 INSERT INTO store_runtime(revision,delivered_revision,directory,directory_revision) VALUES(1,1,'{"markets":[{"paths":[{"locale":"zh_CN"},{"locale":"fr_FR"}]}]}',1)`); err != nil {
		t.Fatal(err)
	}
	s := New(Deps{DB: db})
	actor := audit.Actor{StoreID: store}
	view, err := s.Get(ctx, store, "checkout", 1, "fr_FR")
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Fields) < 200 {
		t.Fatal("missing checkout fields")
	}
	if _, err = s.Get(ctx, store, "checkout", 1, "zh_CN"); !errors.Is(err, ErrInvalidField) {
		t.Fatal("default language accepted by translator", err)
	}
	if _, err = s.Get(ctx, store, "checkout", 1, "it_IT"); !errors.Is(err, ErrInvalidField) {
		t.Fatal("unpublished language accepted", err)
	}
	const contact = "checkout.contact"
	field := func(v Translation) TranslationField {
		t.Helper()
		for _, f := range v.Fields {
			if f.Field == contact {
				return f
			}
		}
		t.Fatal("missing contact")
		return TranslationField{}
	}
	first, err := s.DefaultCheckout(ctx, store)
	if err != nil || first.Locale != "zh_CN" || field(first).Source == "Contact" || field(view).Fallback == field(first).Source {
		t.Fatal("primary and secondary languages", err)
	}
	edit := func(k, v string) map[string]*string { return map[string]*string{k: &v} }
	for _, k := range []string{"checkout.test_notice", "checkout.purchase_agree", "checkout.invalid", "checkout.pay_amount"} {
		m := edit(k, "bad")
		label := "mutated"
		m[contact] = &label
		if _, err = s.SaveCheckout(ctx, actor, first.Locale, first.Version, m); !errors.Is(err, ErrInvalidField) {
			t.Fatal("accepted", k, err)
		}
	}
	changed, err := s.SaveCheckout(ctx, actor, first.Locale, first.Version, edit(contact, "联系邮箱"))
	if err != nil || field(changed).Value == nil || *field(changed).Value != "联系邮箱" {
		t.Fatal("save default", err)
	}
	if _, err = s.Save(ctx, actor, "checkout", 1, "fr_FR", view.Version, edit(contact, "E-mail")); !errors.Is(err, ErrFieldConflict) {
		t.Fatal("stale translation", err)
	}
	exp, err := s.Export(ctx, store, "checkout", "fr_FR", "", 1, 20)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := DecodeCSV(exp.CSV)
	if err != nil {
		t.Fatal(err)
	}
	for i := range rows {
		if rows[i].Field == contact {
			rows[i].Translation = "Votre e-mail"
		}
	}
	body, _ := EncodeCSV(rows)
	for _, apply := range []bool{false, true} {
		result, err := s.Transfer(ctx, actor, body, "checkout", "fr_FR", "overwrite", apply)
		if err != nil || len(result.Items) != 1 || result.Items[0].Status != map[bool]string{false: "ready", true: "applied"}[apply] {
			t.Fatal(result, err)
		}
	}
	if _, err = s.SaveCheckout(ctx, actor, first.Locale, changed.Version, map[string]*string{contact: nil}); err != nil {
		t.Fatal(err)
	}
	fr, err := s.Get(ctx, store, "checkout", 1, "fr_FR")
	if err != nil || !field(fr).Outdated || field(fr).Value == nil || *field(fr).Value != "Votre e-mail" {
		t.Fatal("lost translation or review", err)
	}
	err = pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		var buf bytes.Buffer
		if err := ExportFieldMember(ctx, tx, store, &buf); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "DELETE FROM commerce.translation_fields"); err != nil {
			return err
		}
		return RestoreFieldMember(ctx, tx, store, &buf)
	})
	if err != nil {
		t.Fatal(err)
	}
	fr, err = s.Get(ctx, store, "checkout", 1, "fr_FR")
	if err != nil || field(fr).Value == nil || *field(fr).Value != "Votre e-mail" {
		t.Fatal("lost restored translation", err)
	}
}

// Check the database role used by the API, not just the migration owner.
// A stale editor or an in-flight language switch must not replace new text.
func TestCheckoutContentWithAPIRole(t *testing.T) {
	c := newCSVFixture(t)
	ctx := t.Context()
	if _, err := c.db.Exec(ctx, `INSERT INTO store_markets(markets) VALUES('[{"id":"us","primary":true,"languages":["en_US","fr_FR"]}]');
 INSERT INTO commerce.store_settings(checkout_settings) VALUES('{"privacy":{"checkout_notice":"See [terms]"}}')`); err != nil {
		t.Fatal(err)
	}
	v, err := c.s.DefaultCheckout(ctx, c.a.StoreID)
	if err != nil {
		t.Fatal(err)
	}
	a, b := "Contact us", "Email us"
	results := make(chan error, 2)
	for _, text := range []*string{&a, &b} {
		go func() {
			_, err := c.s.SaveCheckout(ctx, c.a, v.Locale, v.Version, map[string]*string{"checkout.contact": text})
			results <- err
		}()
	}
	one, two := <-results, <-results
	if one != nil && two != nil || !errors.Is(errors.Join(one, two), ErrFieldConflict) {
		t.Fatalf("concurrent results %v, %v", one, two)
	}
	fr, err := c.s.Get(ctx, c.a.StoreID, "checkout", 1, "fr_FR")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.s.Save(ctx, c.a, "checkout", 1, "fr_FR", fr.Version, map[string]*string{checkoutNotice: &a}); !errors.Is(err, ErrInvalidField) {
		t.Fatal("missing terms", err)
	}
	label := "Voir [terms]"
	if _, err = c.s.Save(ctx, c.a, "checkout", 1, "fr_FR", fr.Version, map[string]*string{checkoutNotice: &label}); err != nil {
		t.Fatal(err)
	}
}
