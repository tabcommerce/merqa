package content

import (
	"log/slog"
	"testing"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/platform/pgtest"
)

func TestEditFilePreservesURLAndChecksRevision(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	ctx := t.Context()
	var id int64
	if err := db.QueryRow(ctx, "INSERT INTO commerce.media_files(name,url) VALUES ('Before','/asset') RETURNING id").Scan(&id); err != nil {
		t.Fatal(err)
	}
	service := New(Deps{DB: db, Audit: audit.New(audit.Deps{DB: db, Logger: slog.Default()})})
	actor := audit.Actor{StoreID: store}
	in := FileInput{Name: "After", AltText: "Description"}
	got, err := service.SaveFile(ctx, actor, id, "1", in)
	if err != nil || got.Name != in.Name || got.AltText != in.AltText || got.URL != "/asset" || got.Version != "2" {
		t.Fatalf("saved %+v: %v", got, err)
	}
	if _, err = service.SaveFile(ctx, actor, id, "1", FileInput{Name: "Stale"}); err == nil {
		t.Fatal("stale edit accepted")
	}
}
