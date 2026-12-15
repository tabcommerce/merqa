package themes

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/platform/pgtest"
)

func TestEraseStoreThemesRemovesPrivateBodiesAndKeepsOtherStore(t *testing.T) {
	s, db := newService(t)
	ctx := context.Background()
	a := pgtest.Store(t, db)
	peer, b := peerService(t, s)
	th, err := s.InstallStarter(ctx, a, "")
	if err != nil {
		t.Fatal(err)
	}
	other, err := peer.InstallStarter(ctx, b, "")
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = s.Save(ctx, a, th.ID, []Change{{Path: "snippets/private-note.liquid", Content: []byte("Owner private export text")}})
	if err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if err = s.EraseStore(ctx, tx, a); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	var count int
	if err = db.QueryRow(ctx, `SELECT count(*) FROM theme_blobs WHERE body=$1`, []byte("Owner private export text")).Scan(&count); err != nil || count != 0 {
		t.Fatalf("private body retained %d %v", count, err)
	}
	if _, docs, err := peer.Documents(ctx, b, other.ID); err != nil || len(docs) == 0 {
		t.Fatalf("other store damaged %d %v", len(docs), err)
	}
}

func TestThemeDevelopmentEraseConcurrentWriters(t *testing.T) {
	s, db := newService(t)
	ctx := t.Context()
	a := pgtest.Store(t, db)
	peer, b := peerService(t, s)
	files := officialFixture("Theme erase fixture")
	th, err := s.install(ctx, a, "Erase me", "test", files)
	if err != nil {
		t.Fatal(err)
	}
	other, err := peer.install(ctx, b, "Keep me", "test", files)
	if err != nil {
		t.Fatal(err)
	}
	shared := []byte("Historical shared body " + uuid.NewString())
	for _, target := range []struct{ store, id uuid.UUID }{{a, th.ID}, {b, other.ID}} {
		if _, _, err = map[uuid.UUID]*Service{a: s, b: peer}[target.store].Save(ctx, target.store, target.id, []Change{{Path: "snippets/shared.liquid", Content: shared}}); err != nil {
			t.Fatal(err)
		}
	}
	// The other store now references these bytes only through its history.
	if _, _, err = peer.Save(ctx, b, other.ID, []Change{{Path: "snippets/shared.liquid", ExpectedSHA256: hexSum(sumOf(shared))}}); err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	if _, err = tx.Exec(ctx, `SELECT singleton FROM stores WHERE singleton FOR NO KEY UPDATE`); err != nil {
		t.Fatal(err)
	}
	cfg := db.Config()
	name := "theme_writer_" + uuid.NewString()
	cfg.ConnConfig.RuntimeParams["application_name"] = name
	writerPool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	// Roll back the lock before cleanup waits for an in-flight writer.
	t.Cleanup(writerPool.Close)
	writer := New(Deps{DB: writerPool, Assets: s.deps.Assets})
	done := make(chan error, 1)
	go func() {
		_, _, e := writer.Save(ctx, a, th.ID, []Change{{Path: "snippets/racing.liquid", Content: []byte("must not resurrect")}})
		done <- e
	}()
	blocker := tx.Conn().PgConn().PID()
	for {
		select {
		case err := <-done:
			t.Fatalf("writer completed before being blocked by the erase transaction: %v", err)
		default:
		}
		var waiting bool
		if err = db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE application_name=$1 AND $2 = ANY(pg_blocking_pids(pid)))`, name, int32(blocker)).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
	}
	if _, err = tx.Exec(ctx, `INSERT INTO store_exit(singleton) VALUES (true)`); err != nil {
		t.Fatal(err)
	}
	if err = s.EraseStore(ctx, tx, a); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err = <-done; !errors.Is(err, ErrStoreExited) {
		t.Fatalf("racing writer was not closed: %v", err)
	}
	var count int
	if err = db.QueryRow(ctx, `SELECT count(*) FROM theme_revisions WHERE true`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("erased history resurrected: %d %v", count, err)
	}
	if err = peer.deps.DB.QueryRow(ctx, `SELECT count(*) FROM theme_blobs WHERE sha256=$1`, sumOf(shared)).Scan(&count); err != nil || count != 1 {
		t.Fatalf("other tenant's historical body removed: %d %v", count, err)
	}
}
