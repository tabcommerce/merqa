package themecache

import (
	"context"
	"crypto/sha256"
	"errors"
	"testing"

	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/pgtest"
)

func TestCentralColdWarmThemeObjectReads(t *testing.T) {
	ctx := context.Background()
	db := pgtest.IsolatedPool(t)
	store := pgtest.Store(t, db)
	otherDB := pgtest.IsolatedPool(t)
	other := pgtest.Store(t, otherDB)
	const body = `{"sections":{},"order":[]}`
	id := seedTheme(t, db, store, body)
	ref := assetstore.NewThemeObjectRef(assetstore.ThemeFile, []byte(body))
	if err := db.QueryRow(ctx, `INSERT INTO theme_content_objects(kind,sha256,size,verified,protected_until)
	  VALUES('objects',$1,$2,true,now()) RETURNING id`, ref.Hash[:], ref.Size).Scan(&ref.Generation); err != nil {
		t.Fatal(err)
	}
	objects := assetstore.NewDirectoryThemeObjects(t.TempDir())
	if err := objects.Put(ctx, ref, []byte(body)); err != nil {
		t.Fatal(err)
	}
	cache := New(Deps{DB: db, ContentObjects: objects})
	if _, err := db.Exec(ctx, `DELETE FROM theme_blobs WHERE sha256=$1`, ref.Hash[:]); err != nil {
		t.Fatal(err)
	}
	assertLive := func() {
		t.Helper()
		live, err := cache.Load(ctx, store, id, 1)
		if err != nil {
			t.Fatal(err)
		}
		if content, err := live.GetThemeFile(ctx, "templates/index.json"); string(content) != body || err != nil {
			t.Fatalf("body = %q, err = %v", content, err)
		}
	}
	assertLive()
	if err := objects.Delete(ctx, ref); err != nil {
		t.Fatal(err)
	}
	assertLive() // The cache already verified the exact bytes.
	if _, err := newCache(otherDB).Load(ctx, other, id, 1); !errors.Is(err, ErrNoLiveTheme) {
		t.Fatalf("other store read cached theme: %v", err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO theme_blobs(sha256,body) VALUES($1,$2)`, ref.Hash[:], []byte(body)); err != nil {
		t.Fatal(err)
	}
	cold := New(Deps{DB: db, ContentObjects: objects})
	if _, err := cold.Load(ctx, store, id, 1); !errors.Is(err, assetstore.ErrObjectMissing) {
		t.Fatalf("canonical outage should fail on cold read: %v", err)
	}
}

func TestFetchedObjectsSurviveAFailedColdLoad(t *testing.T) {
	ctx := context.Background()
	db := pgtest.IsolatedPool(t)
	store := pgtest.Store(t, db)
	index, section := `{"sections":{"a":{"type":"a"}},"order":["a"]}`, `<p>section a</p>`
	id := seedTheme(t, db, store, index)
	sectionSum := sha256.Sum256([]byte(section))
	if _, err := db.Exec(ctx, `INSERT INTO theme_files (theme_id, path, sha256, size) VALUES ($1, 'sections/a.liquid', $2, $3)`, id, sectionSum[:], len(section)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `DELETE FROM theme_revisions WHERE theme_id=$1`, id); err != nil {
		t.Fatal(err)
	}
	snapshotTheme(t, db, store, id)
	objects := assetstore.NewDirectoryThemeObjects(t.TempDir())
	refs := map[string]assetstore.ThemeObjectRef{}
	for _, body := range []string{index, section} {
		ref := assetstore.NewThemeObjectRef(assetstore.ThemeFile, []byte(body))
		if err := db.QueryRow(ctx, `INSERT INTO theme_content_objects(kind,sha256,size,verified,protected_until)
		  VALUES('objects',$1,$2,true,now()) RETURNING id`, ref.Hash[:], ref.Size).Scan(&ref.Generation); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(ctx, `DELETE FROM theme_blobs WHERE sha256=$1`, ref.Hash[:]); err != nil {
			t.Fatal(err)
		}
		refs[body] = ref
	}
	if err := objects.Put(ctx, refs[index], []byte(index)); err != nil {
		t.Fatal(err)
	}
	cache := New(Deps{DB: db, ContentObjects: objects})
	if _, err := cache.Load(ctx, store, id, 1); err == nil {
		t.Fatal("load with a missing object succeeded")
	}
	// The section arrives and the index object disappears: the index fetched
	// by the failed load is still in memory.
	if err := objects.Put(ctx, refs[section], []byte(section)); err != nil {
		t.Fatal(err)
	}
	if err := objects.Delete(ctx, refs[index]); err != nil {
		t.Fatal(err)
	}
	live, err := cache.Load(ctx, store, id, 1)
	if err != nil {
		t.Fatalf("second load refetched what the first had: %v", err)
	}
	if body, err := live.GetThemeFile(ctx, "templates/index.json"); err != nil || string(body) != index {
		t.Fatalf("index = %q, %v", body, err)
	}
}
