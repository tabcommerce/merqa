package storeexit

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/platform/pgtest"
)

// memoryObjects is the private exit bucket: like R2, it refuses a body that
// differs from the digest the writer signed.
type memoryObjects struct {
	mu           sync.Mutex
	bodies       map[string][]byte
	beforePut    func(key string) error
	refuseDelete func(key string) bool
}

func (m *memoryObjects) PutImmutableFile(ctx context.Context, key string, body io.Reader, size int64, digest [sha256.Size]byte, _, _ string) error {
	if m.beforePut != nil {
		if err := m.beforePut(key); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	raw, err := io.ReadAll(body)
	if err != nil {
		return err
	}
	if int64(len(raw)) != size || sha256.Sum256(raw) != digest {
		return errors.New("object differs from its signed digest")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.bodies == nil {
		m.bodies = map[string][]byte{}
	}
	m.bodies[key] = raw
	return nil
}

func (m *memoryObjects) Open(ctx context.Context, key string) (io.ReadCloser, int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	raw, ok := m.bodies[key]
	if !ok {
		return nil, 0, os.ErrNotExist
	}
	return io.NopCloser(bytes.NewReader(raw)), int64(len(raw)), nil
}

func (m *memoryObjects) Delete(_ context.Context, key string) error {
	if m.refuseDelete != nil && m.refuseDelete(key) {
		return errors.New("delete unavailable")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.bodies, key)
	return nil
}

func (m *memoryObjects) keys(prefix string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var keys []string
	for key := range m.bodies {
		if strings.HasPrefix(key, prefix) {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	return keys
}

type archiveFixture struct {
	t       *testing.T
	db      *pgxpool.Pool
	objects *memoryObjects
	builder *Archiver
}

type archiveSlot struct {
	Request, Generation uuid.UUID
	State, Reason       string
	Attempts, Files     int
	Manifest            []byte
	Due, Owned          bool
}

func newArchiveFixture(t *testing.T) archiveFixture {
	db, objects := pgtest.PristinePool(t), &memoryObjects{}
	builder := &Archiver{DB: db, Objects: objects, Reviews: privateReviewDir(t.TempDir()), PrivateRoot: t.TempDir(), Logger: slog.New(slog.DiscardHandler)}
	return archiveFixture{t, db, objects, builder}
}

func (f archiveFixture) exec(query string, args ...any) {
	f.t.Helper()
	if _, err := f.db.Exec(f.t.Context(), query, args...); err != nil {
		f.t.Fatal(err)
	}
}

// ownerRequest stands in for the API's RequestExitArchive; unlike it, it also replaces a fresh archive.
const ownerRequest = `INSERT INTO commerce.exit_archives AS a (request_id,requested_by,state) VALUES (gen_random_uuid(), gen_random_uuid(), 'requested')
ON CONFLICT (singleton) DO UPDATE SET request_id=EXCLUDED.request_id,requested_by=EXCLUDED.requested_by,requested_at=now(),state='requested',reason='',
generation=NULL,lease_until=NULL,attempts=0,retry_at=now(),manifest_sha256=NULL,archive_bytes=NULL,archive_files=NULL,ready_at=NULL,expires_at=NULL
WHERE a.state IN ('ready','withdrawn')`

func (f archiveFixture) slot(store uuid.UUID) archiveSlot {
	f.t.Helper()
	var s archiveSlot
	err := f.db.QueryRow(f.t.Context(), `SELECT request_id,coalesce(generation,'00000000-0000-0000-0000-000000000000'),state,reason,attempts,coalesce(archive_files,0),
		manifest_sha256,retry_at<=now(),requested_by IS NOT NULL FROM commerce.exit_archives`).
		Scan(&s.Request, &s.Generation, &s.State, &s.Reason, &s.Attempts, &s.Files, &s.Manifest, &s.Due, &s.Owned)
	if err != nil {
		f.t.Fatal(err)
	}
	return s
}

func (f archiveFixture) receipts(store, generation uuid.UUID) []string {
	f.t.Helper()
	rows, err := f.db.Query(f.t.Context(), `SELECT name FROM commerce.exit_archive_objects WHERE generation=$1 ORDER BY name`, generation)
	if err != nil {
		f.t.Fatal(err)
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		f.t.Fatal(err)
	}
	return names
}

func (f archiveFixture) build(want error) {
	f.t.Helper()
	if built, err := f.builder.BuildOne(f.t.Context()); !built || !errors.Is(err, want) {
		f.t.Fatalf("build: claimed=%t err=%v, want %v", built, err, want)
	}
}

func (f archiveFixture) cleanup() {
	f.t.Helper()
	for {
		more, err := f.builder.CleanupOne(f.t.Context())
		if err != nil {
			f.t.Fatal(err)
		}
		if !more {
			return
		}
	}
}

func archivePrefix(store, generation uuid.UUID) string {
	return "exit/stores/" + store.String() + "/" + generation.String() + "/"
}

func TestOwnerArchiveRequestPublishesRestorableGeneration(t *testing.T) {
	t.Run("empty", func(t *testing.T) { ownerRoundTrip(t, 0) })
	t.Run("library", func(t *testing.T) { ownerRoundTrip(t, 37) })
	t.Run("multiple volumes", func(t *testing.T) { ownerRoundTrip(t, partBytes+1) })
}

func (f archiveFixture) media(a uuid.UUID, size int) (string, []byte) {
	dir := f.t.TempDir()
	f.t.Setenv("ASSETS_DIR", dir)
	f.t.Setenv("MEDIA_R2_PUBLIC_BUCKET", "")
	raw := []byte(strings.Repeat("x", size))
	hash := sha256.Sum256(raw)
	key := "media/" + a.String() + "/" + hex.EncodeToString(hash[:]) + "/test.pdf"
	f.exec(`INSERT INTO commerce.media_files(id,filename,storage_key,mime_type,size_bytes,sha256) VALUES(81,'test.pdf',$1,'application/pdf',$2,$3)`, key, len(raw), hash[:])
	file := filepath.Join(dir, key)
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(file, raw, 0600); err != nil {
		f.t.Fatal(err)
	}
	return file, raw
}

func TestArchiveRefusesIncompleteMedia(t *testing.T) {
	f := newArchiveFixture(t)
	store := pgtest.Store(t, f.db)
	file, _ := f.media(store, 3)
	f.exec(ownerRequest)
	for _, missing := range []bool{false, true} {
		if missing {
			if err := os.Remove(file); err != nil {
				t.Fatal(err)
			}
		} else if err := os.WriteFile(file, []byte("bad"), 0600); err != nil {
			t.Fatal(err)
		}
		f.exec("UPDATE commerce.exit_archives SET retry_at=now()")
		built, err := f.builder.BuildOne(t.Context())
		if !built || err == nil || f.slot(store).State == "ready" {
			t.Fatalf("incomplete library published: %t %v", built, err)
		}
	}
}

func TestArchiveRequiresEveryReceipt(t *testing.T) {
	f := newArchiveFixture(t)
	store := pgtest.Store(t, f.db)
	f.exec(ownerRequest)
	f.objects.beforePut = func(key string) error {
		if strings.HasSuffix(key, "/manifest.json") {
			f.exec("UPDATE commerce.exit_archive_objects SET sha256=sha256('bad') WHERE name<>'manifest.json'")
		}
		return nil
	}
	built, err := f.builder.BuildOne(t.Context())
	if !built || err == nil || f.slot(store).State == "ready" {
		t.Fatalf("published despite changed receipts: %t %v", built, err)
	}
}

func ownerRoundTrip(t *testing.T, size int) {
	f, ctx := newArchiveFixture(t), t.Context()
	a := pgtest.Store(t, f.db)
	var file string
	var raw []byte
	if size > 0 {
		file, raw = f.media(a, size)
		f.builder.Indexed = size > partBytes
	}
	f.exec(`INSERT INTO consent_daily(day,market,shown,accepted,rejected) VALUES ('2026-01-01', 'us', 11, 1, 0)`)
	if built, err := f.builder.BuildOne(ctx); built || err != nil {
		t.Fatalf("built without an owner request: %t %v", built, err)
	}
	f.exec(ownerRequest)

	f.build(nil)
	if built, err := f.builder.BuildOne(ctx); built || err != nil {
		t.Fatalf("a published request was built again: %t %v", built, err)
	}
	slot := f.slot(a)
	if slot.State != "ready" || slot.Generation == uuid.Nil {
		t.Fatalf("slot: %+v", slot)
	}
	prefix := archivePrefix(a, slot.Generation)
	keys := f.objects.keys("exit/stores/" + a.String() + "/")
	if len(keys) != slot.Files || len(keys) < len(bundleCodecs)+2 {
		t.Fatalf("published %d objects, slot records %d", len(keys), slot.Files)
	}
	if all := f.objects.keys(""); len(all) != len(keys) {
		t.Fatalf("objects outside the two tenant generations: %v", all)
	}
	dir := t.TempDir()
	var names []string
	for _, key := range keys {
		name, ok := strings.CutPrefix(key, prefix)
		if !ok || strings.Contains(name, "/") {
			t.Fatalf("object %q is outside the store's generation", key)
		}
		names = append(names, name)
		if err := os.WriteFile(filepath.Join(dir, name), f.objects.bodies[key], 0600); err != nil {
			t.Fatal(err)
		}
	}
	if got := f.receipts(a, slot.Generation); !slices.Equal(got, names) {
		t.Fatalf("receipts %v, objects %v", got, names)
	}
	if digest := sha256.Sum256(f.objects.bodies[prefix+"manifest.json"]); hex.EncodeToString(digest[:]) != hex.EncodeToString(slot.Manifest) {
		t.Fatal("slot does not carry the published manifest's digest")
	}
	// What the owner downloads is the offline bundle: it restores into an empty target.
	if size > 0 {
		if err := os.Remove(file); err != nil {
			t.Fatal(err)
		}
	}
	objects := filepath.Join(t.TempDir(), "objects")
	target := pgtest.PristinePool(t)
	if err := RestoreBundle(ctx, target, a, Bundle{dir, hex.EncodeToString(slot.Manifest)}, objects); err != nil {
		t.Fatalf("published archive does not restore: %v", err)
	}
	if size > 0 {
		got, err := os.ReadFile(filepath.Join(objects, "library", "0"))
		if err != nil || digest(got) != digest(raw) {
			t.Fatalf("library not restored: %v", err)
		}
	}
	var shown int
	if err := target.QueryRow(ctx, `SELECT shown FROM consent_daily`).Scan(&shown); err != nil || shown != 11 {
		t.Fatalf("restored shown=%d err=%v", shown, err)
	}
	if left, err := os.ReadDir(f.builder.PrivateRoot); err != nil || len(left) != 0 {
		t.Fatalf("local staging kept %d generations: %v", len(left), err)
	}
}

func TestArchiveReclaimsCrashSpoolWithoutTouchingActiveOrUnrelatedFiles(t *testing.T) {
	f, ctx := newArchiveFixture(t), t.Context()
	store := pgtest.Store(t, f.db)
	next := pgtest.Store(t, f.db)
	f.exec(ownerRequest)
	root := f.builder.PrivateRoot
	leftover := filepath.Join(root, ".jobs-exit-build", "incomplete-volume")
	if err := os.Mkdir(filepath.Dir(leftover), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(leftover, []byte("left after crash"), 0600); err != nil {
		t.Fatal(err)
	}
	unrelated := filepath.Join(root, "offline-copy")
	if err := os.WriteFile(unrelated, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	peer, sent := *f.builder, false
	f.objects.beforePut = func(string) error {
		if !sent {
			sent = true
			if _, err := os.Stat(filepath.Dir(leftover)); err != nil {
				t.Errorf("upload did not use the private spool: %v", err)
			}
			f.exec(ownerRequest)
			if built, err := peer.BuildOne(ctx); built || err != nil {
				t.Errorf("other worker entered the active spool: built=%t err=%v", built, err)
			}
			if _, err := os.Stat(filepath.Dir(leftover)); err != nil {
				t.Errorf("peer deleted the active private spool: %v", err)
			}
		}
		return nil
	}
	f.build(nil)
	if !sent || f.slot(store).State != "ready" {
		t.Fatal("archive did not publish")
	}
	f.exec(ownerRequest)
	if built, err := peer.BuildOne(ctx); !built || err != nil || f.slot(next).State != "ready" {
		t.Fatalf("peer could not publish after first worker released staging: built=%t err=%v", built, err)
	}
	if _, err := os.Stat(leftover); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("crashed build left personal data in staging: %v", err)
	}
	if got, err := os.ReadFile(unrelated); err != nil || string(got) != "keep" {
		t.Fatalf("cleanup touched unrelated content: %q %v", got, err)
	}
}

func TestArchiveKeepsItsStagingWhenConfiguredSymlinkMoves(t *testing.T) {
	f := newArchiveFixture(t)
	store := pgtest.Store(t, f.db)
	f.exec(ownerRequest)
	oldRoot, newRoot := f.builder.PrivateRoot, t.TempDir()
	link := filepath.Join(t.TempDir(), "staging")
	if err := os.Symlink(oldRoot, link); err != nil {
		t.Fatal(err)
	}
	f.builder.PrivateRoot = link
	newSpool := filepath.Join(newRoot, ".jobs-exit-build")
	if err := os.Mkdir(newSpool, 0700); err != nil {
		t.Fatal(err)
	}
	switched := false
	f.objects.beforePut = func(string) error {
		if !switched {
			switched = true
			if err := os.Remove(link); err != nil {
				return err
			}
			return os.Symlink(newRoot, link)
		}
		return nil
	}
	f.build(nil)
	if !switched || f.slot(store).State != "ready" {
		t.Fatal("archive did not finish from its original staging root")
	}
	if _, err := os.Stat(newSpool); err != nil {
		t.Fatalf("old worker removed new staging: %v", err)
	}
	if entries, err := os.ReadDir(oldRoot); err != nil || len(entries) != 0 {
		t.Fatalf("old root still has staged data: %v %v", entries, err)
	}
}

func TestExpiredArchiveLeaseIsRebuiltAndFenced(t *testing.T) {
	f, ctx := newArchiveFixture(t), t.Context()
	store := pgtest.Store(t, f.db)
	f.exec(ownerRequest)
	successor := &Archiver{DB: f.db, Objects: f.objects, Reviews: f.builder.Reviews, PrivateRoot: t.TempDir(), Logger: f.builder.Logger}
	var stale uuid.UUID
	puts := 0
	// The first builder stalls on its second object until after its lease; another worker takes over.
	f.objects.beforePut = func(string) error {
		if puts++; puts != 2 {
			return nil
		}
		stale = f.slot(store).Generation
		f.exec(`UPDATE commerce.exit_archives SET lease_until=now()-interval '1 second'`)
		if built, err := successor.BuildOne(ctx); built || err != nil {
			t.Fatalf("immediate takeover: %t %v", built, err)
		}
		f.checkRetry(30)
		f.exec("UPDATE commerce.exit_archives SET retry_at=now()")
		if built, err := successor.BuildOne(ctx); !built || err != nil {
			t.Errorf("takeover: %t %v", built, err)
		}
		return nil
	}
	f.build(ErrArchiveLease)
	f.objects.beforePut = nil
	slot := f.slot(store)
	if slot.State != "ready" || slot.Generation == stale || stale == uuid.Nil || slot.Attempts != 2 {
		t.Fatalf("slot after takeover: %+v (stale %s)", slot, stale)
	}
	current := f.objects.keys(archivePrefix(store, slot.Generation))
	if len(current) != slot.Files || len(f.objects.keys(archivePrefix(store, stale))) == 0 {
		t.Fatalf("current=%d files=%d", len(current), slot.Files)
	}
	// The stale generation may still have an upload in flight until its recorded deadline.
	f.cleanup()
	if len(f.objects.keys(archivePrefix(store, stale))) == 0 || len(f.receipts(store, stale)) == 0 {
		t.Fatal("stale objects were deleted before their upload deadline")
	}
	f.exec(`UPDATE commerce.exit_archive_objects SET gc_after=now()`)
	f.cleanup()
	if left := f.objects.keys(archivePrefix(store, stale)); len(left) != 0 || len(f.receipts(store, stale)) != 0 {
		t.Fatalf("stale generation kept %v", left)
	}
	if got := f.objects.keys(""); !slices.Equal(got, current) || len(f.receipts(store, slot.Generation)) != len(current) {
		t.Fatalf("cleanup touched the published generation: %v", got)
	}
}

func TestErasureWithdrawsGeneratedAndRestartsBuildingArchives(t *testing.T) {
	f, ctx := newArchiveFixture(t), t.Context()
	buildingFixture, neverFixture := newArchiveFixture(t), newArchiveFixture(t)
	generated, building, never := pgtest.Store(t, f.db), pgtest.Store(t, buildingFixture.db), pgtest.Store(t, neverFixture.db)
	generatedFixture := f
	erase := func(store uuid.UUID, beforeCommit func()) {
		t.Helper()
		err := pgx.BeginFunc(ctx, f.db, func(tx pgx.Tx) error {
			if err := RevokeArchives(ctx, tx, store); err != nil {
				return err
			}
			if beforeCommit != nil {
				beforeCommit()
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	f.exec(ownerRequest)
	f.build(nil)
	published := f.slot(generated)

	// Erasure commits while the builder of another store is still uploading its snapshot.
	f = buildingFixture
	f.exec(ownerRequest)
	var fenced uuid.UUID
	puts := 0
	f.objects.beforePut = func(string) error {
		if puts++; puts == 2 {
			fenced = f.slot(building).Generation
			erase(building, nil)
		}
		return nil
	}
	f.build(ErrArchiveLease)
	f.objects.beforePut = nil
	if slot := f.slot(building); slot.State != "requested" || slot.Generation != uuid.Nil || slot.Attempts != 0 || !slot.Due || fenced == uuid.Nil {
		t.Fatalf("erased build must restart without costing its budget: %+v", slot)
	}
	f.build(nil)
	rebuilt := f.slot(building)
	if rebuilt.State != "ready" || rebuilt.Generation == fenced {
		t.Fatalf("rebuilt: %+v", rebuilt)
	}

	f = generatedFixture
	erase(generated, nil)
	if slot := f.slot(generated); slot.State != "withdrawn" || slot.Reason != "erasure" || slot.Generation != uuid.Nil || slot.Manifest != nil || slot.Request != published.Request {
		t.Fatalf("generated archive after erasure: %+v", slot)
	}
	f.cleanup()
	if left := f.objects.keys("exit/stores/" + generated.String() + "/"); len(left) != 0 || len(f.receipts(generated, published.Generation)) != 0 {
		t.Fatalf("erased archive kept private objects: %v", left)
	}
	if len(buildingFixture.objects.keys(archivePrefix(building, rebuilt.Generation))) != rebuilt.Files || len(buildingFixture.objects.keys(archivePrefix(building, fenced))) == 0 {
		t.Fatal("cleanup must spare the current generation and wait out the fenced upload")
	}

	// A store with no archive: an owner request racing the erasure waits for its commit,
	// so no snapshot can begin from rows the erasure is about to remove.
	f = neverFixture
	erase(never, func() {
		err := pgx.BeginFunc(ctx, f.db, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout='200ms'`); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, ownerRequest)
			return err
		})
		var waited *pgconn.PgError
		if !errors.As(err, &waited) || waited.Code != "55P03" {
			t.Errorf("owner request did not wait for the erasure: %v", err)
		}
		if built, err := f.builder.BuildOne(ctx); built || err != nil {
			t.Errorf("uncommitted fence was built: %t %v", built, err)
		}
	})
	if slot := f.slot(never); slot.State != "withdrawn" || slot.Reason != "erasure" || slot.Owned {
		t.Fatalf("fence: %+v", slot)
	}
	f.exec(ownerRequest)
	if slot := f.slot(never); slot.State != "requested" || !slot.Owned {
		t.Fatalf("request after erasure: %+v", slot)
	}
}

func TestArchiveCleanupKeepsReceiptsUntilDeletionIsConfirmed(t *testing.T) {
	f, ctx := newArchiveFixture(t), t.Context()
	other := newArchiveFixture(t)
	other.objects = f.objects
	other.builder.Objects = f.objects
	expired, deleted := pgtest.Store(t, f.db), pgtest.Store(t, other.db)
	f.exec(ownerRequest)
	other.exec(ownerRequest)
	f.build(nil)
	other.build(nil)
	slot, gone := f.slot(expired), other.slot(deleted)
	f.exec(`UPDATE commerce.exit_archives SET expires_at=now()`)
	kept := archivePrefix(expired, slot.Generation) + "manifest.json"
	f.objects.refuseDelete = func(key string) bool { return key == kept }
	f.builder.Run(ctx)
	if after := f.slot(expired); after.State != "withdrawn" || after.Reason != "expired" || after.Generation != uuid.Nil {
		t.Fatalf("expired archive: %+v", after)
	}
	if left := f.objects.keys(archivePrefix(expired, slot.Generation)); !slices.Equal(left, []string{kept}) || !slices.Equal(f.receipts(expired, slot.Generation), []string{"manifest.json"}) {
		t.Fatalf("unconfirmed deletion lost its receipt: objects=%v receipts=%v", left, f.receipts(expired, slot.Generation))
	}
	if len(f.objects.keys(archivePrefix(deleted, gone.Generation))) != gone.Files {
		t.Fatal("cleanup removed another store's live archive")
	}
	f.objects.refuseDelete = nil
	// The failed batch stays claimed for two minutes; then it is retried.
	if more, err := f.builder.CleanupOne(ctx); more || err != nil {
		t.Fatalf("claimed garbage retried early: %t %v", more, err)
	}
	// Deleting the store drops its slot; the receipts remain to find its objects.
	f.exec(`DELETE FROM stores WHERE singleton`)
	f.exec(`UPDATE commerce.exit_archive_objects SET gc_after=now()`)
	f.cleanup()
	var receipts int
	if err := f.db.QueryRow(ctx, `SELECT count(*) FROM commerce.exit_archive_objects`).Scan(&receipts); err != nil || receipts != 0 || len(f.objects.keys(archivePrefix(expired, slot.Generation))) != 0 {
		t.Fatalf("receipts=%d objects=%v err=%v", receipts, f.objects.keys(""), err)
	}
}

func (f archiveFixture) checkRetry(seconds int) {
	f.t.Helper()
	var remaining float64
	err := f.db.QueryRow(f.t.Context(), "SELECT extract(epoch FROM retry_at-clock_timestamp())::float8 FROM commerce.exit_archives WHERE state='requested' AND generation IS NULL").Scan(&remaining)
	if err != nil || remaining < float64(seconds)-5 || remaining > float64(seconds) {
		f.t.Fatalf("remaining %v, want %d seconds: %v", remaining, seconds, err)
	}
}

func TestExpiredArchiveExhaustsBudget(t *testing.T) {
	f, ctx := newArchiveFixture(t), t.Context()
	store := pgtest.Store(t, f.db)
	f.exec(ownerRequest)
	first := f.slot(store).Request
	for i, delay := range []int{30, 60, 120, 240, 0} {
		var stale uuid.UUID
		var once sync.Once
		f.objects.beforePut = func(string) error {
			once.Do(func() {
				stale = f.slot(store).Generation
				f.exec("UPDATE commerce.exit_archives SET lease_until=now()-interval '1 second'")
			})
			return nil
		}
		f.build(ErrArchiveLease)
		if f.slot(store).State == "building" {
			t.Fatal("expired attempt left active after returning")
		}
		if built, err := f.builder.BuildOne(ctx); built || err != nil {
			t.Fatalf("reclaimed too soon: %v %v", built, err)
		}
		slot := f.slot(store)
		if slot.Attempts != i+1 || slot.Generation != uuid.Nil || len(f.receipts(store, stale)) == 0 {
			t.Fatalf("lost receipt or attempt: %+v", slot)
		}
		if delay > 0 {
			f.checkRetry(delay)
			f.exec("UPDATE commerce.exit_archives SET retry_at=now()")
		} else if slot.State != "withdrawn" || slot.Reason != "failed" {
			t.Fatalf("exhausted: %+v", slot)
		}
	}
	f.objects.beforePut = nil
	f.exec(ownerRequest)
	f.build(nil)
	if s := f.slot(store); s.State != "ready" || s.Attempts != 1 || s.Request == first {
		t.Fatalf("fresh request: %+v", s)
	}
	// No worker was alive to release this lease. Handle old over-budget rows too.
	for _, n := range []int{5, 6} {
		f.exec(ownerRequest)
		f.exec("UPDATE commerce.exit_archives SET state='building',generation=gen_random_uuid(),lease_until=now(),attempts=$1", n)
		f.builder.Run(ctx)
		if s := f.slot(store); s.State != "withdrawn" || s.Reason != "failed" || s.Attempts != n {
			t.Fatalf("dead builder: %+v", s)
		}
	}
}

func TestFailedArchiveBuildsBackOffThenEndTheRequest(t *testing.T) {
	f, ctx := newArchiveFixture(t), t.Context()
	store := pgtest.Store(t, f.db)
	f.exec(ownerRequest)
	unavailable := errors.New("bucket unavailable")
	f.objects.beforePut = func(string) error { return unavailable }
	f.build(unavailable)
	f.checkRetry(30)
	if slot := f.slot(store); slot.State != "requested" || slot.Attempts != 1 || slot.Due || slot.Generation != uuid.Nil {
		t.Fatalf("failed attempt must back off: %+v", slot)
	}
	if built, err := f.builder.BuildOne(ctx); built || err != nil {
		t.Fatalf("retried before its backoff: %t %v", built, err)
	}
	// Shutdown mid-upload is not the store's failure.
	f.exec(`UPDATE commerce.exit_archives SET retry_at=now()`)
	stopping, stop := context.WithCancel(ctx)
	f.objects.beforePut = func(string) error { stop(); return stopping.Err() }
	if built, err := f.builder.BuildOne(stopping); !built || !errors.Is(err, context.Canceled) {
		t.Fatalf("interrupted build: %t %v", built, err)
	}
	if slot := f.slot(store); slot.State != "requested" || slot.Attempts != 1 || !slot.Due {
		t.Fatalf("interrupted attempt must be refunded and due: %+v", slot)
	}
	f.objects.beforePut = func(string) error { return unavailable }
	f.exec(`UPDATE commerce.exit_archives SET attempts=4`)
	f.build(unavailable)
	if slot := f.slot(store); slot.State != "withdrawn" || slot.Reason != "failed" || slot.Generation != uuid.Nil {
		t.Fatalf("spent budget must end the request visibly: %+v", slot)
	}
	if built, err := f.builder.BuildOne(ctx); built || err != nil {
		t.Fatalf("ended request was claimed: %t %v", built, err)
	}
}

// s6-real-edge F3: a staging directory that does not exist yet (the default one, or a volume created before
// it was configured) is created, instead of failing every run with "no such file or directory".
func TestArchiveCreatesAMissingStagingDirectory(t *testing.T) {
	f := newArchiveFixture(t)
	store := pgtest.Store(t, f.db)
	f.builder.PrivateRoot = filepath.Join(t.TempDir(), "exit-staging")
	f.exec(ownerRequest)
	f.build(nil)
	if f.slot(store).State != "ready" {
		t.Fatal("archive did not publish")
	}
	if info, err := os.Stat(f.builder.PrivateRoot); err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 {
		t.Fatalf("staging directory: %v %v", info, err)
	}
}

func TestArchiveRetryKeepsFormat(t *testing.T) {
	f := newArchiveFixture(t)
	store := pgtest.Store(t, f.db)
	f.exec(ownerRequest)
	f.builder.Indexed = true
	f.objects.beforePut = func(string) error { return io.ErrUnexpectedEOF }
	f.build(io.ErrUnexpectedEOF)
	f.objects.beforePut = nil
	f.builder.Indexed = false
	f.exec("UPDATE commerce.exit_archives SET retry_at=now()")
	f.build(nil)
	slot := f.slot(store)
	if !bytes.Contains(f.objects.bodies[archivePrefix(store, slot.Generation)+"manifest.json"], []byte(`"format_version":3`)) {
		t.Fatal("retry silently changed format")
	}
}

type delayedLibrary struct {
	mu           sync.Mutex
	active, peak int
}

func (b *delayedLibrary) Put(context.Context, string, []byte, string) error {
	return errors.New("unexpected write")
}
func (b *delayedLibrary) Open(ctx context.Context, key string) (io.ReadCloser, int64, error) {
	b.mu.Lock()
	b.active++
	b.peak = max(b.peak, b.active)
	b.mu.Unlock()
	defer func() { b.mu.Lock(); b.active--; b.mu.Unlock() }()
	select {
	case <-ctx.Done():
		return nil, 0, ctx.Err()
	case <-time.After(20 * time.Millisecond):
	}
	return io.NopCloser(strings.NewReader("data")), 4, nil
}

func TestArchiveBoundsRemoteReads(t *testing.T) {
	b := new(delayedLibrary)
	dir := t.TempDir()
	m := bundleManifest{Store: uuid.New()}
	sum := digest([]byte("data"))
	for i := range 16 {
		m.Media = append(m.Media, MediaFile{Key: fmt.Sprintf("media/%s/%s/%03d.jpg", m.Store, sum, i), Size: 4, SHA256: sum, MIME: "image/jpeg"})
	}
	lib := Library{remote: b}
	if err := lib.stage(t.Context(), m, dir); err != nil {
		t.Fatal(err)
	}
	if b.peak != 4 || b.active != 0 {
		t.Fatalf("peak=%d active=%d", b.peak, b.active)
	}
	for i := range m.Media {
		buf, err := os.ReadFile(filepath.Join(dir, libraryPartName(i, 0)))
		if err != nil || string(buf) != "data" {
			t.Fatalf("volume %d: %v", i, err)
		}
	}
}
