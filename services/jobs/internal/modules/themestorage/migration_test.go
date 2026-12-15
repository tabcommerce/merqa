package themestorage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"testing"

	"github.com/google/uuid"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/pgtest"
)

func TestThemeBackfillCatchesLateLegacyWriters(t *testing.T) {
	ctx := context.Background()
	db := pgtest.IsolatedPool(t)
	pgtest.Store(t, db)
	var themeID uuid.UUID
	if err := db.QueryRow(ctx, `INSERT INTO themes(name,role) VALUES ('Legacy', 'unpublished') RETURNING id`).Scan(&themeID); err != nil {
		t.Fatal(err)
	}
	seed := func(path string, body []byte, writeBody bool) [32]byte {
		t.Helper()
		ref := sha256.Sum256(body)
		if writeBody {
			if _, err := db.Exec(ctx, `INSERT INTO theme_blobs(sha256,body) VALUES($1,$2)`, ref[:], body); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := db.Exec(ctx, `INSERT INTO theme_files(theme_id,path,sha256,size) VALUES ($1, $2, $3, $4)`, themeID, path, ref[:], len(body)); err != nil {
			t.Fatal(err)
		}
		return ref
	}
	first, late := []byte("a late legacy writer"), []byte("another legacy writer")
	firstSum, lateSum := sha256.Sum256(first), sha256.Sum256(late)
	if bytes.Compare(firstSum[:], lateSum[:]) < 0 {
		first, late = late, first
	}
	seed("layout/theme.liquid", first, true)
	objects := assetstore.NewDirectoryThemeObjects(t.TempDir())
	migration := Migration{DB: db, Objects: objects}
	batch, err := migration.Step(ctx, Backfill, nil, 1)
	if err != nil || batch.Verified != 1 {
		t.Fatalf("first backfill: %+v, %v", batch, err)
	}
	seed("snippets/late.liquid", late, true)
	batch, err = migration.Step(ctx, Backfill, batch.After, 1)
	if err != nil || !batch.Done {
		t.Fatalf("resume after watermark: %+v, %v", batch, err)
	}
	batch, err = migration.Step(ctx, Reconcile, nil, 8)
	if err != nil || batch.Verified != 1 || len(batch.Issues) != 1 {
		t.Fatalf("full reconcile missed late write: %+v, %v", batch, err)
	}
	batch, err = migration.Step(ctx, Backfill, nil, 8)
	if err != nil || batch.Verified != 2 || len(batch.Issues) != 0 {
		t.Fatalf("second pass did not catch up: %+v, %v", batch, err)
	}
	ref := seed("snippets/missing.liquid", []byte("unavailable"), false)
	if batch, err := migration.Step(ctx, Backfill, nil, 8); err != nil || batch.Verified != 2 || len(batch.Issues) != 1 || batch.Issues[0].SHA256 != ref {
		t.Fatalf("missing source was hidden: %+v, %v", batch, err)
	}
}

func TestCutoverRollbackPreservesPostCutoverWrites(t *testing.T) {
	ctx := context.Background()
	db := pgtest.IsolatedPool(t)
	pgtest.Store(t, db)
	var themeID uuid.UUID
	if err := db.QueryRow(ctx, `INSERT INTO themes(name,role) VALUES ('Rollback', 'main') RETURNING id`).Scan(&themeID); err != nil {
		t.Fatal(err)
	}
	legacy := []byte("legacy layout")
	sum := sha256.Sum256(legacy)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO theme_blobs(sha256,body) VALUES($1,$2)`, sum[:], legacy)
	exec(`INSERT INTO theme_files(theme_id,path,sha256,size) VALUES ($1, 'layout/theme.liquid', $2, $3)`, themeID, sum[:], len(legacy))
	objects := assetstore.NewDirectoryThemeObjects(t.TempDir())
	m := Migration{DB: db, Objects: objects, AssetsDir: t.TempDir()}
	if batch, err := m.Step(ctx, Backfill, nil, 8); err != nil || batch.Verified != 1 {
		t.Fatalf("backfill: %+v, %v", batch, err)
	}
	frozen, err := m.Freeze(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `UPDATE theme_blobs SET body=body WHERE sha256=$1`, sum[:]); err == nil {
		t.Fatal("old binary wrote through freeze")
	}
	if _, err := m.Promote(ctx, frozen.Epoch+1, 8); err == nil {
		t.Fatal("stale epoch accepted")
	}
	primary, err := m.Promote(ctx, frozen.Epoch, 8)
	if err != nil || primary.Phase != "primary" {
		t.Fatalf("promote: %+v, %v", primary, err)
	}
	if _, err := db.Exec(ctx, `UPDATE theme_blobs SET body=body WHERE sha256=$1`, sum[:]); err == nil {
		t.Fatal("old writer accepted after cutover")
	}
	after := []byte("post-cutover template")
	ref := assetstore.NewThemeObjectRef(assetstore.ThemeFile, after)
	stage := func(ref assetstore.ThemeObjectRef, body []byte) assetstore.ThemeObjectRef {
		t.Helper()
		if err := db.QueryRow(ctx, `INSERT INTO theme_content_objects(kind,sha256,size,verified,protected_until) VALUES('objects',$1,$2,true,now()) RETURNING id`, ref.Hash[:], ref.Size).Scan(&ref.Generation); err != nil {
			t.Fatal(err)
		}
		if err := objects.Put(ctx, ref, body); err != nil {
			t.Fatal(err)
		}
		return ref
	}
	if _, err := db.Exec(ctx, `INSERT INTO theme_files(theme_id,path,sha256,size) VALUES ($1, 'templates/index.json', $2, $3)`, themeID, ref.Hash[:], ref.Size); err == nil {
		t.Fatal("unwritten object was attached")
	}
	ref = stage(ref, after)
	exec(`INSERT INTO theme_files(theme_id,path,sha256,size) VALUES ($1, 'templates/index.json', $2, $3)`, themeID, ref.Hash[:], ref.Size)
	overlay := []byte(`{"templates/index.json":"{}"}`)
	overlayRef := stage(assetstore.NewThemeObjectRef(assetstore.ThemeFile, overlay), overlay)
	var preview uuid.UUID
	if err := db.QueryRow(ctx, `INSERT INTO preview_sessions(theme_id,token_hash,kind,expires_at) VALUES ($1, sha256('rb'::bytea), 'editor', now()+interval '1 hour') RETURNING id`, themeID).Scan(&preview); err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE preview_sessions SET sequence=2,overlay_object_sequence=2,overlay_object_id=$2 WHERE id=$1`, preview, overlayRef.Generation)
	frozen, err = m.Freeze(ctx)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := m.RestoreLegacy(ctx, frozen.Epoch, 1)
	if err != nil || restored.Phase != "legacy" {
		t.Fatalf("restore: %+v, %v", restored, err)
	}
	var body []byte
	if err := db.QueryRow(ctx, `SELECT body FROM theme_blobs WHERE sha256=$1`, ref.Hash[:]).Scan(&body); err != nil || !bytes.Equal(body, after) {
		t.Fatalf("new body lost: %q, %v", body, err)
	}
	var active bool
	if err := db.QueryRow(ctx, `SELECT role='main' FROM themes WHERE id=$1`, themeID).Scan(&active); err != nil || !active {
		t.Fatalf("publication role lost: %v, %v", active, err)
	}
	if err := db.QueryRow(ctx, `SELECT overlay_object_id IS NULL AND sequence=2 AND overlay=$2::jsonb FROM preview_sessions WHERE id=$1`, preview, string(overlay)).Scan(&active); err != nil || !active {
		t.Fatalf("overlay lost: %v, %v", active, err)
	}
}
