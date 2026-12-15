package themes

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/themeproto"
)

func TestExportIncludesThemeBodiesAndIsolatesStore(t *testing.T) {
	s, db := newService(t)
	ctx := context.Background()
	a := pgtest.Store(t, db)
	peer, b := peerService(t, s)
	first, err := s.InstallStarter(ctx, a, "Store A")
	if err != nil {
		t.Fatal(err)
	}
	other, err := peer.InstallStarter(ctx, b, "Private B")
	if err != nil {
		t.Fatal(err)
	}
	data, err := s.Export(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	docs, assets := 0, 0
	for _, f := range z.File {
		if strings.Contains(f.Name, other.ID.String()) {
			t.Fatal("leaked another store")
		}
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(r)
		r.Close()
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(f.Name, first.ID.String()+"/assets/") {
			assets++
			if len(body) == 0 {
				t.Fatal("empty asset")
			}
		}
		if strings.HasSuffix(f.Name, ".liquid") {
			docs++
			if len(body) == 0 {
				t.Fatal("empty document")
			}
		}
	}
	if docs == 0 || assets == 0 {
		t.Fatalf("documents=%d assets=%d", docs, assets)
	}
}

func TestOversizedExportDoesNotLoadThemeBodies(t *testing.T) {
	s, db := newService(t)
	ctx := context.Background()
	store := pgtest.Store(t, db)
	th, err := s.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(ctx, `UPDATE theme_files SET size=$2,sha256=decode(repeat('df',32),'hex') WHERE theme_id=$1 AND path='layout/theme.liquid'`, th.ID, maxExportBytes+1); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Export(ctx, store); err == nil || !strings.Contains(err.Error(), "64 MiB") {
		t.Fatalf("oversized export: %v", err)
	}
}

func themeBytes(t *testing.T, s *Service, store uuid.UUID) int64 {
	t.Helper()
	rows, err := sqlc.New(s.deps.DB).ExportStoreThemes(context.Background(), maxExportReferences+1)
	if err != nil {
		t.Fatal(err)
	}
	unique := map[string]int64{}
	for _, r := range rows {
		unique[string(r.Sha256)] = int64(r.Size)
	}
	total := int64(0)
	for _, n := range unique {
		total += n
	}
	return total
}

func TestExportLimitCountsUniqueContent(t *testing.T) {
	s, db := newService(t)
	ctx := context.Background()
	store := pgtest.Store(t, db)
	live, err := s.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if _, err := s.Copy(ctx, store, live.ID, ""); err != nil {
			t.Fatal(err)
		}
	}
	// Four identical themes: their files add up to four times the limit's
	// share, but the unique content fits.
	s.exportLimit = themeBytes(t, s, store) * 3 / 2
	data, err := s.Export(ctx, store)
	if err != nil {
		t.Fatalf("deduplicated library refused: %v", err)
	}
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	themesSeen := map[string]bool{}
	for _, f := range z.File {
		if id, _, ok := strings.Cut(f.Name, "/"); ok {
			themesSeen[id] = true
		}
	}
	if len(themesSeen) != 4 {
		t.Fatalf("exported %d themes", len(themesSeen))
	}
}

func TestExportOverLimitIsTooLarge(t *testing.T) {
	s, db := newService(t)
	ctx := context.Background()
	store := pgtest.Store(t, db)
	if _, err := s.InstallStarter(ctx, store, ""); err != nil {
		t.Fatal(err)
	}
	s.exportLimit = themeBytes(t, s, store) / 2
	var out bytes.Buffer
	if err := s.ExportTo(ctx, store, &out); !errors.Is(err, ErrExportTooLarge) {
		t.Fatalf("over the limit: %v", err)
	}
	if out.Len() != 0 {
		t.Fatal("wrote part of an archive over the limit")
	}
}

// removeOne deletes one regular file under root and reports whether it found one.
func removeOne(t *testing.T, root string) {
	t.Helper()
	var victim string
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && victim == "" {
			victim = p
		}
		return nil
	})
	if victim == "" {
		t.Fatal("no stored file to remove")
	}
	if err := os.Remove(victim); err != nil {
		t.Fatal(err)
	}
}

func TestExportWithMissingAssetIsRefusedBeforeWriting(t *testing.T) {
	s, db := newService(t)
	ctx := context.Background()
	store := pgtest.Store(t, db)
	if _, err := s.InstallStarter(ctx, store, ""); err != nil {
		t.Fatal(err)
	}
	removeOne(t, s.deps.Assets.Root)
	var out bytes.Buffer
	if err := s.ExportTo(ctx, store, &out); !errors.Is(err, ErrExportIncomplete) {
		t.Fatalf("missing asset: %v", err)
	}
	if out.Len() != 0 {
		t.Fatalf("wrote %d bytes of a broken archive", out.Len())
	}
}

func TestExportWithMissingContentObjectIsRefusedBeforeWriting(t *testing.T) {
	s, _ := newService(t)
	s.deps.DB = pgtest.IsolatedPool(t)
	objects := t.TempDir()
	s.deps.ContentObjects = assetstore.NewDirectoryThemeObjects(objects)
	ctx := context.Background()
	store := pgtest.Store(t, s.deps.DB)
	if _, err := s.InstallStarter(ctx, store, ""); err != nil {
		t.Fatal(err)
	}
	removeOne(t, objects)
	var out bytes.Buffer
	if err := s.ExportTo(ctx, store, &out); !errors.Is(err, ErrExportIncomplete) {
		t.Fatalf("missing object: %v", err)
	}
	if out.Len() != 0 {
		t.Fatalf("wrote %d bytes of a broken archive", out.Len())
	}
}

// Repeated tiny files can bypass a limit based only on unique body bytes.
// A library exceeding the maximum possible supported file count must be
// refused before loading or resolving bodies, including legacy data.
func TestExportBoundsRepeatedThemeFileReferences(t *testing.T) {
	s, db := newService(t)
	store := pgtest.Store(t, db)
	var themeID uuid.UUID
	if err := db.QueryRow(t.Context(), `INSERT INTO themes(name,role) VALUES('Legacy','main') RETURNING id`).Scan(&themeID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(t.Context(), `INSERT INTO theme_files(theme_id,path,sha256,size)
 SELECT $1,'templates/'||i||'.json',decode(repeat('ef',32),'hex'),1 FROM generate_series(1,$2::integer) i`, themeID, MaxThemesPerStore*themeproto.MaxFiles+1); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PrepareExport(t.Context(), store); !errors.Is(err, ErrExportTooLarge) {
		t.Fatalf("expected a size refusal, got %v", err)
	}
}
