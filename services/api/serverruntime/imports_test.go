package serverruntime

import (
	"github.com/google/uuid"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/riverqueue"
	"testing"
)

func TestSplitWooWorkerUsesNativeWriterCredential(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	t.Setenv("WOO_IMPORT_POSTGRES_DSN", db.Config().ConnString())
	t.Setenv("MERQA_STORE_ID", store.String())
	// The queue and the writer may use different database roles. The page here
	// already expired, so the writer should release its one connection after the lookup.
	run := WooImportRunner(nil, nil, false)
	if err := run(t.Context(), riverqueue.WooImportPage{Store: store, Session: uuid.New(), Job: uuid.New(), Revision: 1}); err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), riverqueue.WooImportPage{Store: uuid.New(), Session: uuid.New(), Job: uuid.New(), Revision: 1}); err == nil {
		t.Fatal("writer accepted another instance identity")
	}
}
