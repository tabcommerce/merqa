package forms

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/storefront/internal/storeapi"
)

func TestSubmissionVersionAndReplay(t *testing.T) {
	ctx, db := t.Context(), pgtest.Pool(t)
	if _, err := db.Exec(ctx, `INSERT INTO commerce.forms(id,title,handle,status,fields,notify_emails,create_key,create_digest) VALUES(5,'Sizing','sizing','active','[{"key":"note","label":"Size","type":"text"}]','{mail@example.test}','create','abc')`); err != nil {
		t.Fatal(err)
	}
	const save = `SELECT coalesce(commerce.submit_form(5,$1,$2,'','en',$3),0)`
	var id, got int64
	if err := db.QueryRow(ctx, save, 1, `{"note":"L"}`, "original").Scan(&id); err != nil || id <= 0 {
		t.Fatal(id, err)
	}
	if _, err := db.Exec(ctx, `UPDATE commerce.forms SET title='New',fields='[{"key":"note","label":"Location","type":"text"}]' WHERE id=5`); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(ctx, save, 1, `{"note":"L"}`, "original").Scan(&got); err != nil || got != -id {
		t.Fatal(got, err)
	}
	if err := db.QueryRow(ctx, save, 1, `{"note":"L"}`, "stale-key").Scan(&got); err != nil || got != 0 {
		t.Fatal(got, err)
	}
	if err := db.QueryRow(ctx, save, 2, `{"note":"L"}`, "original").Scan(&got); err == nil {
		t.Fatal("accepted changed intent")
	}
	// At the HTTP service boundary the receipt must be checked before
	// validating against the updated form, even if its fields have changed.
	store := pgtest.Store(t, db)
	s := New(Deps{DB: db, Host: func(context.Context, string) (uuid.UUID, error) { return store, nil }})
	in := Submission{Revision: 1, Locale: "en", Key: "original", Values: json.RawMessage(`{"note":"L"}`)}
	post := func() error {
		return s.Submit(storeapi.WithChallenge(ctx, storeapi.ChallengeVerified), "shop.test", "192.0.2.1", 5, in)
	}
	if err := post(); err != nil {
		t.Fatal("lost response after edit", err)
	}
	in.Values = json.RawMessage(`{"note":"M"}`)
	var conflict *pgconn.PgError
	if err := post(); !errors.As(err, &conflict) || conflict.Code != "23505" {
		t.Fatal("accepted changed answer", err)
	}
	in.Key = "another-key"
	if err := post(); !errors.Is(err, ErrStale) {
		t.Fatal("accepted stale revision", err)
	}
	if err := db.QueryRow(ctx, `SELECT count(*) FROM river_job WHERE kind='formmail'`).Scan(&got); err != nil || got != 1 {
		t.Fatal(got, err)
	}
}
