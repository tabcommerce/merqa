package themes

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"testing"

	"github.com/google/uuid"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/pgtest"
)

func TestThemeReadersAfterBodyRemoval(t *testing.T) {
	s, _ := newService(t)
	db := pgtest.IsolatedPool(t)
	s.deps.DB = db
	ctx := context.Background()
	store := pgtest.Store(t, db)
	peer, other := peerService(t, s)
	s.deps.ContentObjects = assetstore.NewDirectoryThemeObjects(t.TempDir())
	created, err := s.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	var revision uuid.UUID
	if err := db.QueryRow(ctx, `SELECT id FROM theme_revisions WHERE theme_id=$1`, created.ID).Scan(&revision); err != nil {
		t.Fatal(err)
	}
	var stored int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM theme_blobs b JOIN theme_revision_files f ON f.sha256=b.sha256
	  WHERE f.revision_id=$1 AND f.path NOT LIKE 'assets/%'`, revision).Scan(&stored); err != nil || stored != 0 {
		t.Fatalf("canonical install still stores bodies in PG: %d, %v", stored, err)
	}
	current := doc(t, s, store, created.ID, "templates/index.json")
	if len(current.Content) == 0 {
		t.Fatal("editor didn't read canonical bytes")
	}
	if _, err := peer.RevisionFile(ctx, other, revision, current.Path); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-store file read: %v", err)
	}
	if _, _, err := s.Save(ctx, store, created.ID, []Change{{Path: current.Path, Content: []byte(merchantIndex), ExpectedSHA256: current.SHA256}}); err != nil {
		t.Fatal(err)
	}
	body, err := s.RevisionFile(ctx, store, revision, current.Path)
	if err != nil || !bytes.Equal(body, current.Content) {
		t.Fatalf("recorded history: %v", err)
	}
	copy, err := s.Restore(ctx, store, revision, "Restored")
	if err != nil {
		t.Fatal(err)
	}
	if rendered := doc(t, s, store, copy.ID, current.Path); !bytes.Equal(rendered.Content, current.Content) {
		t.Fatal("restored manifest read the wrong body")
	}
	exported, err := s.Export(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	archive, err := zip.NewReader(bytes.NewReader(exported), int64(len(exported)))
	if err != nil {
		t.Fatal(err)
	}
	r, err := archive.Open(created.ID.String() + "/" + current.Path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if b, err := io.ReadAll(r); string(b) != merchantIndex || err != nil {
		t.Fatalf("export: %q, %v", b, err)
	}
}
