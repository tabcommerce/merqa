package themes

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/google/uuid"
	"tabcommerce.io/domain/themedev"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/starter"
)

func TestMerchantImportCreatesOnlyCustomTheme(t *testing.T) {
	ctx := context.Background()
	s, db := newService(t)
	store := pgtest.Store(t, db)
	peer, other := peerService(t, s)
	files, err := starter.Files()
	if err != nil {
		t.Fatal(err)
	}
	data := zipTheme(t, files)
	if _, err := s.ImportZIP(ctx, store, uuid.New(), starter.Name, data); !errors.Is(err, ErrDevelopmentDisabled) {
		t.Fatalf("import with development disabled: %v", err)
	}
	s.deps.DevelopmentEnabled = true
	op := uuid.New()
	type result struct {
		receipt ThemeImport
		err     error
	}
	results := make(chan result, 2)
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			out, err := s.ImportZIP(ctx, store, op, starter.Name, data)
			results <- result{out, err}
		})
	}
	wg.Wait()
	close(results)
	var id uuid.UUID
	for r := range results {
		if errors.Is(r.err, ErrUploadQuota) {
			r.receipt, r.err = s.ImportZIP(ctx, store, op, starter.Name, data)
		}
		if r.err != nil || r.receipt.Role != "unpublished" || r.receipt.StarterVersion != "" || r.receipt.RevisionID == uuid.Nil {
			t.Fatalf("invalid custom receipt: %+v, %v", r.receipt, r.err)
		}
		if id != uuid.Nil && id != r.receipt.ID {
			t.Fatal("same operation created multiple themes")
		}
		id = r.receipt.ID
	}
	if _, err := s.ImportZIP(ctx, store, op, "Other name", data); !errors.Is(err, ErrUploadConflict) {
		t.Fatalf("reused operation with different request: %v", err)
	}
	if _, err := s.Update(ctx, store, id); !errors.Is(err, ErrNoLineage) {
		t.Fatalf("identical ZIP acquired starter lineage: %v", err)
	}
	if _, _, err := peer.Get(ctx, other, id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another store can read import: %v", err)
	}
	if _, err := s.ImportZIP(ctx, store, uuid.New(), "Invalid", zipTheme(t, map[string][]byte{"../layout/theme.liquid": []byte("bad")})); !errors.Is(err, ErrUploadInvalid) {
		t.Fatalf("invalid ZIP accepted: %v", err)
	}
	library, err := s.List(ctx, store)
	if err != nil || len(library) != 1 {
		t.Fatalf("library after replay and rejection: %d, %v", len(library), err)
	}
}

func zipTheme(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for path, body := range files {
		f, err := z.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestNewDeveloperDraftTakesNoLibrarySlotUntilCommit(t *testing.T) {
	ctx := context.Background()
	s := catalogTestService(t)
	s.deps.DevelopmentEnabled = true
	store := pgtest.Store(t, s.deps.DB)
	bodyFiles := officialFixture("Developer's own theme")
	req := PrepareUpload{OperationID: uuid.New(), UnpublishedName: "Own source", Runtime: themedev.LocalRuntime()}
	for path, body := range bodyFiles {
		file, err := themedev.Describe(path, body)
		if err != nil {
			t.Fatal(err)
		}
		req.Files = append(req.Files, file)
	}
	req.Digest, _ = themedev.Digest(req.Files)
	prepared, err := s.PrepareUpload(ctx, store, req)
	if err != nil || len(prepared.Missing) != len(req.Files) {
		t.Fatalf("prepare: %+v, %v", prepared, err)
	}
	if themes, err := s.List(ctx, store); err != nil || len(themes) != 0 {
		t.Fatalf("prepare used library capacity: %v, %v", themes, err)
	}
	for _, f := range prepared.Missing {
		if err := s.UploadBlob(ctx, store, req.OperationID, f.SHA256, bodyFiles[f.Path]); err != nil {
			t.Fatal(err)
		}
	}
	commit, err := s.CommitUpload(ctx, store, req.OperationID)
	if err != nil || commit.State != "committed" || commit.TargetThemeID != prepared.TargetThemeID {
		t.Fatalf("commit: %+v, %v", commit, err)
	}
	if replay, err := s.CommitUpload(ctx, store, req.OperationID); err != nil || replay.RevisionID != commit.RevisionID {
		t.Fatalf("replay: %+v, %v", replay, err)
	}
	tph, _, err := s.Get(ctx, store, uuid.MustParse(commit.TargetThemeID))
	if err != nil || tph.Role != "unpublished" || tph.CatalogSource != nil || tph.StarterVersion != "" {
		t.Fatalf("draft: %+v, %v", tph, err)
	}
}

// A catalog package's cover (listing/) is release metadata: a merchant import refuses it like any other non-theme path.
func TestMerchantImportRefusesListingCover(t *testing.T) {
	ctx := context.Background()
	s, db := newService(t)
	s.deps.DevelopmentEnabled = true
	files, err := starter.Files()
	if err != nil {
		t.Fatal(err)
	}
	files["listing/cover.png"] = []byte("\x89PNG\r\n\x1a\n")
	if _, err := s.ImportZIP(ctx, pgtest.Store(t, db), uuid.New(), starter.Name, zipTheme(t, files)); !errors.Is(err, ErrUploadInvalid) {
		t.Fatalf("listing/ accepted by a merchant import: %v", err)
	}
}
