package storeexit

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/jobs/internal/persistence/postgres/exitrestore"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/pgtest"
)

// translationLines returns the fields.ndjson of a translations member.
func translationLines(t *testing.T, archive []byte) []byte {
	t.Helper()
	z, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil || len(z.File) != 1 {
		t.Fatalf("translations member: %v", err)
	}
	f, err := z.File[0].Open()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	lines, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	return lines
}

// A store restore writes every translation and then rewrites the store identity in one transaction. The
// search projection used to take a transaction-scoped advisory lock per product and language, which
// exhausts the server's shared lock table long before 50,000 products in two languages (SQLSTATE 53200).
// The restored store then exports the same member: its pages used to re-sort the table each (minutes).
func TestRestoreWritesALargeCatalogsTranslationsInOneTransaction(t *testing.T) {
	if testing.Short() {
		t.Skip("writes 300,000 translation fields")
	}
	const products, fields = 50000, 300000
	db := pgtest.IsolatedPool(t)
	store := pgtest.Store(t, db)
	ctx := t.Context()
	cutoff := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	count := func(q pgx.Tx, sql string, args ...any) (n int64) {
		t.Helper()
		if err := q.QueryRow(ctx, sql, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// The source store's member, in the order WriteTranslations writes it.
	var archive bytes.Buffer
	z := zip.NewWriter(&archive)
	entry, err := translationEntry(z)
	if err != nil {
		t.Fatal(err)
	}
	enc := json.NewEncoder(entry)
	_ = enc.Encode(translationHeader{1})
	digest := strings.Repeat("a", 64)
	for p := int64(1); p <= products; p++ {
		for _, l := range [][3]string{{"de_DE", "Baumwollkapuzenpullover", "Kurzbeschreibung"}, {"zh_CN", "经典纯棉连帽卫衣", "简短介绍"}} {
			for _, f := range [][2]string{{"description", fmt.Sprintf("<p>%s %d</p>", l[2], p)}, {"short_description", fmt.Sprintf("%s %d", l[2], p)}, {"title", fmt.Sprintf("%s %d", l[1], p)}} {
				if err := enc.Encode(translationField{store, "product", p, "", l[0], f[0], f[1], digest, uuid.New()}); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	_ = enc.Encode(translationEnd{fields})
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}

	// The target: restore, then the identity rewrite, in the restore's single transaction.
	renamed := uuid.New()
	rollback := errors.New("leave the target as it was")
	err = pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		if err := RestoreTranslations(ctx, exitrestore.New(tx), store, cutoff, bytes.NewReader(archive.Bytes()), fields); err != nil {
			return err
		}
		if err := exitrestore.New(tx).RebindArchiveNativeSources(ctx, exitrestore.RebindArchiveNativeSourcesParams{OldID: store, NewID: renamed}); err != nil {
			return err
		}
		if n := count(tx, `SELECT count(*) FROM commerce.translation_fields WHERE source_id=$1`, renamed); n != fields {
			t.Errorf("%d fields carry the new identity, want %d", n, fields)
		}
		if n := count(tx, `SELECT count(*) FROM commerce.translation_search_texts WHERE title_lower<>'' AND summary_lower<>''`); n != 2*products {
			t.Errorf("%d search rows, want one per product and language (%d)", n, 2*products)
		}
		if n := count(tx, `SELECT count(*) FROM commerce.translation_search_texts
WHERE product_id=$1 AND locale='zh_CN' AND strpos(title_lower,'卫衣')>0 AND summary_lower=$2`, products, "简短介绍 50000"); n != 1 {
			t.Error("the last product's Chinese texts are not searchable")
		}
		// What the transaction still holds must not grow with the catalog: the store-wide locks, no per-row ones.
		if n := count(tx, `SELECT count(*) FROM pg_locks WHERE pid=pg_backend_pid() AND locktype='advisory'`); n > 4 {
			t.Errorf("the transaction holds %d advisory locks", n)
		}
		// The restored store exports what it was given, under its new identity.
		var exported bytes.Buffer
		start := time.Now()
		n, err := WriteTranslations(ctx, sqlc.New(tx), renamed, cutoff, &exported)
		if err != nil || n != fields {
			t.Fatalf("export of the restored fields: %d, %v", n, err)
		}
		if took := time.Since(start); took > time.Minute {
			t.Errorf("exporting %d fields took %s", fields, took)
		} else {
			t.Logf("exported %d fields in %s", fields, took.Round(time.Millisecond))
		}
		want := bytes.ReplaceAll(translationLines(t, archive.Bytes()), []byte(store.String()), []byte(renamed.String()))
		if !bytes.Equal(translationLines(t, exported.Bytes()), want) {
			t.Error("the exported member differs from the restored one")
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("restore of %d translation fields in one transaction: %v", fields, err)
	}
}
