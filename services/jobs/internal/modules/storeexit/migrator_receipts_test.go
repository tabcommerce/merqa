package storeexit

import (
	"bytes"
	"testing"
	"time"

	"github.com/google/uuid"

	"tabcommerce.io/jobs/internal/persistence/postgres/exitrestore"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/pgtest"
)

func TestMigratorReceiptBundleRoundTrip(t *testing.T) {
	db := pgtest.Pool(t)
	ctx := t.Context()
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	_, err = tx.Exec(ctx, `INSERT INTO commerce.migrator_receipts(source_kind,source_id,target_type,target_id,content_digest) SELECT 'woo','sample:'||i,'order',i,sha256(i::text::bytea) FROM generate_series(1,270) i`)
	if err != nil {
		t.Fatal(err)
	}
	var first, again bytes.Buffer
	write := func(b *bytes.Buffer) {
		t.Helper()
		n, e := writeMigratorReceipts(ctx, sqlc.New(tx), uuid.Nil, time.Time{}, b)
		if n != 270 || e != nil {
			t.Fatal(n, e)
		}
	}
	write(&first)
	if _, err = tx.Exec(ctx, `DELETE FROM commerce.migrator_receipts`); err != nil {
		t.Fatal(err)
	}
	if err = restoreMigratorReceipts(ctx, exitrestore.New(tx), uuid.Nil, time.Time{}, bytes.NewReader(first.Bytes()), 270); err != nil {
		t.Fatal(err)
	}
	write(&again)
	if !bytes.Equal(first.Bytes(), again.Bytes()) {
		t.Fatal("restored receipts differ")
	}
}
