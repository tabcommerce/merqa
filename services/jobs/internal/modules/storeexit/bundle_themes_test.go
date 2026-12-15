package storeexit

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/eventbus"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/pgtest/roletest"
	"tabcommerce.io/platform/riverqueue"
)

func TestSavedThemesExitBundleRoundTripIsTenantScoped(t *testing.T) {
	t.Run("legacy", func(t *testing.T) { testSavedThemesRoundTrip(t, false) })
	t.Run("primary", func(t *testing.T) { testSavedThemesRoundTrip(t, true) })
}

func TestSavedThemeArchiveOverlapsPrivateReadsWithoutReordering(t *testing.T) {
	s := &stagedThemes{dir: t.TempDir(), store: uuid.New(), primary: true, bodies: map[string]exitThemeBody{}}
	for _, section := range themeSections {
		if err := os.WriteFile(s.metadata(section), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	blobs := make(map[string]string)
	for _, value := range []string{"two", "one"} {
		ref := assetstore.NewThemeObjectRef(assetstore.ThemeFile, []byte(value))
		ref.Generation = uuid.New()
		s.bodies[ref.SHA256()] = exitThemeBody{ref: ref}
		blobs[ref.Key()] = value
	}
	hashes := s.hashes()
	secondStarted := make(chan struct{})
	remote := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		value, ok := blobs[strings.TrimPrefix(r.URL.Path, "/theme-bodies/")]
		if !ok || r.Method != http.MethodGet {
			http.NotFound(w, r)
			return
		}
		if digest([]byte(value)) == hashes[1] {
			close(secondStarted)
		} else {
			select {
			case <-secondStarted:
			case <-r.Context().Done():
				return
			}
		}
		io.WriteString(w, value)
	}))
	defer remote.Close()
	source := ThemeSource{Objects: assetstore.NewR2ThemeObjects(assetstore.R2{
		Bucket: "theme-bodies", Endpoint: remote.URL, AccessKeyID: "fixture", SecretAccessKey: "fixture", HTTP: remote.Client(),
	})}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	var dest bytes.Buffer
	if err := writeExitThemeZIP(ctx, s, source, &dest); err != nil {
		t.Fatalf("archive could not overlap private generation reads: %v", err)
	}
	z, err := zip.NewReader(bytes.NewReader(dest.Bytes()), int64(dest.Len()))
	if err != nil {
		t.Fatal(err)
	}
	if len(z.File) != 1+len(themeSections)+len(hashes) {
		t.Fatalf("unexpected ZIP member count %d", len(z.File))
	}
	for i, f := range z.File[1+len(themeSections):] {
		if f.Name != "bodies/"+hashes[i] {
			t.Fatalf("ZIP body %d is %q", i, f.Name)
		}
	}
}

func testSavedThemesRoundTrip(t *testing.T, primary bool) {
	ctx := t.Context()
	f := newArchiveFixture(t)
	a, b := pgtest.Store(t, f.db), uuid.New()
	aTheme, bTheme, old, current, peer := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	assets := assetstore.Dir{Root: t.TempDir(), Private: true}
	objectRoot := t.TempDir()
	source := ThemeSource{LegacyAssets: assets.Root, Objects: assetstore.NewDirectoryThemeObjects(objectRoot)}
	oldAsset := []byte("/* A historical asset */")
	oldDocument, currentDocument, foreignDocument := []byte("A-old"), []byte("A-current"), []byte("B-private")
	asset := assetstore.NewThemeObjectRef(assetstore.ThemeFile, oldAsset)
	if err := assets.Put(asset.Hash, oldAsset); err != nil {
		t.Fatal(err)
	}
	f.exec(`INSERT INTO themes(id,name,role,version) VALUES ($1, 'Library A', 'main', 2)`, aTheme)
	for _, body := range [][]byte{oldDocument, currentDocument, foreignDocument} {
		f.exec(`INSERT INTO theme_blobs(sha256,body) VALUES (sha256($1::bytea),$1)`, body)
	}
	// Primary must use exact private generations, not legacy bytes or official package objects.
	refs := make(map[string]assetstore.ThemeObjectRef)
	if primary {
		for _, data := range [][]byte{oldAsset, oldDocument, currentDocument, foreignDocument} {
			ref := assetstore.NewThemeObjectRef(assetstore.ThemeFile, data)
			ref.Generation = uuid.New()
			if err := source.Objects.Put(ctx, ref, data); err != nil {
				t.Fatal(err)
			}
			refs[ref.SHA256()] = ref
			f.exec(`INSERT INTO theme_content_objects(id,kind,sha256,size,verified,protected_until) VALUES ($1,'objects',$2,$3,true,'2000-01-01')`, ref.Generation, ref.Hash[:], ref.Size)
		}
		f.exec(`UPDATE theme_storage_control SET phase='primary'`)
	}
	entryID, releaseID, packageID := uuid.New(), uuid.New(), uuid.New()
	f.exec(`INSERT INTO theme_catalog_entries(id,handle,name) VALUES ($1,'exit-fixture','Fixture')`, entryID)
	f.exec(`INSERT INTO theme_content_objects(id,kind,sha256,size,verified,protected_until) VALUES ($1,'packages',sha256('not copied'),10,true,'2000-01-01')`, packageID)
	f.exec(`INSERT INTO theme_catalog_releases(id,entry_id,sequence,version,manifest_digest,package_object_id,request_hash)
		VALUES ($1,$2,1,'1.0',sha256('manifest'),$3,sha256('request'))`, releaseID, entryID, packageID)
	f.exec(`UPDATE themes SET catalog_entry_id=$1,catalog_release_id=$2`, entryID, releaseID)
	seed := func(store, theme, revision, predecessor uuid.UUID, version int, body []byte, withAsset bool) {
		t.Helper()
		tx, err := f.db.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		if _, err = tx.Exec(ctx, `INSERT INTO theme_revisions(id,theme_id,theme_version,predecessor_id,source,digest,catalog_entry_id,catalog_release_id) SELECT $1, $2, $3, NULLIF($4::uuid,'00000000-0000-0000-0000-000000000000'), 'save', sha256(CASE WHEN $6 THEN convert_to('assets/Aux.css','UTF8') || decode('00','hex') || sha256($7::bytea) ELSE ''::bytea END ||
			convert_to('layout/theme.liquid','UTF8') || decode('00','hex') || sha256($5::bytea)), catalog_entry_id, catalog_release_id
			FROM themes WHERE id=$2`, revision, theme, version, predecessor, body, withAsset, oldAsset); err != nil {
			t.Fatal(err)
		}
		if _, err = tx.Exec(ctx, `INSERT INTO theme_revision_files(revision_id,path,sha256,size) SELECT $1::uuid, 'layout/theme.liquid', sha256($2::bytea), octet_length($2::bytea)
			UNION ALL SELECT $1::uuid, 'assets/Aux.css', sha256($3::bytea), octet_length($3::bytea) WHERE $4`, revision, body, oldAsset, withAsset); err != nil {
			t.Fatal(err)
		}
		if err = tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	}
	seed(a, aTheme, old, uuid.Nil, 1, oldDocument, true)
	seed(a, aTheme, current, old, 2, currentDocument, false)

	foreignRelease := uuid.New()
	const insertInert = `INSERT INTO theme_exit_provenance(kind,subject_id,catalog_entry_id,catalog_release_id) VALUES ('revisions', $1, $2, $3)`

	if _, err := f.db.Exec(ctx, insertInert, peer, uuid.New(), foreignRelease); err == nil {
		t.Fatal("inert provenance accepted another store's revision as its parent")
	}
	f.exec(`INSERT INTO theme_files(theme_id,path,sha256,size) SELECT r.theme_id, f.path, f.sha256, f.size FROM theme_revisions r JOIN theme_revision_files f ON f.revision_id=r.id WHERE r.id IN ($1,$2)`, current, peer)
	prunedTheme, prunedRevision := uuid.New(), uuid.New()
	f.exec(`INSERT INTO theme_origins(theme_id,source_theme_id,source_revision_id) VALUES ($1, $2, $3)`, aTheme, prunedTheme, prunedRevision)
	f.exec(`INSERT INTO theme_publication_pins(slot,revision_id) VALUES ('current', $1), ('previous', $2)`, current, old)
	f.exec(`INSERT INTO theme_schedules(id,theme_id,revision_id,theme_version,request,request_hash,requires_custom_data,run_at) VALUES (gen_random_uuid(), $1, $2, 2, '{}', sha256('pending'), false, now()-interval '1 hour')`, aTheme, current)
	initDeliveryTables := func(db *pgxpool.Pool) {
		t.Helper()
		if err := riverqueue.Migrate(ctx, db, slog.New(slog.DiscardHandler)); err != nil {
			t.Fatal(err)
		}
		if err := eventbus.Initialize(ctx, db, eventbus.Topic); err != nil {
			t.Fatal(err)
		}
	}
	initDeliveryTables(f.db)
	worker := roletest.Committed(t, f.db, "../../../../../db/roles/jobs.sql", "theme_exit_")
	bundle, err := WriteBundle(ctx, worker, a, t.TempDir(), f.builder.Reviews, source)
	if err != nil {
		t.Fatal(err)
	}
	if primary {
		var held int
		err := f.db.QueryRow(ctx, `SELECT count(*) FROM theme_content_objects WHERE protected_until>clock_timestamp()`).Scan(&held)
		if err != nil || held != 3 || source.Objects.StorageReads() != 3 {
			t.Fatalf("expected exactly A's three generations to be pinned and read: held=%d reads=%d (%v)", held, source.Objects.StorageReads(), err)
		}
	}
	raw, err := os.ReadFile(filepath.Join(bundle.Directory, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest bundleManifest
	if err = json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	var packed []byte
	for _, member := range manifest.Members {
		if member.Name != "saved-themes.zip" {
			continue
		}
		for _, part := range member.Parts {
			data, err := os.ReadFile(filepath.Join(bundle.Directory, part.Name))
			if err != nil {
				t.Fatal(err)
			}
			packed = append(packed, data...)
		}
	}
	if len(packed) == 0 {
		t.Fatal("exit bundle lacks saved-themes.zip")
	}
	archive, err := zip.NewReader(bytes.NewReader(packed), int64(len(packed)))
	if err != nil {
		t.Fatal(err)
	}
	wantBodies := map[string][]byte{"bodies/" + digest(oldDocument): oldDocument, "bodies/" + digest(currentDocument): currentDocument, "bodies/" + digest(oldAsset): oldAsset}
	var lineage []byte
	for _, f := range archive.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(r)
		r.Close()
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(data, foreignDocument) || bytes.Contains(data, []byte(bTheme.String())) || bytes.Contains(data, []byte(digest(foreignDocument))) || f.Name == "bodies/"+digest(foreignDocument) {
			t.Fatal("foreign theme data in A's archive")
		}
		if body, ok := wantBodies[f.Name]; ok {
			if !bytes.Equal(body, data) {
				t.Fatalf("wrong archived bytes for %s", f.Name)
			}
			delete(wantBodies, f.Name)
		}
		if f.Name == "provenance.ndjson" {
			lineage = data
		}
	}
	if len(wantBodies) != 0 {
		t.Fatal("saved or historical body missing")
	}
	if bytes.Count(lineage, []byte(releaseID.String())) != 3 || bytes.Contains(lineage, []byte(packageID.String())) || bytes.Contains(lineage, []byte(foreignRelease.String())) {
		t.Fatal("saved library and revisions must carry only their own release provenance, not package addresses")
	}
	target := pgtest.PristinePool(t)
	initDeliveryTables(target)
	if primary {
		if _, err := target.Exec(ctx, `UPDATE theme_storage_control SET phase='primary'`); err != nil {
			t.Fatal(err)
		}
	}
	objects := filepath.Join(t.TempDir(), "unused")
	if err := RestoreBundle(ctx, target, b, bundle, objects); err == nil {
		t.Fatal("accepted another store's receipt")
	}
	if err := RestoreBundle(ctx, target, a, bundle, objects); err != nil {
		t.Fatal(err)
	}
	var currentHash []byte
	currentRef := assetstore.NewThemeObjectRef(assetstore.ThemeFile, currentDocument)
	if err := target.QueryRow(ctx, `SELECT sha256 FROM theme_files WHERE theme_id=$1 AND path='layout/theme.liquid'`, aTheme).Scan(&currentHash); err != nil || !bytes.Equal(currentRef.Hash[:], currentHash) {
		t.Fatalf("current manifest wasn't restored: %x (%v)", currentHash, err)
	}
	var restoredOrigin, restoredOriginRevision, restoredCurrent, restoredPrevious uuid.UUID
	if err := target.QueryRow(ctx, `SELECT o.source_theme_id,o.source_revision_id,c.revision_id,p.revision_id FROM theme_origins o
		JOIN theme_publication_pins c ON c.slot='current'
		JOIN theme_publication_pins p ON p.slot='previous'
		WHERE o.theme_id=$1`, aTheme).Scan(&restoredOrigin, &restoredOriginRevision, &restoredCurrent, &restoredPrevious); err != nil ||
		restoredOrigin != prunedTheme || restoredOriginRevision != prunedRevision || restoredCurrent != current || restoredPrevious != old {
		t.Fatalf("copy origin or publication slots weren't restored: %v", err)
	}
	for _, want := range []struct {
		owner uuid.UUID
		path  string
		body  []byte
	}{{current, "layout/theme.liquid", currentDocument}, {old, "layout/theme.liquid", oldDocument}, {old, "assets/Aux.css", oldAsset}} {
		var hash []byte
		var size int64
		ref := assetstore.NewThemeObjectRef(assetstore.ThemeFile, want.body)
		if err := target.QueryRow(ctx, `SELECT sha256,size FROM theme_revision_files WHERE revision_id=$1 AND path=$2`, want.owner, want.path).Scan(&hash, &size); err != nil || size != ref.Size || !bytes.Equal(hash, ref.Hash[:]) {
			t.Fatalf("restored manifest omitted %s: %v", want.path, err)
		}
		var body []byte
		var err error
		storage := offlineThemeSource(objects)
		if primary {
			if err = target.QueryRow(ctx, `SELECT id FROM theme_content_objects WHERE sha256=$1 AND verified AND NOT retiring`, hash).Scan(&ref.Generation); err == nil {
				if refs[ref.SHA256()].Generation == ref.Generation {
					t.Fatal("restore copied a source storage generation")
				}
				body, err = storage.Objects.Read(ctx, ref)
			}
		} else if want.path == "assets/Aux.css" {
			body, err = os.ReadFile(filepath.Join(storage.LegacyAssets, digest(want.body)))
		} else {
			err = target.QueryRow(ctx, `SELECT body FROM theme_blobs WHERE sha256=$1`, hash).Scan(&body)
		}
		if err != nil || !bytes.Equal(body, want.body) {
			t.Fatalf("restored body for %s: %q (%v)", want.path, body, err)
		}
	}
	var safe bool
	if err := target.QueryRow(ctx, `SELECT
		NOT EXISTS(SELECT 1 FROM theme_schedules) AND NOT EXISTS(SELECT 1 FROM theme_snapshots)
		AND NOT EXISTS(SELECT 1 FROM domains) AND NOT EXISTS(SELECT 1 FROM regional_assignments)
		AND NOT EXISTS(SELECT 1 FROM edge_cache_state WHERE generation<>purged_generation)
		AND NOT EXISTS(SELECT 1 FROM river_job) AND NOT EXISTS(SELECT 1 FROM watermill_platform_events)
		AND NOT EXISTS(SELECT 1 FROM theme_catalog_releases)
		AND NOT EXISTS(SELECT 1 FROM themes WHERE catalog_release_id IS NOT NULL)
		AND NOT EXISTS(SELECT 1 FROM theme_revisions WHERE catalog_release_id IS NOT NULL)`).Scan(&safe); err != nil || !safe {
		t.Fatalf("restore created foreign data or delivery work: %v", err)
	}
	if again, err := ReexportRestoredBundle(ctx, target, a, t.TempDir(), bundle, objects); err != nil || again.ManifestSHA256 != bundle.ManifestSHA256 {
		t.Fatalf("restored theme did not reproduce the receipt: %v", err)
	}
	t.Run("normal archive retains inert provenance", func(t *testing.T) {
		storage := offlineThemeSource(objects)
		worker := roletest.Committed(t, target, "../../../../../db/roles/jobs.sql", "theme_rearchive_")
		fresh, err := WriteBundle(t.Context(), worker, a, t.TempDir(), f.builder.Reviews,
			ThemeSource{LegacyAssets: storage.LegacyAssets, Objects: storage.Objects})
		if err != nil {
			t.Fatal(err)
		}
		file, err := os.OpenRoot(fresh.Directory)
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		m, err := readManifest(file, a, fresh.ManifestSHA256)
		if err != nil {
			t.Fatal(err)
		}
		if m.Members[len(bundleCodecs)].SHA256 != manifest.Members[len(bundleCodecs)].SHA256 {
			t.Fatal("ordinary Jobs export lost restored release provenance")
		}
	})
	if primary {
		ref := refs[digest(oldAsset)]
		if _, err := source.Objects.Read(ctx, ref); err != nil { // Warm the shared runtime cache before corrupting the exact generation.
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(objectRoot, "objects", ref.Generation.String(), ref.SHA256()), bytes.Repeat([]byte{'!'}, len(oldAsset)), 0600); err != nil {
			t.Fatal(err)
		}
	} else if err := os.Remove(filepath.Join(assets.Root, digest(oldAsset))); err != nil {
		t.Fatal(err)
	}
	if dropped, err := WriteBundle(ctx, worker, a, t.TempDir(), f.builder.Reviews, source); err == nil || dropped != (Bundle{}) {
		t.Fatal("missing/corrupt source bytes produced an archive receipt")
	}
}

func TestSavedThemeManifestUsesSavedPathsAndVersions(t *testing.T) {
	id := uuid.MustParse("00000000-0000-0000-0000-000000000001")
	rev := uuid.MustParse("00000000-0000-0000-0000-000000000002")
	for _, tc := range []struct {
		name            string
		paths           []string
		future, invalid bool
	}{
		{name: "editor names need not be portable CLI paths", paths: []string{"snippets/Aux.liquid", "snippets/Card.liquid", "snippets/card.liquid"}},
		{name: "traversal is not a saved path", paths: []string{"snippets/../layout/theme.liquid"}, invalid: true},
		{name: "future revision is not history", paths: []string{"layout/theme.liquid"}, future: true, invalid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &stagedThemes{dir: t.TempDir()}
			put := func(section string, rows ...any) {
				t.Helper()
				var b bytes.Buffer
				for _, row := range rows {
					if err := json.NewEncoder(&b).Encode(row); err != nil {
						t.Fatal(err)
					}
				}
				if err := os.WriteFile(s.metadata(section), b.Bytes(), 0600); err != nil {
					t.Fatal(err)
				}
			}
			put("library", map[string]any{"id": id, "version": 1, "role": "unpublished"})
			files := func(parent uuid.UUID) []any {
				var list []any
				for _, path := range tc.paths {
					list = append(list, map[string]any{"parent": parent, "path": path, "size": 0, "sha256": digest(nil)})
				}
				return list
			}
			checksum := sha256.New()
			empty := sha256.Sum256(nil)
			for _, path := range tc.paths {
				io.WriteString(checksum, path+"\x00")
				checksum.Write(empty[:])
			}
			history := []any{map[string]any{"id": rev, "theme_id": id, "version": 1, "digest": hex.EncodeToString(checksum.Sum(nil))}}
			if tc.future {
				history = append(history, map[string]any{"id": uuid.MustParse("00000000-0000-0000-0000-000000000003"), "theme_id": id, "version": 2, "digest": digest(nil)})
			}
			put("revisions", history...)
			put("current-files", files(id)...)
			put("revision-files", files(rev)...)
			put("origins")
			put("publication-slots")
			put("provenance")
			if err := s.validate(t.Context()); (err != nil) != tc.invalid {
				t.Fatalf("manifest rejected=%v, want %v (%v)", err != nil, tc.invalid, err)
			}
		})
	}
}

func TestSavedThemeZIPRejectsUncountedDirectoryBytesAndEntries(t *testing.T) {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for _, name := range []string{"store.json", "library.ndjson"} {
		if _, err := z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store}); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		alter func([]byte)
	}{
		{name: "central bytes beyond declared range", alter: func(e []byte) { binary.LittleEndian.PutUint32(e[12:16], binary.LittleEndian.Uint32(e[12:16])-1) }},
		{name: "central records exceed claimed count", alter: func(e []byte) {
			// archive/zip does not check a regular EOCD's per-disk count.
			binary.LittleEndian.PutUint16(e[8:10], 1)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := bytes.Clone(b.Bytes())
			tc.alter(data[len(data)-22:])
			name := filepath.Join(t.TempDir(), savedThemesName)
			if err := os.WriteFile(name, data, 0600); err != nil {
				t.Fatal(err)
			}
			if archive, err := openExitThemeZIP(name); err == nil {
				archive.Close()
				t.Fatal("accepted misreported theme ZIP directory")
			}
		})
	}
	t.Run("ZIP64 wrapped count conceals actual records", func(t *testing.T) {
		name := filepath.Join(t.TempDir(), savedThemesName)
		f, err := os.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		writer := zip.NewWriter(f)
		for range (1 << 16) + 2 {
			if _, err := writer.CreateHeader(&zip.FileHeader{Name: "store.json", Method: zip.Store}); err != nil {
				t.Fatal(err)
			}
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		archive, err := openExitThemeZIP(name)
		if err != nil {
			t.Fatalf("valid ZIP64 envelope was rejected: %v", err)
		}
		archive.Close()
		end, err := f.Seek(0, io.SeekEnd)
		if err != nil {
			t.Fatal(err)
		}
		// A non-sentinel legacy size must agree with the ZIP64 directory.
		var size [4]byte
		if _, err := f.ReadAt(size[:], end-22+12); err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteAt([]byte{1, 0, 0, 0}, end-22+12); err != nil {
			t.Fatal(err)
		}
		if archive, err := openExitThemeZIP(name); err == nil {
			archive.Close()
			t.Fatal("accepted conflicting directory sizes")
		}
		if _, err := f.WriteAt(size[:], end-22+12); err != nil {
			t.Fatal(err)
		}
		var counts [16]byte
		binary.LittleEndian.PutUint64(counts[:8], 2)
		binary.LittleEndian.PutUint64(counts[8:], 2)
		if _, err := f.WriteAt(counts[:], end-(56+20+22)+24); err != nil {
			t.Fatal(err)
		}
		if archive, err := openExitThemeZIP(name); err == nil {
			archive.Close()
			t.Fatal("accepted ZIP64 directory despite uncounted entries")
		}
	})
}

func TestRejectsPreviousExitFormat(t *testing.T) {
	f := newArchiveFixture(t)
	id := pgtest.Store(t, f.db)
	b, err := WriteBundle(t.Context(), f.db, id, t.TempDir(), f.builder.Reviews)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(b.Directory, "manifest.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	raw = bytes.Replace(raw, []byte(bundleFormat), []byte("merqa/p5-offline/v13"), 1)
	if err = os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	b.ManifestSHA256 = digest(raw)
	if err := RestoreBundle(t.Context(), pgtest.PristinePool(t), id, b, filepath.Join(t.TempDir(), "objects")); !errors.Is(err, ErrInvalidBundle) {
		t.Fatalf("old format: %v", err)
	}
}
