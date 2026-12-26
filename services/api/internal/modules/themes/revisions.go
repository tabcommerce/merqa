package themes

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/themedev"
	"tabcommerce.io/themeproto"
	"tabcommerce.io/themeproto/client"
	"tabcommerce.io/themeproto/settings"
)

type revisionActorKey struct{}

// WithActor attaches a verified request identity for immutable audit metadata.
// Callers must never obtain it from a theme upload or other untrusted payload.
func WithActor(ctx context.Context, id uuid.UUID) context.Context {
	return context.WithValue(ctx, revisionActorKey{}, id)
}

// RecordAppSettings runs in the owner's placement transaction with the theme locked.
// A settings change invalidates earlier publication reviews just like a file edit.
func RecordAppSettings(ctx context.Context, tx pgx.Tx, actor, themeID uuid.UUID) error {
	q := sqlc.New(tx)
	theme, err := q.BumpThemeVersion(ctx, themeID)
	if err != nil {
		return err
	}
	if err = recordRevision(WithActor(ctx, actor), q, uuid.Nil, themeID, "save"); err != nil {
		return err
	}
	if theme.Role == "main" {
		return notifyChanged(ctx, q, theme)
	}
	return nil
}

// recordRevision is the common transactional snapshot boundary for all writers.
// The caller holds the store/theme locks and has completed full validation.
func recordRevision(ctx context.Context, q *sqlc.Queries, storeID, themeID uuid.UUID, source string) error {
	actor, _ := ctx.Value(revisionActorKey{}).(uuid.UUID)
	r, err := q.RecordThemeRevision(ctx, sqlc.RecordThemeRevisionParams{ThemeID: themeID, ActorID: pgtype.UUID{Bytes: actor, Valid: actor != uuid.Nil}, Source: source})
	if err != nil {
		return err
	}
	if err = q.SnapshotThemePlacements(ctx, r.ID); err != nil {
		return err
	}
	if err = q.SnapshotThemeRevisionFiles(ctx, r.ID); err != nil {
		return err
	}
	t, err := q.GetTheme(ctx, themeID)
	if err != nil {
		return err
	}
	if err := q.EnqueueThemeSnapshot(ctx, themeID); err != nil {
		return err
	}
	if t.Role == "main" {
		return q.PinThemePublication(ctx, r.ID)
	}
	return nil
}

var ErrRevisionIncomplete = errors.New("revision content is missing or does not match its manifest")

func revisionDTO(r sqlc.ThemeRevision) themedev.Revision {
	out := themedev.Revision{ID: r.ID.String(), ThemeID: r.ThemeID.String(), Version: r.ThemeVersion, ProtocolVersion: r.ProtocolVersion, Digest: hexSum(r.Digest), Source: r.Source, CreatedAt: r.CreatedAt}
	if r.ActorID.Valid {
		out.ActorID = uuid.UUID(r.ActorID.Bytes).String()
	}
	if r.PredecessorID.Valid {
		out.PredecessorID = uuid.UUID(r.PredecessorID.Bytes).String()
	}
	return out
}

// History returns the retained latest revisions, newest first.
func (s *Service) History(ctx context.Context, storeID, themeID uuid.UUID) ([]themedev.Revision, error) {
	out := []themedev.Revision{}
	err := s.readTx(ctx, storeID, func(q *sqlc.Queries) error {
		if _, err := q.GetTheme(ctx, themeID); err != nil {
			return notFound(err)
		}
		rows, err := q.ListThemeRevisions(ctx, themeID)
		if err != nil {
			return err
		}
		for _, r := range rows {
			out = append(out, revisionDTO(r))
		}
		return nil
	})
	return out, err
}

func revisionManifest(ctx context.Context, q *sqlc.Queries, storeID, revisionID uuid.UUID) (themedev.RevisionManifest, error) {
	var out themedev.RevisionManifest
	r, err := q.GetThemeRevision(ctx, revisionID)
	if err != nil {
		return out, notFound(err)
	}
	rows, err := q.ThemeRevisionManifest(ctx, revisionID)
	if err != nil {
		return out, err
	}
	out.Revision = revisionDTO(r)
	out.Files = make([]themedev.Entry, 0, len(rows))
	for _, f := range rows {
		k, err := themedev.Classify(f.Path)
		if err != nil {
			return out, ErrRevisionIncomplete
		}
		out.Files = append(out.Files, themedev.Entry{Path: f.Path, Kind: k, SHA256: hexSum(f.Sha256), Size: int64(f.Size)})
	}
	digest, err := themedev.Digest(out.Files)
	if err != nil || digest != out.Revision.Digest {
		return out, ErrRevisionIncomplete
	}
	return out, nil
}

func (s *Service) RevisionManifest(ctx context.Context, storeID, revisionID uuid.UUID) (themedev.RevisionManifest, error) {
	var out themedev.RevisionManifest
	err := s.readTx(ctx, storeID, func(q *sqlc.Queries) error {
		var err error
		out, err = revisionManifest(ctx, q, storeID, revisionID)
		return err
	})
	return out, err
}

func (s *Service) revisionFile(ctx context.Context, q *sqlc.Queries, storeID, revisionID uuid.UUID, path string) ([]byte, error) {
	kind, err := themedev.Classify(path)
	if err != nil {
		return nil, ErrNotFound
	}
	row, err := q.ThemeRevisionFile(ctx, sqlc.ThemeRevisionFileParams{RevisionID: revisionID, Path: path})
	if err != nil {
		return nil, notFound(err)
	}
	if int64(row.Size) > themedev.Limit(kind) || row.Size < 0 {
		return nil, ErrRevisionIncomplete
	}
	body := row.Body
	if kind == themedev.Asset {
		p, err := s.deps.Assets.Path(hexSum(row.Sha256))
		if err != nil {
			return nil, ErrRevisionIncomplete
		}
		f, err := os.Open(p)
		if err != nil {
			return nil, ErrRevisionIncomplete
		}
		defer f.Close()
		body, err = io.ReadAll(io.LimitReader(f, int64(row.Size)+1))
		if err != nil {
			return nil, ErrRevisionIncomplete
		}
	}
	if len(body) != int(row.Size) || !bytes.Equal(sumOf(body), row.Sha256) {
		return nil, ErrRevisionIncomplete
	}
	return body, nil
}

func (s *Service) RevisionFile(ctx context.Context, storeID, revisionID uuid.UUID, path string) ([]byte, error) {
	if s.deps.ContentObjects != nil {
		m, err := s.RevisionManifest(ctx, storeID, revisionID)
		if err != nil {
			return nil, err
		}
		for _, entry := range m.Files {
			if entry.Path == path {
				bodies, err := s.readRevisionObjects(ctx, []themedev.Entry{entry})
				sum, _ := hex.DecodeString(entry.SHA256)
				return bodies[[sha256.Size]byte(sum)], err
			}
		}
		return nil, ErrNotFound
	}
	var body []byte
	err := s.inTx(ctx, storeID, func(q *sqlc.Queries) error {
		var err error
		body, err = s.revisionFile(ctx, q, storeID, revisionID, path)
		return err
	})
	return body, err
}

func (s *Service) readRevisionObjects(ctx context.Context, files []themedev.Entry) (map[[sha256.Size]byte][]byte, error) {
	needs := contentNeeds{}
	for _, f := range files {
		sum, err := hex.DecodeString(f.SHA256)
		if err != nil || len(sum) != sha256.Size {
			return nil, ErrRevisionIncomplete
		}
		needs.add(sum, f.Size)
	}
	refs, err := resolveThemeContent(ctx, sqlc.New(s.deps.DB), needs, true)
	if err != nil {
		return nil, err
	}
	return s.readThemeContent(ctx, refs)
}

// Restore validates an immutable snapshot and creates a new unpublished copy.
// A revision's files never change, so it is read and validated with no
// transaction open; the short write transaction checks that it still exists.
func (s *Service) Restore(ctx context.Context, storeID, revisionID uuid.UUID, name string) (Theme, error) {
	ctx = client.WithTenant(ctx, storeID.String())
	mem, err := s.revisionTheme(ctx, storeID, revisionID)
	if err != nil {
		return Theme{}, err
	}
	// A revision was saved before: its setting values are not new.
	validation, err := mem.validate(ctx)
	if err != nil {
		return Theme{}, err
	}
	if issues := settings.WithoutUnchangedSettingIssues(validation, mem.docs, mem.docs); len(issues) > 0 {
		return Theme{}, &InvalidError{Issues: issues}
	}
	if strings.TrimSpace(name) == "" {
		name = "Restored theme"
	}
	if len([]rune(name)) > 100 {
		return Theme{}, &InvalidError{Issues: []themeproto.Issue{{Message: "theme name exceeds 100 characters"}}}
	}
	var restored Theme
	err = s.inTx(ctx, storeID, func(q *sqlc.Queries) error {
		existing, err := q.LockStoreThemes(ctx)
		if err != nil {
			return err
		}
		if len(existing) >= MaxThemesPerStore {
			return ErrLibraryFull
		}
		// Retention may have pruned the revision since it was read.
		if _, err := revisionManifest(ctx, q, storeID, revisionID); err != nil {
			return err
		}
		r, err := q.GetThemeRevision(ctx, revisionID)
		if err != nil {
			return notFound(err)
		}
		created, err := q.CreateTheme(ctx, sqlc.CreateThemeParams{Name: name, Role: "unpublished", StarterRelease: r.StarterRelease, StarterVersion: r.StarterVersion, CatalogEntryID: r.CatalogEntryID, CatalogReleaseID: r.CatalogReleaseID})
		if err != nil {
			return err
		}
		if err = q.CopyRevisionFiles(ctx, sqlc.CopyRevisionFilesParams{ThemeID: created.ID, RevisionID: revisionID}); err != nil {
			return err
		}
		if err := q.RestoreThemePlacements(ctx, sqlc.RestoreThemePlacementsParams{TargetID: created.ID, RevisionID: revisionID}); err != nil {
			return err
		}
		if err = recordRevision(ctx, q, storeID, created.ID, "restore"); err != nil {
			return err
		}
		if err = recordOrigin(ctx, q, storeID, created.ID, r.ThemeID, r.ID); err != nil {
			return err
		}
		restored = s.toTheme(created)
		return nil
	})
	return restored, err
}

// revisionTheme reads a revision's complete files for validation: its manifest
// and document bodies in one read, then content objects or asset files after it.
func (s *Service) revisionTheme(ctx context.Context, storeID, revisionID uuid.UUID) (memTheme, error) {
	mem := memTheme{docs: map[string][]byte{}, assets: map[string]bool{}}
	var manifest themedev.RevisionManifest
	var rows []sqlc.ListThemeRevisionFilesRow
	err := s.readTx(ctx, storeID, func(q *sqlc.Queries) error {
		var err error
		if manifest, err = revisionManifest(ctx, q, storeID, revisionID); err != nil {
			return err
		}
		rows, err = q.ListThemeRevisionFiles(ctx, revisionID)
		return err
	})
	if err != nil {
		return mem, err
	}
	if len(rows) != len(manifest.Files) {
		return mem, ErrRevisionIncomplete
	}
	var canonical map[[sha256.Size]byte][]byte
	if s.deps.ContentObjects != nil {
		if canonical, err = s.readRevisionObjects(ctx, manifest.Files); err != nil {
			return mem, err
		}
	}
	// No per-file database reads: documents arrive in one bounded batch.
	for _, f := range rows {
		if canonical != nil {
			body, ok := canonical[[sha256.Size]byte(f.Sha256)]
			if !ok || int(f.Size) != len(body) {
				return mem, ErrRevisionIncomplete
			}
			if themeproto.IsAsset(f.Path) {
				mem.assets[f.Path] = true
			} else {
				mem.docs[f.Path] = body
			}
			continue
		}
		if themeproto.IsAsset(f.Path) {
			p, err := s.deps.Assets.Path(hexSum(f.Sha256))
			if err != nil {
				return mem, ErrRevisionIncomplete
			}
			file, err := os.Open(p)
			if err != nil {
				return mem, ErrRevisionIncomplete
			}
			data, err := io.ReadAll(io.LimitReader(file, int64(f.Size)+1))
			file.Close()
			if err != nil || len(data) != int(f.Size) || !bytes.Equal(sumOf(data), f.Sha256) {
				return mem, ErrRevisionIncomplete
			}
			mem.assets[f.Path] = true
		} else {
			if len(f.Body) != int(f.Size) || !bytes.Equal(sumOf(f.Body), f.Sha256) {
				return mem, ErrRevisionIncomplete
			}
			mem.docs[f.Path] = f.Body
		}
	}
	return mem, nil
}
