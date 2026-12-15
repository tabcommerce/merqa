package themes

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"tabcommerce.io/api/internal/modules/themecatalog"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/externalapp"
	"tabcommerce.io/starter"
)

var (
	ErrCatalogUnavailable = themecatalog.ErrUnavailable
	ErrCatalogChanged     = errors.New("the official theme listing changed; reload the catalog")
)

type catalogPackage struct {
	manifest
	files    map[string][]byte
	digest   []byte
	object   assetstore.ThemeObjectRef
	leaseEnd pgtype.Timestamptz
}

// Verify and stage external content before acquiring any database locks.
func (s *Service) prepareCatalogPackage(ctx context.Context, file externalapp.DirectoryFile) (catalogPackage, error) {
	// Only primary storage needs the original ZIP as a byte slice. Spool
	// database downloads so the heap holds just the extracted files.
	var raw bytes.Buffer
	var dst io.Writer = &raw
	var src io.ReaderAt
	if s.deps.ContentObjects == nil {
		tmp, err := os.CreateTemp("", "merqa-theme-*.zip")
		if err != nil {
			return catalogPackage{}, err
		}
		defer os.Remove(tmp.Name())
		defer tmp.Close()
		dst, src = tmp, tmp
	} else if file.Size > 0 && file.Size <= 64<<20 {
		raw.Grow(int(file.Size))
	}
	hash, err := s.deps.Catalog.Download(ctx, file, dst)
	if err != nil {
		return catalogPackage{}, err
	}
	if src == nil {
		src = bytes.NewReader(raw.Bytes())
	}
	files, _, err := s.validateCatalogZIP(ctx, src, file.Size)
	if err != nil {
		return catalogPackage{}, err
	}
	if err = s.StageFiles(ctx, uuid.Nil, files); err != nil {
		return catalogPackage{}, err
	}
	if err = s.storeAssets(files); err != nil {
		return catalogPackage{}, err
	}
	stage := catalogPackage{
		manifest: manifestOf(files), files: files, digest: starter.Digest(files),
		object: assetstore.ThemeObjectRef{Kind: assetstore.ThemePackage, Hash: [sha256.Size]byte(hash), Size: file.Size},
	}
	if s.deps.ContentObjects != nil {
		stage.object, stage.leaseEnd, err = StageObject(ctx, s.deps.DB, uuid.Nil, s.deps.ContentObjects, stage.object, raw.Bytes())
	}
	return stage, err
}

type CatalogInstall struct {
	OperationID uuid.UUID `json:"operation_id"`
	ReleaseID   uuid.UUID `json:"release_id"`
	Generation  int64     `json:"generation" minimum:"1"`
}

func (s *Service) InstallOfficial(ctx context.Context, store, entry uuid.UUID, req CatalogInstall) (ThemeImport, error) {
	if !s.CatalogAvailable(store) {
		return ThemeImport{}, ErrCatalogUnavailable
	}
	if entry == uuid.Nil || req.OperationID == uuid.Nil || req.ReleaseID == uuid.Nil || req.Generation <= 0 {
		return ThemeImport{}, ErrUploadInvalid
	}
	request, err := json.Marshal(struct {
		Entry   uuid.UUID
		Request CatalogInstall
	}{entry, req})
	if err != nil {
		return ThemeImport{}, err
	}
	digest := sha256.Sum256(append([]byte("official-install\x00"), request...))

	// A completed operation remains replayable even after withdrawal.
	prior, seen, err := s.creationReceipt(ctx, sqlc.New(s.deps.DB), store, req.OperationID, digest[:])
	if seen || err != nil {
		return prior, err
	}
	if _, err = s.prepareDirectoryRelease(ctx, store, entry, req.ReleaseID, req.Generation, 0); err != nil {
		return ThemeImport{}, err
	}
	var out ThemeImport
	err = s.inTx(ctx, store, func(q *sqlc.Queries) error {
		prior, seen, err := s.creationReceipt(ctx, q, store, req.OperationID, digest[:])
		if seen || err != nil {
			out = prior
			return err
		}
		target, err := q.CatalogInstallTarget(ctx, entry)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrCatalogChanged
		}
		if err != nil {
			return err
		}
		if target.ReleaseID != req.ReleaseID || target.Generation != req.Generation {
			return ErrCatalogChanged
		}
		library, err := q.LockStoreThemes(ctx)
		if err != nil {
			return err
		}
		if len(library) >= MaxThemesPerStore {
			return ErrLibraryFull
		}
		t, err := q.CreateTheme(ctx, sqlc.CreateThemeParams{Name: target.Name, Role: "unpublished",
			CatalogEntryID: catalogUUID(entry), CatalogReleaseID: catalogUUID(target.ReleaseID),
		})
		if err != nil {
			return err
		}
		n, err := q.CopyOfficialThemeFiles(ctx, sqlc.CopyOfficialThemeFilesParams{UseObjects: s.deps.ContentObjects != nil, ThemeID: t.ID, EntryID: entry, ReleaseID: target.ReleaseID})
		if err != nil {
			return err
		}
		count, err := q.OfficialThemeFileCount(ctx, sqlc.OfficialThemeFileCountParams{EntryID: entry, ReleaseID: target.ReleaseID})
		if err != nil {
			return err
		}
		if n == 0 || n != count {
			return ErrRevisionIncomplete
		}
		out, err = s.recordCreation(ctx, q, store, t, req.OperationID, digest[:], "install")
		return err
	})
	return out, err
}

func catalogUUID(id uuid.UUID) pgtype.UUID {
	return pgtype.UUID{Bytes: id, Valid: id != uuid.Nil}
}

type CatalogSource struct {
	EntryID          uuid.UUID
	ReleaseID        uuid.UUID
	InstalledVersion string
	UpdateReleaseID  uuid.UUID
	Generation       int64
	ImageURL         string
	DemoURL          string
}

func applyCatalogSource(out Theme, source sqlc.StoreThemeCatalogSourcesRow, allowUpdate bool) Theme {
	if source.ReleaseID == uuid.Nil {
		return out
	}
	out.StarterVersion = source.InstalledVersion
	out.UpdateVersion = ""
	if allowUpdate && source.CanUpdate {
		out.UpdateVersion = source.CurrentVersion
	}
	out.CatalogSource = &CatalogSource{
		EntryID:          source.EntryID,
		ReleaseID:        source.ReleaseID,
		InstalledVersion: source.InstalledVersion,
		DemoURL:          source.DemoUrl,
	}
	// Older installs stored the directory host's URL. Never return it to Admin.
	if strings.HasPrefix(source.ImageUrl, "/api/v1/theme-catalog/") {
		out.CatalogSource.ImageURL = source.ImageUrl
	}
	if allowUpdate && source.CanUpdate {
		out.CatalogSource.UpdateReleaseID = source.CurrentReleaseID
		out.CatalogSource.Generation = source.Generation
	}
	return out
}

func catalogSource(ctx context.Context, q *sqlc.Queries, store, themeID uuid.UUID) (sqlc.StoreThemeCatalogSourcesRow, error) {
	rows, err := q.StoreThemeCatalogSources(ctx, sqlc.StoreThemeCatalogSourcesParams{ThemeID: themeID, SingleTheme: true})
	if err != nil || len(rows) == 0 {
		return sqlc.StoreThemeCatalogSourcesRow{}, err
	}
	return rows[0], nil
}
