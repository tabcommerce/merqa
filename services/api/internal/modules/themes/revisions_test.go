package themes

import (
	"bytes"
	"context"
	"errors"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/starter"
	"testing"
)

// Every successful content write must have a complete immutable snapshot;
// legacy editor no-op saves must not invent a new version.
func TestThemeRevisionLifecycle(t *testing.T) {
	s, pool := newService(t)
	ctx := context.Background()
	store := pgtest.Store(t, pool)
	th, err := s.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	var revision uuid.UUID
	var digest []byte
	var count int
	if err = pool.QueryRow(ctx, `SELECT id,digest FROM theme_revisions WHERE theme_id=$1 AND theme_version=1`, th.ID).Scan(&revision, &digest); err != nil {
		t.Fatalf("installed theme has no revision: %v", err)
	}
	original, err := starter.Files()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(digest, starter.Digest(original)) {
		t.Fatal("revision digest differs from canonical complete manifest")
	}
	if err = pool.QueryRow(ctx, `SELECT count(*) FROM theme_revision_files WHERE revision_id=$1`, revision).Scan(&count); err != nil || count != len(original) {
		t.Fatalf("incomplete revision: %d %v", count, err)
	}
	d := doc(t, s, store, th.ID, "templates/index.json")
	same, _, err := s.Save(ctx, store, th.ID, []Change{{Path: d.Path, Content: d.Content, ExpectedSHA256: d.SHA256}})
	if err != nil || same.Version != th.Version {
		t.Fatalf("no-op created a content version: %d %v", same.Version, err)
	}
	edit(t, s, store, th.ID, d.Path, merchantIndex)
	if err = pool.QueryRow(ctx, `SELECT count(*) FROM theme_revisions WHERE theme_id=$1`, th.ID).Scan(&count); err != nil || count != 2 {
		t.Fatalf("save history: %d %v", count, err)
	}
	var old []byte
	if err = pool.QueryRow(ctx, `SELECT b.body FROM theme_revision_files f JOIN theme_blobs b ON b.sha256=f.sha256 WHERE revision_id=$1 AND path=$2`, revision, d.Path).Scan(&old); err != nil || !bytes.Equal(old, d.Content) {
		t.Fatalf("old revision changed: %v", err)
	}
	if _, err = pool.Exec(ctx, `UPDATE theme_revisions SET source='save' WHERE id=$1`, revision); err == nil {
		t.Fatal("revision metadata is mutable")
	}
	if _, err = pool.Exec(ctx, `UPDATE theme_revision_files SET size=size+1 WHERE revision_id=$1`, revision); err == nil {
		t.Fatal("revision manifest is mutable")
	}
	other := pgtest.IsolatedPool(t)
	if _, err = other.Exec(ctx, `INSERT INTO theme_revision_files(revision_id,path,sha256,size) VALUES($1,'snippets/foreign.liquid',$2,1)`, revision, make([]byte, 32)); err == nil {
		t.Fatal("foreign store attached a file")
	}
}

func TestAllThemeWritersRecordRevisions(t *testing.T) {
	s, pool := newService(t)
	newer := serviceWith(t, pool, newerStarter(t, pool, "9.0.0", nil))
	store := pgtest.Store(t, pool)
	actor := uuid.New()
	ctx := WithActor(context.Background(), actor)
	th, err := s.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	check := func(id uuid.UUID, source string) {
		t.Helper()
		var got string
		var user uuid.UUID
		var count int
		var version int64
		if e := pool.QueryRow(ctx, `SELECT r.source,r.actor_id,r.theme_version,(SELECT count(*) FROM theme_revision_files f WHERE f.revision_id=r.id) FROM theme_revisions r WHERE theme_id=$1 ORDER BY theme_version DESC LIMIT 1`, id).Scan(&got, &user, &version, &count); e != nil {
			t.Fatal(e)
		}
		theme, files, e := s.Get(ctx, store, id)
		if e != nil || got != source || user != actor || count != len(files) || version != theme.Version {
			t.Fatalf("writer snapshot %s actor %s files %d version %d: %v", got, user, count, version, e)
		}
	}
	check(th.ID, "install")
	copied, err := s.Copy(ctx, store, th.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	check(copied.ID, "copy")
	content, err := s.Content(ctx, store, copied.ID, "fr_FR")
	if err != nil {
		t.Fatal(err)
	}
	var heading ContentField
	for _, f := range content.Fields {
		if f.File == "templates/product.json" && f.Setting == "heading" && f.Block == "header_heading" {
			heading = f
		}
	}
	translated := "Bonjour"
	if _, err = s.SaveContent(ctx, store, copied.ID, "fr_FR", content.Version, []ContentValue{{SourceDigest: heading.SourceDigest, File: heading.File, Section: heading.Section, Block: heading.Block, Setting: heading.Setting, Value: &translated}}); err != nil {
		t.Fatal(err)
	}
	check(copied.ID, "translation")
	d := doc(t, s, store, copied.ID, "templates/index.json")
	if _, _, err = s.Save(ctx, store, copied.ID, []Change{{Path: d.Path, Content: []byte(merchantIndex), ExpectedSHA256: d.SHA256}}); err != nil {
		t.Fatal(err)
	}
	check(copied.ID, "save")
	updated, err := newer.Update(ctx, store, copied.ID)
	if err != nil {
		t.Fatal(err)
	}
	check(updated.Theme.ID, "update")
	if _, err = s.Rename(ctx, store, copied.ID, "Metadata only"); err != nil {
		t.Fatal(err)
	}
	check(copied.ID, "save")
}

func TestThemeRevisionRestoreCreatesUnpublishedCopy(t *testing.T) {
	s, pool := newService(t)
	ctx := context.Background()
	store := pgtest.Store(t, pool)
	th, err := s.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	var revision uuid.UUID
	if err = pool.QueryRow(ctx, `SELECT id FROM theme_revisions WHERE theme_id=$1`, th.ID).Scan(&revision); err != nil {
		t.Fatal(err)
	}
	before := doc(t, s, store, th.ID, "templates/index.json")
	edit(t, s, store, th.ID, before.Path, merchantIndex)
	restored, err := s.Restore(ctx, store, revision, "Recovered")
	if err != nil {
		t.Fatal(err)
	}
	if restored.Role != "unpublished" || restored.ID == th.ID || restored.Name != "Recovered" {
		t.Fatalf("restore overwrote main: %+v", restored)
	}
	if string(doc(t, s, store, restored.ID, before.Path).Content) != string(before.Content) {
		t.Fatal("restored current content instead of historical content")
	}
	if body(t, s, store, th.ID, before.Path) != merchantIndex {
		t.Fatal("restore modified source")
	}
	peer, other := peerService(t, s)
	if _, err = peer.Restore(ctx, other, revision, ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-tenant restore: %v", err)
	}
	var source string
	if err = pool.QueryRow(ctx, `SELECT source FROM theme_revisions WHERE theme_id=$1`, restored.ID).Scan(&source); err != nil || source != "restore" {
		t.Fatalf("restore not versioned: %s %v", source, err)
	}
	manifest, err := s.RevisionManifest(ctx, store, revision)
	if err != nil {
		t.Fatal(err)
	}
	if len(manifest.Files) < 20 || manifest.Revision.ThemeID != th.ID.String() {
		t.Fatal("incomplete manifest")
	}
	for _, f := range manifest.Files {
		data, err := s.RevisionFile(ctx, store, revision, f.Path)
		if err != nil || hexSum(sumOf(data)) != f.SHA256 || int64(len(data)) != f.Size {
			t.Fatalf("file %s: %v", f.Path, err)
		}
	}
	if _, err = s.RevisionFile(ctx, store, revision, "../../.env"); err == nil {
		t.Fatal("read traversal")
	}
	if err = s.Delete(ctx, store, restored.ID); err != nil {
		t.Fatal(err)
	}
	var gone uuid.UUID
	if err = pool.QueryRow(ctx, `SELECT id FROM theme_revisions WHERE theme_id=$1`, restored.ID).Scan(&gone); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("deleted theme retained accessible history: %v", err)
	}
}

func TestThemeRestorePinnedRevision(t *testing.T) {
	s, db := newService(t)
	ctx := context.Background()
	store := pgtest.Store(t, db)
	live, err := s.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	original := doc(t, s, store, live.ID, "templates/index.json")
	draft, err := s.Copy(ctx, store, live.ID, "Next")
	if err != nil {
		t.Fatal(err)
	}
	review, err := s.PublicationReview(ctx, store, draft.ID, uuid.Nil)
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := s.PublishRevision(ctx, store, draft.ID, review.Request(uuid.New(), false))
	if err != nil {
		t.Fatal(err)
	}
	previous := uuid.MustParse(receipt.PreviousRevisionID)
	edit(t, s, store, live.ID, original.Path, merchantIndex)
	var pinned uuid.UUID
	if err = db.QueryRow(ctx, `SELECT revision_id FROM theme_publication_pins WHERE slot='previous'`).Scan(&pinned); err != nil || pinned != previous {
		t.Fatalf("editing old theme moved previous publication: %s %v", pinned, err)
	}
	restored, err := s.Restore(ctx, store, previous, "Previous publication")
	if err != nil {
		t.Fatal(err)
	}
	if restored.Role != "unpublished" || restored.ID == live.ID || restored.ID == draft.ID || !bytes.Equal(doc(t, s, store, restored.ID, original.Path).Content, original.Content) {
		t.Fatal("publication restore did not create an unchanged historical copy")
	}
	if body(t, s, store, live.ID, original.Path) != merchantIndex {
		t.Fatal("restore overwrote edits in the old theme")
	}
	peer, other := peerService(t, s)
	for _, input := range []struct{ store, revision uuid.UUID }{{other, previous}, {store, uuid.New()}} {
		if _, err = map[uuid.UUID]*Service{other: peer, store: s}[input.store].Restore(ctx, input.store, input.revision, ""); !errors.Is(err, ErrNotFound) {
			t.Fatalf("foreign or missing revision restored: %v", err)
		}
	}
	var removed uuid.UUID
	if err = db.QueryRow(ctx, `SELECT id FROM theme_revisions WHERE theme_id=$1`, restored.ID).Scan(&removed); err != nil {
		t.Fatal(err)
	}
	if err = s.Delete(ctx, store, restored.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Restore(ctx, store, removed, ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("removed history restored: %v", err)
	}
}

func TestThemeCopyCarriesOnlySavedAppSettings(t *testing.T) {
	ctx := context.Background()
	s, db := newService(t)
	store := pgtest.Store(t, db)
	live, err := s.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	const config = `[{"id":"chat","target":"theme.embed","disabled":true,"settings":{"heading":"Hello"}}]`
	_, err = db.Exec(ctx, `INSERT INTO external_app_placements(slot,theme_id,revision,draft,published,previous,request_key,request_digest)
 VALUES($1::uuid::text,$1,9,'[]',$2,'[]','source','x')`, live.ID, config)
	if err != nil {
		t.Fatal(err)
	}
	duplicate, err := s.Copy(ctx, store, live.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	assertCopy := func(id uuid.UUID) {
		t.Helper()
		var ok bool
		if err := db.QueryRow(ctx, `SELECT draft=published AND published=$2::jsonb AND previous IS NULL AND revision=1 AND request_key<>'source' FROM external_app_placements WHERE theme_id=$1`, id, config).Scan(&ok); err != nil || !ok {
			t.Fatalf("theme settings were not copied independently: %v", err)
		}
	}
	assertCopy(duplicate.ID)
	history, err := s.History(ctx, store, duplicate.ID)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(ctx, `UPDATE external_app_placements SET draft='[]',published='[]' WHERE theme_id=$1`, duplicate.ID)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := s.Restore(ctx, store, uuid.MustParse(history[0].ID), "Restored")
	if err != nil {
		t.Fatal(err)
	}
	assertCopy(restored.ID)
	var untouched bool
	if err := db.QueryRow(ctx, `SELECT published=$2::jsonb AND draft='[]' AND revision=9 FROM external_app_placements WHERE theme_id=$1`, live.ID, config).Scan(&untouched); err != nil || !untouched {
		t.Fatalf("source changed: %v", err)
	}
}
