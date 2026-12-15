package translations

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/platform/pgtest"
)

func fieldTx(t *testing.T) (pgx.Tx, uuid.UUID) {
	t.Helper()
	p := pgtest.IsolatedPool(t)
	store := pgtest.Store(t, p)
	tx, err := p.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	return tx, store
}

func emptyEdit(t *testing.T, tx pgx.Tx, k FieldTarget, source SourceField, value *string) FieldEdit {
	t.Helper()
	f, err := ReadField(t.Context(), tx, k, source)
	if err != nil || f.Value != nil {
		t.Fatalf("expected empty scope: %+v, %v", f, err)
	}
	return FieldEdit{ExpectedRevision: f.Revision, SourceDigest: f.SourceDigest, Value: value}
}

func TestTranslationFieldUsesStoreIdentity(t *testing.T) {
	tx, store := fieldTx(t)
	k := FieldTarget{StoreID: store, ObjectType: "product", ObjectID: 17, Locale: "fr_FR", Field: "title"}
	source := SourceField{Text: "Original"}
	value := "Titre"
	if _, err := WriteField(t.Context(), tx, k, source, emptyEdit(t, tx, k, source, &value)); err != nil {
		t.Fatal(err)
	}
	var id uuid.UUID
	if err := tx.QueryRow(t.Context(), `SELECT source_id FROM commerce.translation_fields WHERE true`).Scan(&id); err != nil || id != store {
		t.Fatalf("source %v: %v", id, err)
	}
}

func TestTranslationFieldCASAndReconfirmation(t *testing.T) {
	tx, store := fieldTx(t)
	ctx := t.Context()
	target := FieldTarget{StoreID: store, ObjectType: "product", ObjectID: 17, Locale: "fr_FR", Field: "title"}
	original := SourceField{Text: "First\r\nline"}
	text := "Premier"
	edit := emptyEdit(t, tx, target, original, &text)
	missingRevision := edit.ExpectedRevision
	edit.SourceDigest = sourceDigest("First\nline")
	version, err := WriteField(ctx, tx, target, original, edit)
	if err != nil || version == uuid.Nil {
		t.Fatalf("first save: %v, %v", version, err)
	}
	if _, err := WriteField(ctx, tx, target, original, edit); !errors.Is(err, ErrFieldConflict) {
		t.Fatalf("stale revision: %v", err)
	}
	edit.ExpectedRevision = version
	if retry, err := WriteField(ctx, tx, target, original, edit); err != nil || retry != version {
		t.Fatalf("no-op: %v, %v", retry, err)
	}
	changed := SourceField{Text: "New title"}
	f, err := ReadField(ctx, tx, target, changed)
	if err != nil || f.Value == nil || *f.Value != text || !f.Outdated {
		t.Fatalf("outdated text lost: %+v, %v", f, err)
	}
	if _, err := WriteField(ctx, tx, target, changed, edit); !errors.Is(err, ErrFieldConflict) {
		t.Fatalf("stale source: %v", err)
	}
	edit.SourceDigest = sourceDigest(changed.Text)
	next, err := WriteField(ctx, tx, target, changed, edit)
	if err != nil || next == version {
		t.Fatalf("reconfirmation: %v, %v", next, err)
	}
	edit.Value = nil
	if _, err := WriteField(ctx, tx, target, changed, edit); !errors.Is(err, ErrFieldConflict) {
		t.Fatalf("stale clear: %v", err)
	}
	edit.ExpectedRevision = next
	if _, err := WriteField(ctx, tx, target, changed, edit); err != nil {
		t.Fatal(err)
	}
	f, err = ReadField(ctx, tx, target, changed)
	if err != nil || f.Value != nil || f.Revision == missingRevision || f.Revision == next || f.Outdated {
		t.Fatalf("cleared: %+v, %v", f, err)
	}
}
