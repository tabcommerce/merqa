package storerestore_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/jobs/storearchive"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
	"tabcommerce.io/platform/storeidentity"
)

type fixture struct {
	db      *pgxpool.Pool
	id      uuid.UUID
	key     *sealedbox.PrivateKey
	archive string
}

func sourceFixture(t *testing.T) *fixture {
	t.Helper()
	db := pgtest.PristinePool(t)
	id := uuid.MustParse("61000000-0000-4000-8000-000000000001")
	if err := storeidentity.Init(t.Context(), db, id, "Portable"); err != nil {
		t.Fatal(err)
	}
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("SEALING_KEY", key.Encode())
	t.Setenv("PAYMENTS_SEALING_KEY", "")
	return &fixture{db, id, key, filepath.Join(t.TempDir(), "store.zip")}
}
func (f *fixture) export(t *testing.T) {
	t.Helper()
	if err := storearchive.Export(t.Context(), f.db, f.id.String(), f.archive, "transfer", "", []byte(f.key.Encode())); err != nil {
		t.Fatal(err)
	}
}
func (f *fixture) restore(ctx context.Context, target *pgxpool.Pool) error {
	return storearchive.Restore(ctx, target, f.id.String(), f.archive, f.key, f.key, nil, nil, false)
}

func TestRestoreRetryAndIdempotentJob(t *testing.T) {
	ctx := t.Context()
	f := sourceFixture(t)
	if _, err := f.db.Exec(ctx, "INSERT INTO commerce.products(id,title,slug,status,product_kind) VALUES(88,'Tea','tea','active','simple')"); err != nil {
		t.Fatal(err)
	}
	f.export(t)
	dst := pgtest.PristinePool(t)
	_, err := dst.Exec(ctx, `CREATE FUNCTION refuse_restore() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'injected commit failure'; END $$;
 CREATE CONSTRAINT TRIGGER refuse_restore AFTER INSERT ON public.store_restore_state DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION refuse_restore()`)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.restore(ctx, dst); err == nil {
		t.Fatal("restore committed")
	}
	var unchanged bool
	if err = dst.QueryRow(ctx, `SELECT NOT EXISTS(SELECT FROM commerce.products) AND NOT EXISTS(SELECT FROM public.store_restore_state) AND NOT EXISTS(SELECT FROM public.store_identity)
 AND NOT is_called AND last_value=1 FROM commerce.products_id_seq`).Scan(&unchanged); err != nil || !unchanged {
		t.Fatalf("rollback changed data or allocator: %v", err)
	}
	if _, err = dst.Exec(ctx, "DROP TRIGGER refuse_restore ON public.store_restore_state"); err != nil {
		t.Fatal(err)
	}
	if err = f.restore(ctx, dst); err != nil {
		t.Fatal(err)
	}
	var first, again string
	stmt := "SELECT to_jsonb(s)::text FROM public.store_restore_state s"
	if err = dst.QueryRow(ctx, stmt).Scan(&first); err != nil {
		t.Fatal(err)
	}
	if err = f.restore(ctx, dst); err != nil {
		t.Fatal(err)
	}
	if err = dst.QueryRow(ctx, stmt).Scan(&again); err != nil || first != again {
		t.Fatal("replay changed receipt", err)
	}
}
