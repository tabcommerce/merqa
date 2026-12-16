package themes

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/themedev"
	"tabcommerce.io/platform/themecover"
	"tabcommerce.io/themeproto"
	"tabcommerce.io/themeproto/client"
)

type ThemeImport struct {
	Theme
	RevisionID uuid.UUID
}

// ValidateZIP checks the same workspace file contract and theme validation used
// by development transfers. It is also the validation boundary for Ops uploads.
func (s *Service) ValidateZIP(ctx context.Context, raw []byte) (map[string][]byte, error) {
	files, err := themedev.ReadZIP(ctx, raw)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUploadInvalid, err)
	}
	return s.validateFiles(ctx, files)
}

// validateCatalogZIP validates a catalog release package: its theme files as
// ValidateZIP does, and its optional listing cover (theme-catalog.md), decoded
// and re-encoded here so an unusable image refuses the release before any write.
func (s *Service) validateCatalogZIP(ctx context.Context, raw io.ReaderAt, size int64) (map[string][]byte, *themecover.Image, error) {
	files, listing, err := themedev.ReadCatalogArchive(ctx, raw, size)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %w", ErrUploadInvalid, err)
	}
	if files, err = s.validateFiles(ctx, files); err != nil {
		return nil, nil, err
	}
	if listing == nil {
		return files, nil, nil
	}
	cover, err := themecover.SanitizeCover(listing.Body)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %s: %w", ErrUploadInvalid, listing.Path, err)
	}
	return files, &cover, nil
}

func (s *Service) validateFiles(ctx context.Context, files map[string][]byte) (map[string][]byte, error) {
	mem := memTheme{docs: map[string][]byte{}, assets: map[string]bool{}}
	for path, body := range files {
		if err := validateUploadedBody(path, body); err != nil {
			return nil, err
		}
		if themeproto.IsAsset(path) {
			mem.assets[path] = true
		} else {
			mem.docs[path] = body
		}
	}
	validation, err := mem.validate(ctx)
	if err != nil {
		return nil, err
	}
	if len(validation) > 0 {
		return nil, &InvalidError{Issues: validation}
	}
	return files, nil
}

func (s *Service) ImportZIP(ctx context.Context, store, operation uuid.UUID, name string, raw []byte) (result ThemeImport, resultErr error) {
	defer func() { reportUploadTimeout(ctx, &resultErr) }()
	if !s.DevelopmentEnabled() {
		return ThemeImport{}, ErrDevelopmentDisabled
	}
	name = strings.TrimSpace(name)
	if operation == uuid.Nil || name == "" || !utf8.ValidString(name) || utf8.RuneCountInString(name) > 100 || len(raw) == 0 || len(raw) > themedev.MaxZIPBytes {
		return ThemeImport{}, ErrUploadInvalid
	}
	zipHash := sha256.Sum256(raw)
	request := sha256.New()
	_, _ = request.Write([]byte("zip-import\x00" + name + "\x00"))
	_, _ = request.Write(zipHash[:])
	digest := request.Sum(nil)
	q := sqlc.New(s.deps.DB)
	prior, seen, err := s.creationReceipt(ctx, q, store, operation, digest)
	if seen || err != nil {
		return prior, err
	}
	ctx, release, err := s.AdmitUpload(ctx, store)
	if err != nil {
		return ThemeImport{}, err
	}
	defer release()
	// Another request may have finished this operation between the receipt
	// read and admission. Check receipt and capacity in the same snapshot.
	err = s.readTx(ctx, store, func(q *sqlc.Queries) error {
		prior, seen, err = s.creationReceipt(ctx, q, store, operation, digest)
		if seen || err != nil {
			return err
		}
		themes, err := q.ListThemes(ctx)
		if err == nil && len(themes) >= MaxThemesPerStore {
			return ErrLibraryFull
		}
		return err
	})
	if seen || err != nil {
		return prior, err
	}
	ctx = client.WithTenant(ctx, store.String())
	files, err := s.ValidateZIP(ctx, raw)
	if err != nil {
		return ThemeImport{}, err
	}
	for p := range files {
		if err := s.checkMarketFiles(p); err != nil {
			return ThemeImport{}, err
		}
	}
	if err := s.StageFiles(ctx, store, files); err != nil {
		return ThemeImport{}, err
	}
	if err := s.storeAssets(files); err != nil {
		return ThemeImport{}, err
	}
	var out ThemeImport
	err = s.inTx(ctx, store, func(q *sqlc.Queries) error {
		prior, seen, err := s.creationReceipt(ctx, q, store, operation, digest)
		if seen || err != nil {
			out = prior
			return err
		}
		existing, err := q.LockStoreThemes(ctx)
		if err != nil {
			return err
		}
		if len(existing) >= MaxThemesPerStore {
			return ErrLibraryFull
		}
		t, err := q.CreateTheme(ctx, sqlc.CreateThemeParams{Name: name, Role: "unpublished"})
		if err != nil {
			return err
		}
		if err := s.writeFiles(ctx, q, store, t.ID, files); err != nil {
			return err
		}
		out, err = s.recordCreation(ctx, q, store, t, operation, digest, "import")
		return err
	})
	return out, err
}

func (s *Service) creationReceipt(ctx context.Context, q *sqlc.Queries, store, operation uuid.UUID, digest []byte) (ThemeImport, bool, error) {
	r, err := q.GetThemeCreationReceipt(ctx, operation)
	if errors.Is(err, pgx.ErrNoRows) {
		return ThemeImport{}, false, nil
	}
	if err != nil {
		return ThemeImport{}, false, err
	}
	if !bytes.Equal(r.RequestHash, digest) {
		return ThemeImport{}, true, ErrUploadConflict
	}
	t, err := q.GetTheme(ctx, r.ThemeID)
	if err != nil {
		return ThemeImport{}, true, notFound(err)
	}
	src, err := catalogSource(ctx, q, store, t.ID)
	return ThemeImport{Theme: applyCatalogSource(s.toTheme(t), src, false), RevisionID: r.RevisionID}, true, err
}

func (s *Service) recordCreation(ctx context.Context, q *sqlc.Queries, store uuid.UUID, t sqlc.Theme, operation uuid.UUID, digest []byte, source string) (ThemeImport, error) {
	if err := recordRevision(ctx, q, store, t.ID, source); err != nil {
		return ThemeImport{}, err
	}
	revision, err := q.LatestThemeRevision(ctx, t.ID)
	if err != nil {
		return ThemeImport{}, err
	}
	err = q.RecordThemeCreationReceipt(ctx, sqlc.RecordThemeCreationReceiptParams{OperationID: operation, RequestHash: digest, ThemeID: t.ID, RevisionID: revision.ID})
	if err != nil {
		return ThemeImport{}, err
	}
	src, err := catalogSource(ctx, q, store, t.ID)
	return ThemeImport{Theme: applyCatalogSource(s.toTheme(t), src, false), RevisionID: revision.ID}, err
}
