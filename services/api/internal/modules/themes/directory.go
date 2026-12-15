package themes

import (
	"bytes"
	"context"
	"errors"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"tabcommerce.io/api/internal/modules/themecatalog"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

func (s *Service) CatalogListings(ctx context.Context, store, id uuid.UUID, locale string) ([]themecatalog.ThemeCatalogListing, error) {
	if !s.CatalogAvailable(store) {
		return nil, ErrCatalogUnavailable
	}
	entries, err := s.deps.Catalog.Entries(ctx, locale)
	if err != nil {
		return nil, err
	}
	out := make([]themecatalog.ThemeCatalogListing, 0, len(entries))
	for _, e := range entries {
		if id == uuid.Nil || e.ID == id {
			out = append(out, e.ThemeCatalogListing)
		}
	}
	if id != uuid.Nil && len(out) == 0 {
		return nil, ErrNotFound
	}
	return out, nil
}

// CatalogCover buffers the bounded download until the signed digest and image
// type have both been checked. The browser caches the result by digest.
func (s *Service) CatalogCover(ctx context.Context, store, id uuid.UUID, digest string) ([]byte, string, error) {
	if !s.CatalogAvailable(store) {
		return nil, "", ErrCatalogUnavailable
	}
	entries, err := s.deps.Catalog.Entries(ctx, "en")
	if err != nil {
		return nil, "", err
	}
	for _, entry := range entries {
		file := entry.Cover
		if entry.ID != id || file.URL == "" || file.SHA256 != digest {
			continue
		}
		if file.Size <= 0 || file.Size > 4<<20 {
			return nil, "", themecatalog.ErrDownload
		}
		var buf bytes.Buffer
		buf.Grow(int(file.Size) + 1)
		if _, err := s.deps.Catalog.Download(ctx, file, &buf); err != nil {
			return nil, "", err
		}
		if http.DetectContentType(buf.Bytes()) != file.MediaType {
			return nil, "", themecatalog.ErrDownload
		}
		return buf.Bytes(), file.MediaType, nil
	}
	return nil, "", ErrNotFound
}

// Overlay only signed update offers. Local release rows are provenance and can
// outlive a withdrawal, rollback or directory outage.
func (s *Service) directoryOffers(ctx context.Context, sources []sqlc.StoreThemeCatalogSourcesRow) {
	entries, _ := s.deps.Catalog.Entries(ctx, "en")
	byID := make(map[uuid.UUID]themecatalog.Entry, len(entries))
	for _, e := range entries {
		byID[e.ID] = e
	}
	for i, src := range sources {
		e, ok := byID[src.EntryID]
		sources[i].ImageUrl = e.ImageURL
		sources[i].CanUpdate = ok && !e.RequiresUpgrade && e.Sequence > src.InstalledSequence
		if ok {
			sources[i].CurrentReleaseID = e.ReleaseID
			sources[i].Generation = e.Generation
			sources[i].CurrentVersion = e.Version
			sources[i].DemoUrl = e.DemoURL
		}
	}
}

func (s *Service) prepareDirectoryRelease(ctx context.Context, store, id, release uuid.UUID, generation, installed int64) (map[string][]byte, error) {
	entries, err := s.deps.Catalog.Entries(ctx, "en")
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if e.ID != id {
			continue
		}
		if release != e.ReleaseID || generation != 0 && generation != e.Generation {
			return nil, ErrCatalogChanged
		}
		if e.RequiresUpgrade {
			return nil, themecatalog.ErrUpgrade
		}
		if e.Sequence <= installed {
			return nil, ErrUpToDate
		}
		stage, err := s.prepareCatalogPackage(ctx, e.Package)
		if err != nil {
			return nil, err
		}
		err = s.inTx(ctx, store, func(q *sqlc.Queries) error { return s.recordDirectoryRelease(ctx, q, e, stage) })
		return stage.files, err
	}
	return nil, ErrCatalogChanged
}

func (s *Service) recordDirectoryRelease(ctx context.Context, q *sqlc.Queries, e themecatalog.Entry, stage catalogPackage) error {
	var packageID uuid.UUID
	if s.deps.ContentObjects != nil {
		id, err := q.VerifiedThemePackage(ctx, sqlc.VerifiedThemePackageParams{ID: stage.object.Generation, LeaseEnd: stage.leaseEnd})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrContentReservation
		}
		if err != nil {
			return err
		}
		packageID = id
	} else if err := s.writeDatabaseBodies(ctx, q, stage.manifest, stage.files); err != nil {
		return err
	}
	_, err := q.RecordDirectoryTheme(ctx, sqlc.RecordDirectoryThemeParams{ID: e.ID, Handle: e.Handle, Name: e.Name, Description: e.Description, ImageUrl: e.ImageURL, DemoUrl: e.DemoURL, Generation: e.Generation})
	var pgErr *pgconn.PgError
	if errors.Is(err, pgx.ErrNoRows) || errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return ErrCatalogChanged
	}
	if err != nil {
		return err
	}
	hash := stage.object.Hash[:]
	created, err := q.RecordDirectoryRelease(ctx, sqlc.RecordDirectoryReleaseParams{ID: e.ReleaseID, EntryID: e.ID, Sequence: e.Sequence, Version: e.Version, Notes: e.Notes, ManifestDigest: stage.digest, PackageObjectID: catalogUUID(packageID), RequestHash: hash})
	if err != nil {
		return err
	}
	if created == 1 {
		n, err := q.RecordDirectoryFiles(ctx, sqlc.RecordDirectoryFilesParams{UseObjects: s.deps.ContentObjects != nil, EntryID: e.ID, ReleaseID: e.ReleaseID, Paths: stage.paths, Hashes: stage.sums, Sizes: stage.sizes})
		if err != nil {
			return err
		}
		if n == 0 || n != int64(len(stage.paths)) {
			return ErrRevisionIncomplete
		}
	}
	// A concurrent install can reuse this release only if its immutable fields match.
	_, err = q.SelectDirectoryRelease(ctx, sqlc.SelectDirectoryReleaseParams{EntryID: e.ID, ReleaseID: e.ReleaseID, Version: e.Version, Sequence: e.Sequence, RequestHash: hash, ManifestDigest: stage.digest})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrCatalogChanged
	}
	return err
}
