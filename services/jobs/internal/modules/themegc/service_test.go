package themegc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"

	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/pgtest"
)

func TestThemeDevelopmentGarbageCollection(t *testing.T) {
	ctx := context.Background()
	db := pgtest.IsolatedPool(t)
	store := pgtest.Store(t, db)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	themeID := uuid.New()
	revisions := make([]uuid.UUID, 55)
	for i := range revisions {
		revisions[i] = uuid.New()
	}
	held := sha256.Sum256([]byte("held"))
	orphan := sha256.Sum256([]byte("orphan"))
	exec(`INSERT INTO themes(id,name,role,version) VALUES ($1, 'GC', 'main', 55)`, themeID)
	exec(`WITH r AS (INSERT INTO theme_revisions(id,theme_id,theme_version,source,digest) SELECT id, $1, n, 'save', sha256(n::text::bytea) FROM unnest($2::uuid[]) WITH ORDINALITY x(id,n) RETURNING *) INSERT INTO theme_revision_files(revision_id,path,sha256,size) SELECT id,'assets/held.css',$3,4 FROM r`, themeID, revisions, held[:])
	exec(`INSERT INTO preview_sessions(theme_id,revision_id,token_hash,kind,expires_at) VALUES ($1, $2, sha256('preview'::bytea), 'revision', now()+interval '1 hour')`, themeID, revisions[0])
	exec(`INSERT INTO theme_publication_pins(slot,revision_id) VALUES ('previous', $1), ('current', $2)`, revisions[1], revisions[54])
	op := uuid.New()
	exec(`INSERT INTO theme_uploads(id,source_theme_id,target_theme_id,base_revision_id,target_base_version,digest,request_hash) VALUES ($1, $2, $2, $3, 55, $4, $4)`, op, themeID, revisions[2], held[:])
	exec(`INSERT INTO theme_upload_files(operation_id,path,kind,sha256,size,ready) VALUES ($1, 'assets/held.css', 'asset', $2, 4, true)`, op, held[:])
	exec(`INSERT INTO theme_uploads(id,source_theme_id,target_theme_id,base_revision_id,target_base_version,digest,request_hash,state,revision_id,committed_version) VALUES ($1, $2, $2, $3, 55, $4, $4, 'committed', $3, 5)`, uuid.New(), themeID, revisions[4], held[:])
	root := t.TempDir()
	heldPath := filepath.Join(root, hex.EncodeToString(held[:]))
	orphanPath := filepath.Join(root, hex.EncodeToString(orphan[:]))
	for path, body := range map[string]string{heldPath: "held", orphanPath: "orphan"} {
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	activeStage := filepath.Join(root+".staging", store.String(), op.String())
	expiredStage := filepath.Join(root+".staging", uuid.NewString(), uuid.NewString())
	t.Cleanup(func() { os.RemoveAll(root + ".staging") })
	detachedStage := filepath.Join(filepath.Dir(activeStage), ".gc-"+uuid.NewString())
	for _, p := range []string{activeStage, expiredStage, detachedStage} {
		if err := os.MkdirAll(p, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(p, "data"), []byte("private"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	s := &Service{DB: db, AssetsDir: root}
	defer s.Close()
	if err := s.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(detachedStage); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("detached staging tree survived restart: %v", err)
	}
	var count int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM theme_revisions`).Scan(&count); err != nil || count != 54 {
		t.Fatalf("retention count=%d err=%v", count, err)
	}
	if _, err := os.Stat(orphanPath); err != nil {
		t.Fatal("grace was skipped", err)
	}
	if _, err := os.Stat(activeStage); err != nil {
		t.Fatal("active staging removed", err)
	}
	if _, err := os.Stat(expiredStage); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("deleted-store staging survived", err)
	}
	exec(`UPDATE theme_gc_candidates SET first_unreferenced_at=now()-interval '49 hours'`)
	fail := errors.New("object deletion unavailable")
	s.RemoveAsset = func(string) error {
		var idle bool
		err := db.QueryRow(ctx, `SELECT a.xact_start IS NULL FROM pg_locks l JOIN pg_stat_activity a USING(pid) WHERE l.database=(SELECT oid FROM pg_database WHERE datname=current_database()) AND l.locktype='advisory' AND l.objid=1464819720 AND l.granted AND l.mode='ExclusiveLock'`).Scan(&idle)
		if err != nil || !idle {
			t.Errorf("file deletion must hold the writer lock outside a transaction: idle=%v err=%v", idle, err)
		}
		return fail
	}
	if err := s.Run(ctx); !errors.Is(err, fail) {
		t.Fatal("deletion failure hidden", err)
	}
	s.RemoveAsset = nil
	if err := s.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(orphanPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("retry did not collect orphan", err)
	}
	if _, err := os.Stat(heldPath); err != nil {
		t.Fatal("live body removed", err)
	}
	// Expired holders release old revisions; publication pins still survive.
	exec(`UPDATE preview_sessions SET expires_at=now()-interval '1 second'`)
	exec(`UPDATE theme_uploads SET expires_at=now()-interval '1 second',updated_at=now()-interval '31 days'`)
	if err := s.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(ctx, `SELECT count(*) FROM theme_revisions`).Scan(&count); err != nil || count != 51 {
		t.Fatalf("expired holders count=%d err=%v", count, err)
	}
	if _, err := os.Stat(activeStage); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("expired staging survived", err)
	}
}

func TestThemeGCReferenceRestartsGrace(t *testing.T) {
	ctx := context.Background()
	db := pgtest.IsolatedPool(t)
	pgtest.Store(t, db)
	themeID := uuid.New()
	sum := sha256.Sum256([]byte("revived"))
	root := t.TempDir()
	path := filepath.Join(root, hex.EncodeToString(sum[:]))
	if err := os.WriteFile(path, []byte("revived"), 0600); err != nil {
		t.Fatal(err)
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, e := db.Exec(ctx, query, args...); e != nil {
			t.Fatal(e)
		}
	}
	exec(`INSERT INTO theme_gc_candidates(sha256,first_unreferenced_at) VALUES($1,now()-interval '49 hours')`, sum[:])
	exec(`INSERT INTO themes(id,name,role) VALUES ($1, 'revived', 'unpublished')`, themeID)
	exec(`INSERT INTO theme_files(theme_id,path,sha256,size) VALUES ($1, 'assets/revived.css', $2, 7)`, themeID, sum[:])
	exec(`DELETE FROM theme_files WHERE theme_id=$1`, themeID)
	s := &Service{DB: db, AssetsDir: root}
	defer s.Close()
	if err := s.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal("reused hash inherited old deletion grace", err)
	}
	var fresh bool
	if err := db.QueryRow(ctx, `SELECT first_unreferenced_at>now()-interval '1 minute' FROM theme_gc_candidates WHERE sha256=$1`, sum[:]).Scan(&fresh); err != nil || !fresh {
		t.Fatalf("grace not reset: %v %v", fresh, err)
	}
	// An admitted writer prevents a collector from observing half a manifest.
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock_shared(1464819720)`); err != nil {
		t.Fatal(err)
	}
	bounded, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	if err = s.Run(bounded); err == nil {
		t.Fatal("collector bypassed active writer lock")
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err = s.Run(ctx); err != nil {
		t.Fatal("collector could not recover after writer", err)
	}
}

func TestThemeScheduleRetention(t *testing.T) {
	ctx := context.Background()
	db := pgtest.IsolatedPool(t)
	pgtest.Store(t, db)
	themeID, op := uuid.New(), uuid.New()
	revisions := make([]uuid.UUID, 55)
	for i := range revisions {
		revisions[i] = uuid.New()
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, e := db.Exec(ctx, query, args...); e != nil {
			t.Fatal(e)
		}
	}
	exec(`INSERT INTO themes(id,name,role,version) VALUES ($1, 'Scheduled GC', 'unpublished', 55)`, themeID)
	exec(`INSERT INTO theme_revisions(id,theme_id,theme_version,source,digest) SELECT id, $1, n, 'save', sha256(n::text::bytea) FROM unnest($2::uuid[]) WITH ORDINALITY x(id,n)`, themeID, revisions)
	exec(`INSERT INTO theme_schedules(id,theme_id,revision_id,theme_version,request,request_hash,requires_custom_data,run_at) VALUES ($1, $2, $3, 1, '{}', sha256('retained'::bytea), false, now()+interval '1 hour')`, op, themeID, revisions[0])
	s := Service{DB: db}
	defer s.Close()
	if e := s.Run(ctx); e != nil {
		t.Fatal(e)
	}
	var present bool
	if e := db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM theme_revisions WHERE id=$1)`, revisions[0]).Scan(&present); e != nil || !present {
		t.Fatalf("pending pin lost %v %v", present, e)
	}
	exec(`UPDATE theme_schedules SET state='cancelled'`)
	if e := s.Run(ctx); e != nil {
		t.Fatal(e)
	}
	if e := db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM theme_revisions WHERE id=$1)`, revisions[0]).Scan(&present); e != nil || present {
		t.Fatalf("cancelled pin retained %v %v", present, e)
	}
}

func TestThemeObjectGCLeaseAndReuse(t *testing.T) {
	ctx := context.Background()
	db := pgtest.IsolatedPool(t)
	objects := assetstore.NewDirectoryThemeObjects(t.TempDir())
	body := []byte("shared overlay contents")
	ref := assetstore.NewThemeObjectRef(assetstore.ThemeFile, body)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	var overlays []uuid.UUID
	for range 2 {
		pgtest.Store(t, db)
		var session uuid.UUID
		if err := db.QueryRow(ctx, `WITH t AS (INSERT INTO themes(name,role) VALUES ('Preview', 'unpublished') RETURNING *)
		 INSERT INTO preview_sessions(theme_id,token_hash,kind,expires_at)
		 SELECT id,sha256(uuid_send(id)),'editor',now()+interval '1 hour' FROM t RETURNING id`).Scan(&session); err != nil {
			t.Fatal(err)
		}
		overlays = append(overlays, session)
	}
	if err := db.QueryRow(ctx, `INSERT INTO theme_content_objects(kind,sha256,size,verified,protected_until,candidate_at)
	  VALUES('objects',$1,$2,true,now()+interval '1 hour',now()-interval '49 hours') RETURNING id`, ref.Hash[:], ref.Size).Scan(&ref.Generation); err != nil {
		t.Fatal(err)
	}
	if err := objects.Put(ctx, ref, body); err != nil {
		t.Fatal(err)
	}
	service := &Service{DB: db, ContentObjects: objects}
	t.Cleanup(service.Close)
	run := func() {
		t.Helper()
		if err := service.Run(ctx); err != nil {
			t.Fatal(err)
		}
	}
	readable := func() {
		t.Helper()
		if _, err := objects.Read(ctx, ref); err != nil {
			t.Fatal("active content was collected", err)
		}
	}
	run()
	readable()
	exec(`UPDATE theme_content_objects SET protected_until=now()-interval '1 second' WHERE id=$1`, ref.Generation)
	exec(`UPDATE preview_sessions SET overlay_object_id=$1,overlay_object_sequence=sequence WHERE id=ANY($2::uuid[])`, ref.Generation, overlays)
	exec(`DELETE FROM preview_sessions WHERE id=$1`, overlays[0])
	run()
	readable()
	exec(`UPDATE preview_sessions SET expires_at=now()-interval '1 second' WHERE id=$1`, overlays[1])
	run()
	readable() // Reuse started a fresh grace period.
	exec(`UPDATE theme_content_objects SET candidate_at=now()-interval '49 hours' WHERE id=$1`, ref.Generation)

	lost := errors.New("object deletion response lost")
	service.ContentObjects = contentDeleteFunc(func(ctx context.Context, candidate assetstore.ThemeObjectRef) error {
		if err := objects.Delete(ctx, candidate); err != nil {
			return err
		}
		return lost
	})
	if err := service.Run(ctx); !errors.Is(err, lost) {
		t.Fatalf("ambiguous delete result: %v", err)
	}
	var retiring bool
	if err := db.QueryRow(ctx, `SELECT retiring FROM theme_content_objects WHERE id=$1`, ref.Generation).Scan(&retiring); err != nil || !retiring {
		t.Fatalf("retirement was not persisted: %v, %v", retiring, err)
	}
	service.ContentObjects = objects
	run()
	var count int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM theme_content_objects WHERE id=$1`, ref.Generation).Scan(&count); err != nil || count != 0 {
		t.Fatalf("retired generation left behind: %d, %v", count, err)
	}
	newRef := ref
	newRef.Generation = uuid.New()
	if err := objects.Put(ctx, newRef, body); err != nil {
		t.Fatal(err)
	}
	if err := objects.Delete(ctx, ref); err != nil {
		t.Fatal(err)
	}
	if _, err := objects.Read(ctx, newRef); err != nil {
		t.Fatal("old deletion affected new generation", err)
	}
}

func TestThemeSnapshotObjectGCProtection(t *testing.T) {
	ctx := context.Background()
	db := pgtest.IsolatedPool(t)
	pgtest.Store(t, db)
	objects := assetstore.NewDirectoryThemeObjects(t.TempDir())
	body := []byte("private-theme-snapshot-jpeg")
	ref := assetstore.NewThemeObjectRef(assetstore.ThemeSnapshot, body)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	themeID := uuid.New()
	exec(`INSERT INTO themes(id,name,role) VALUES ($1, 'SnapGC', 'unpublished')`, themeID)
	if err := db.QueryRow(ctx, `INSERT INTO theme_content_objects(kind,sha256,size,verified,protected_until,candidate_at)
	  VALUES('snapshots',$1,$2,true,now()-interval '1 minute',now()-interval '49 hours') RETURNING id`, ref.Hash[:], ref.Size).Scan(&ref.Generation); err != nil {
		t.Fatal(err)
	}
	if err := objects.Put(ctx, ref, body); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO theme_snapshots(theme_id,object_id,content_type,captured_version,state,captured_at) VALUES ($1, $2, 'image/jpeg', 1, 'ready', now())`, themeID, ref.Generation)

	service := &Service{DB: db, ContentObjects: objects}
	t.Cleanup(service.Close)
	if err := service.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := objects.Read(ctx, ref); err != nil {
		t.Fatalf("active theme snapshot object was collected: %v", err)
	}

	// Once the theme is deleted (cascading theme_snapshots), GC marks and reclaims the snapshot object after grace.
	exec(`DELETE FROM themes WHERE id=$1`, themeID)
	if err := service.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := objects.Read(ctx, ref); err != nil {
		t.Fatalf("newly unreferenced snapshot skipped grace window: %v", err)
	}
	exec(`UPDATE theme_content_objects SET candidate_at=now()-interval '49 hours' WHERE id=$1`, ref.Generation)
	if err := service.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := objects.Read(ctx, ref); !errors.Is(err, assetstore.ErrObjectMissing) {
		t.Fatalf("expected unreferenced snapshot object to be collected, got %v", err)
	}
}

type contentDeleteFunc func(context.Context, assetstore.ThemeObjectRef) error

func (f contentDeleteFunc) Delete(ctx context.Context, ref assetstore.ThemeObjectRef) error {
	return f(ctx, ref)
}

func TestDrainContentBacklog(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	if _, err := db.Exec(t.Context(), `INSERT INTO theme_content_objects(kind,sha256,size,verified,protected_until,candidate_at)
 SELECT 'objects',sha256(int4send(i)),4,true,now()-interval '49 hours',now()-interval '49 hours' FROM generate_series(1,1000) i`); err != nil {
		t.Fatal(err)
	}
	objects := assetstore.NewDirectoryThemeObjects(t.TempDir())
	rows, err := db.Query(t.Context(), `SELECT o.id, int4send(i) FROM generate_series(1,1000) i JOIN theme_content_objects o ON o.sha256=sha256(int4send(i))`)
	if err != nil {
		t.Fatal(err)
	}
	var refs []assetstore.ThemeObjectRef
	for rows.Next() {
		var id uuid.UUID
		var body []byte
		if err := rows.Scan(&id, &body); err != nil {
			t.Fatal(err)
		}
		ref := assetstore.NewThemeObjectRef(assetstore.ThemeFile, body)
		ref.Generation = id
		if err := objects.Put(t.Context(), ref, body); err != nil {
			t.Fatal(err)
		}
		refs = append(refs, ref)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	deleted := 0
	s := Service{DB: db, ContentObjects: contentDeleteFunc(func(ctx context.Context, ref assetstore.ThemeObjectRef) error {
		deleted++
		return objects.Delete(ctx, ref)
	})}
	if err := s.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	var remaining int
	if err := db.QueryRow(t.Context(), "SELECT count(*) FROM theme_content_objects").Scan(&remaining); err != nil {
		t.Fatal(err)
	}
	for _, ref := range refs {
		if present, err := objects.Present(t.Context(), ref); err != nil || present {
			t.Fatalf("object survived: %s, %v", ref.Generation, err)
		}
	}
	if len(refs) != 1000 || deleted != 1000 || remaining != 0 {
		t.Fatalf("deleted %d, remaining %d", deleted, remaining)
	}
}

func TestDrainPassesFailedDeletion(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	ctx := t.Context()
	if _, err := db.Exec(ctx, `INSERT INTO theme_content_objects(kind,sha256,size,verified,protected_until,candidate_at)
	SELECT 'objects',sha256(int4send(i)),4,true,now()-interval '51 hours',now()-interval '49 hours'+i*interval '1 second' FROM generate_series(1,45) i`); err != nil {
		t.Fatal(err)
	}
	var first uuid.UUID
	if err := db.QueryRow(ctx, `SELECT id FROM theme_content_objects ORDER BY candidate_at LIMIT 1`).Scan(&first); err != nil {
		t.Fatal(err)
	}
	failure := errors.New("storage temporarily unavailable")
	attempts := 0
	s := Service{DB: db, ContentObjects: contentDeleteFunc(func(ctx context.Context, r assetstore.ThemeObjectRef) error {
		if r.Generation == first {
			attempts++
			return failure
		}
		return nil
	})}
	if err := s.Run(ctx); !errors.Is(err, failure) {
		t.Fatal(err)
	}
	var remaining int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM theme_content_objects`).Scan(&remaining); err != nil || attempts != 1 || remaining != 1 {
		t.Fatalf("failed generation attempts %d, remaining %d: %v", attempts, remaining, err)
	}
}

// The grace clock for a large backlog must start even on a run with no
// already-mature deletions; otherwise marking becomes the new fixed cap.
func TestStartGraceForWholeContentBacklog(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	if _, err := db.Exec(t.Context(), `INSERT INTO theme_content_objects(kind,sha256,size,verified,protected_until)
	SELECT 'objects',sha256(int4send(i)),4,true,now()-interval '1 second' FROM generate_series(1,245)i`); err != nil {
		t.Fatal(err)
	}
	s := Service{DB: db, ContentObjects: contentDeleteFunc(func(context.Context, assetstore.ThemeObjectRef) error { t.Fatal("deleted during grace"); return nil })}
	if err := s.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	var waiting int
	if err := db.QueryRow(t.Context(), `SELECT count(*) FROM theme_content_objects WHERE candidate_at IS NOT NULL AND NOT retiring`).Scan(&waiting); err != nil || waiting != 245 {
		t.Fatalf("objects in grace: %d, %v", waiting, err)
	}
}
