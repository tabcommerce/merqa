package themes

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/themedev"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/fsync"
	"tabcommerce.io/themeproto/client"
)

var (
	ErrUploadInvalid       = errors.New("invalid upload manifest or body")
	ErrDevelopmentDisabled = errors.New("custom theme development is unavailable")
	ErrUploadIncomplete    = errors.New("upload has missing or corrupt content")
	ErrUploadConflict      = errors.New("upload identity or target revision changed")
	ErrUploadClosed        = errors.New("upload is expired or closed")
	ErrUploadQuota         = errors.New("at most two active uploads are allowed per store")
	ErrUploadBusy          = errors.New("other theme uploads are being processed; try again in a moment")
)

type PrepareUpload struct {
	OperationID     uuid.UUID        `json:"operation_id"`
	ThemeID         uuid.UUID        `json:"theme_id,omitempty"`
	BaseRevisionID  uuid.UUID        `json:"base_revision_id,omitempty"`
	Digest          string           `json:"digest"`
	Files           []themedev.Entry `json:"files"`
	Runtime         themedev.Runtime `json:"runtime"`
	UnpublishedName string           `json:"unpublished_name,omitempty" maxLength:"100"`
}

type Upload struct {
	OperationID   string           `json:"operation_id"`
	TargetThemeID string           `json:"target_theme_id"`
	State         string           `json:"state"`
	Digest        string           `json:"digest"`
	Missing       []themedev.Entry `json:"missing"`
	RevisionID    string           `json:"revision_id,omitempty"`
	Version       int64            `json:"version,omitempty"`
	ExpiresAt     time.Time        `json:"expires_at"`
}

func uploadDTO(u sqlc.ThemeUpload, files []sqlc.ThemeUploadFile) Upload {
	target := u.TargetThemeID
	if u.ProposedThemeID.Valid {
		target = u.ProposedThemeID
	}
	out := Upload{OperationID: u.ID.String(), TargetThemeID: uuid.UUID(target.Bytes).String(), State: u.State, Digest: hexSum(u.Digest), Missing: []themedev.Entry{}, ExpiresAt: u.ExpiresAt}
	if (out.State == "prepared" || out.State == "transferring") && !time.Now().Before(u.ExpiresAt) {
		out.State = "expired"
	}
	if u.RevisionID.Valid {
		out.RevisionID = uuid.UUID(u.RevisionID.Bytes).String()
		out.Version = u.CommittedVersion.Int64
	}
	for _, f := range files {
		if !f.Ready {
			out.Missing = append(out.Missing, themedev.Entry{Path: f.Path, Kind: themedev.Kind(f.Kind), SHA256: hexSum(f.Sha256), Size: int64(f.Size)})
		}
	}
	return out
}
func uploadOpen(u sqlc.ThemeUpload) error {
	if !time.Now().Before(u.ExpiresAt) || (u.State != "prepared" && u.State != "transferring") {
		return ErrUploadClosed
	}
	return nil
}

func (s *Service) PrepareUpload(ctx context.Context, store uuid.UUID, req PrepareUpload) (Upload, error) {
	if !s.deps.DevelopmentEnabled {
		return Upload{}, ErrDevelopmentDisabled
	}
	if err := themedev.CheckRuntime(req.Runtime); err != nil {
		return Upload{}, fmt.Errorf("%w: %v", ErrUploadInvalid, err)
	}
	digest, err := themedev.Digest(req.Files)
	newTheme := req.UnpublishedName != ""
	req.UnpublishedName = strings.TrimSpace(req.UnpublishedName)
	validTarget := req.ThemeID != uuid.Nil && req.BaseRevisionID != uuid.Nil && !newTheme
	if newTheme {
		validTarget = req.ThemeID == uuid.Nil && req.BaseRevisionID == uuid.Nil && req.UnpublishedName != "" && utf8.RuneCountInString(req.UnpublishedName) <= 100
	}
	if err != nil || digest != req.Digest || req.OperationID == uuid.Nil || !validTarget || len(req.Files) == 0 {
		return Upload{}, ErrUploadInvalid
	}
	for _, f := range req.Files {
		if err := s.checkMarketFiles(f.Path); err != nil {
			return Upload{}, err
		}
	}
	req.Files = slices.Clone(req.Files)
	slices.SortFunc(req.Files, func(a, b themedev.Entry) int { return strings.Compare(a.Path, b.Path) })
	encoded, _ := json.Marshal(req)
	requestHash := sumOf(encoded)
	var out Upload
	err = s.inTx(ctx, store, func(q *sqlc.Queries) error {
		old, e := q.GetThemeUpload(ctx, req.OperationID)
		if e == nil {
			if !bytes.Equal(old.RequestHash, requestHash) {
				return ErrUploadConflict
			}
			files, e := q.ThemeUploadFiles(ctx, req.OperationID)
			out = uploadDTO(old, files)
			return e
		}
		if !errors.Is(e, pgx.ErrNoRows) {
			return e
		}
		count, e := q.CountActiveThemeUploads(ctx)
		if e != nil {
			return e
		}
		if count >= 2 {
			return ErrUploadQuota
		}
		all, e := q.LockStoreThemes(ctx)
		if e != nil {
			return e
		}
		sum, _ := hex.DecodeString(req.Digest)
		var operation sqlc.ThemeUpload
		if newTheme {
			if len(all) >= MaxThemesPerStore {
				return ErrLibraryFull
			}
			operation, e = q.CreateUnpublishedThemeUpload(ctx, sqlc.CreateUnpublishedThemeUploadParams{ID: req.OperationID,
				UnpublishedName: pgtype.Text{String: req.UnpublishedName, Valid: true}, Digest: sum, RequestHash: requestHash})
			if e != nil {
				return e
			}
		} else {
			var source *sqlc.Theme
			for i := range all {
				if all[i].ID == req.ThemeID {
					source = &all[i]
				}
			}
			if source == nil {
				return ErrNotFound
			}
			revision, e := q.GetThemeRevision(ctx, req.BaseRevisionID)
			if e != nil {
				return notFound(e)
			}
			if revision.ThemeID != source.ID || revision.ThemeVersion != source.Version {
				return ErrUploadConflict
			}
			target := *source
			if source.Role == "main" {
				if len(all) >= MaxThemesPerStore {
					return ErrLibraryFull
				}
				target, e = q.CreateTheme(ctx, sqlc.CreateThemeParams{Name: derivedName("Development of ", source.Name), Role: "unpublished", StarterRelease: source.StarterRelease, StarterVersion: source.StarterVersion, CatalogEntryID: source.CatalogEntryID, CatalogReleaseID: source.CatalogReleaseID})
				if e != nil {
					return e
				}
				if e = q.CopyRevisionFiles(ctx, sqlc.CopyRevisionFilesParams{ThemeID: target.ID, RevisionID: revision.ID}); e != nil {
					return e
				}
				if err := q.RestoreThemePlacements(ctx, sqlc.RestoreThemePlacementsParams{TargetID: target.ID, RevisionID: revision.ID}); err != nil {
					return err
				}
				if e = recordRevision(ctx, q, store, target.ID, "copy"); e != nil {
					return e
				}
				if e = recordOrigin(ctx, q, store, target.ID, source.ID, revision.ID); e != nil {
					return e
				}
			}
			operation, e = q.CreateThemeUpload(ctx, sqlc.CreateThemeUploadParams{ID: req.OperationID, SourceThemeID: catalogUUID(source.ID), TargetThemeID: catalogUUID(target.ID), BaseRevisionID: catalogUUID(revision.ID), TargetBaseVersion: pgtype.Int8{Int64: target.Version, Valid: true}, Digest: sum, RequestHash: requestHash})
			if e != nil {
				return e
			}
		}
		hashes := make([][]byte, 0, len(req.Files))
		for _, f := range req.Files {
			hash, _ := hex.DecodeString(f.SHA256)
			hashes = append(hashes, hash)
		}
		owned, e := q.OwnedThemeHashes(ctx, hashes)
		if e != nil {
			return e
		}
		known := map[string]int32{}
		for _, f := range owned {
			known[fmt.Sprintf("%s:%t", hexSum(f.Sha256), f.Asset)] = f.Size
		}
		batch := sqlc.InsertThemeUploadFilesParams{OperationID: req.OperationID}
		for _, f := range req.Files {
			sum, _ := hex.DecodeString(f.SHA256)
			size, exists := known[fmt.Sprintf("%s:%t", f.SHA256, f.Kind == themedev.Asset)]
			batch.Paths = append(batch.Paths, f.Path)
			batch.Kinds = append(batch.Kinds, string(f.Kind))
			batch.Hashes = append(batch.Hashes, sum)
			batch.Sizes = append(batch.Sizes, int32(f.Size))
			batch.Ready = append(batch.Ready, exists && int64(size) == f.Size)
		}
		if e = q.InsertThemeUploadFiles(ctx, batch); e != nil {
			return e
		}
		files, e := q.ThemeUploadFiles(ctx, req.OperationID)
		out = uploadDTO(operation, files)
		return e
	})
	return out, err
}

func (s *Service) UploadStatus(ctx context.Context, store, operation uuid.UUID) (Upload, error) {
	var out Upload
	err := s.readTx(ctx, store, func(q *sqlc.Queries) error {
		u, e := q.GetThemeUpload(ctx, operation)
		if e != nil {
			return notFound(e)
		}
		files, e := q.ThemeUploadFiles(ctx, operation)
		out = uploadDTO(u, files)
		return e
	})
	return out, err
}
func (s *Service) AbortUpload(ctx context.Context, store, operation uuid.UUID) (Upload, error) {
	var out Upload
	err := s.inTx(ctx, store, func(q *sqlc.Queries) error {
		u, e := q.GetThemeUpload(ctx, operation)
		if e != nil {
			return notFound(e)
		}
		if u.State == "prepared" || u.State == "transferring" {
			u, e = q.SetThemeUploadState(ctx, sqlc.SetThemeUploadStateParams{ID: operation, State: "aborted"})
		}
		out = uploadDTO(u, nil)
		return e
	})
	return out, err
}
func (s *Service) stageRoot(store, operation uuid.UUID) string {
	return filepath.Join(filepath.Clean(s.deps.Assets.Root)+".staging", store.String(), operation.String())
}
func (s *Service) stagePut(store, operation uuid.UUID, hash string, body []byte) error {
	root := s.stageRoot(store, operation)
	// The root is outside the public assets tree. Every directory is private,
	// including ancestors newly made for this store and operation.
	for _, dir := range []string{filepath.Clean(s.deps.Assets.Root) + ".staging", filepath.Dir(root), root} {
		if e := os.MkdirAll(dir, 0700); e != nil {
			return e
		}
		if e := os.Chmod(dir, 0700); e != nil {
			return e
		}
	}
	f, e := os.CreateTemp(root, ".upload-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if _, e = f.Write(body); e != nil {
		f.Close()
		return e
	}
	if e = fsync.File(f); e != nil {
		f.Close()
		return e
	}
	if e = f.Close(); e != nil {
		return e
	}
	if e = os.Rename(f.Name(), filepath.Join(root, hash)); e != nil {
		return e
	}
	dir, e := os.Open(root)
	if e != nil {
		return e
	}
	defer dir.Close()
	return fsync.File(dir)
}
func readUploadBody(p string, size int32) ([]byte, error) {
	f, e := os.Open(p)
	if e != nil {
		return nil, ErrUploadIncomplete
	}
	defer f.Close()
	body, e := io.ReadAll(io.LimitReader(f, int64(size)+1))
	if e != nil || len(body) != int(size) {
		return nil, ErrUploadIncomplete
	}
	return body, nil
}
func (s *Service) UploadBlob(ctx context.Context, store, operation uuid.UUID, hash string, body []byte) error {
	if !s.deps.DevelopmentEnabled {
		return ErrDevelopmentDisabled
	}
	if hexSum(sumOf(body)) != hash {
		return ErrUploadIncomplete
	}
	q := sqlc.New(s.deps.DB)
	u, e := q.GetThemeUpload(ctx, operation)
	if e != nil {
		return notFound(e)
	}
	if e = uploadOpen(u); e != nil {
		return e
	}
	files, e := q.ThemeUploadFiles(ctx, operation)
	if e != nil {
		return e
	}
	found := false
	for _, f := range files {
		if hexSum(f.Sha256) == hash {
			found = true
			if int(f.Size) != len(body) {
				return ErrUploadIncomplete
			}
			if e = validateUploadedBody(f.Path, body); e != nil {
				return e
			}
		}
	}
	if !found {
		return ErrNotFound
	}
	if objects := s.writerObjects(); objects != nil {
		if _, _, e := StageObject(ctx, s.deps.DB, store, objects, assetstore.NewThemeObjectRef(assetstore.ThemeFile, body), body); e != nil {
			return e
		}
	}
	if s.deps.ContentObjects == nil {
		if e = s.stagePut(store, operation, hash, body); e != nil {
			return e
		}
	}
	return s.inTx(ctx, store, func(q *sqlc.Queries) error {
		u, e := q.GetThemeUpload(ctx, operation)
		if e != nil {
			return notFound(e)
		}
		if e = uploadOpen(u); e != nil {
			return e
		}
		if e = q.ReadyThemeUploadHash(ctx, sqlc.ReadyThemeUploadHashParams{OperationID: operation, Sha256: sumOf(body)}); e != nil {
			return e
		}
		_, e = q.SetThemeUploadState(ctx, sqlc.SetThemeUploadStateParams{ID: operation, State: "transferring"})
		return e
	})
}
func (s *Service) CommitUpload(ctx context.Context, store, operation uuid.UUID) (result Upload, resultErr error) {
	// The CLI gives the entire HTTP exchange 15 seconds. Leave response time
	// even when admission and commit together consume the processing window.
	ctx, cancel := context.WithTimeoutCause(ctx, 13*time.Second, ErrUploadWorkTimeout)
	defer cancel()
	defer reportUploadTimeout(ctx, &resultErr)
	if !s.deps.DevelopmentEnabled {
		return Upload{}, ErrDevelopmentDisabled
	}
	q := sqlc.New(s.deps.DB)
	u, e := q.GetThemeUpload(ctx, operation)
	if e != nil {
		return Upload{}, notFound(e)
	}
	if u.State == "committed" {
		return s.UploadStatus(ctx, store, operation)
	}
	if e = uploadOpen(u); e != nil {
		return Upload{}, e
	}
	ctx, release, e := s.AdmitUpload(ctx, store)
	if e != nil {
		return Upload{}, e
	}
	defer release()
	rows, e := q.ThemeUploadContent(ctx, sqlc.ThemeUploadContentParams{OperationID: operation, IncludeBodies: s.deps.ContentObjects == nil})
	if e != nil {
		return Upload{}, e
	}
	var canonical map[[sha256.Size]byte][]byte
	if s.deps.ContentObjects != nil {
		needs := contentNeeds{}
		for _, row := range rows {
			if !row.Ready {
				return Upload{}, ErrUploadIncomplete
			}
			needs.add(row.Sha256, int64(row.Size))
		}
		refs, err := resolveThemeContent(ctx, q, needs, true)
		if err != nil {
			return Upload{}, errors.Join(ErrUploadIncomplete, err)
		}
		canonical, err = s.readThemeContent(ctx, refs)
		if err != nil {
			return Upload{}, errors.Join(ErrUploadIncomplete, err)
		}
	}
	files := map[string][]byte{}
	mem := memTheme{docs: map[string][]byte{}, assets: map[string]bool{}}
	entries := []themedev.Entry{}
	for _, f := range rows {
		if !f.Ready {
			return Upload{}, ErrUploadIncomplete
		}
		body := f.Body
		if canonical != nil {
			body = canonical[[sha256.Size]byte(f.Sha256)]
		} else if f.Staged {
			body, e = readUploadBody(filepath.Join(s.stageRoot(store, operation), hexSum(f.Sha256)), f.Size)
		} else if f.Kind == string(themedev.Asset) {
			var p string
			p, e = s.deps.Assets.Path(hexSum(f.Sha256))
			if e == nil {
				body, e = readUploadBody(p, f.Size)
			}
		}
		if e != nil || len(body) != int(f.Size) || !bytes.Equal(sumOf(body), f.Sha256) {
			return Upload{}, ErrUploadIncomplete
		}
		if e = validateUploadedBody(f.Path, body); e != nil {
			return Upload{}, e
		}
		files[f.Path] = body
		entries = append(entries, themedev.Entry{Path: f.Path, Kind: themedev.Kind(f.Kind), SHA256: hexSum(f.Sha256), Size: int64(f.Size)})
		if f.Kind == string(themedev.Asset) {
			mem.assets[f.Path] = true
		} else {
			mem.docs[f.Path] = body
		}
	}
	digest, e := themedev.Digest(entries)
	if e != nil || digest != hexSum(u.Digest) {
		return Upload{}, ErrUploadIncomplete
	}
	ctx = client.WithTenant(ctx, store.String())
	validation, err := mem.validate(ctx)
	if err != nil {
		return Upload{}, err
	}
	if len(validation) > 0 {
		return Upload{}, &InvalidError{Issues: validation}
	}
	// Immutable content is promoted before acquiring commit locks; the active
	// operation pins every ready hash until this transaction establishes refs.
	if e = s.storeAssets(files); e != nil {
		return Upload{}, e
	}
	var out Upload
	var conflict bool
	e = s.inTx(ctx, store, func(q *sqlc.Queries) error {
		current, e := q.GetThemeUpload(ctx, operation)
		if e != nil {
			return notFound(e)
		}
		if current.State == "committed" {
			out = uploadDTO(current, nil)
			return nil
		}
		if e = uploadOpen(current); e != nil {
			return e
		}
		if current.UnpublishedName.Valid {
			library, e := q.LockStoreThemes(ctx)
			if e != nil {
				return e
			}
			if len(library) >= MaxThemesPerStore {
				return ErrLibraryFull
			}
			t, e := q.CreateUploadedUnpublishedTheme(ctx, sqlc.CreateUploadedUnpublishedThemeParams{ID: uuid.UUID(current.ProposedThemeID.Bytes), Name: current.UnpublishedName.String})
			if e != nil {
				return e
			}
			if e = s.writeFiles(ctx, q, store, t.ID, files); e != nil {
				return e
			}
			if e = recordRevision(ctx, q, store, t.ID, "cli"); e != nil {
				return e
			}
			r, e := q.LatestThemeRevision(ctx, t.ID)
			if e != nil {
				return e
			}
			committed, e := q.CompleteUnpublishedThemeUpload(ctx, sqlc.CompleteUnpublishedThemeUploadParams{ID: operation, RevisionID: catalogUUID(r.ID), CommittedVersion: pgtype.Int8{Int64: t.Version, Valid: true}})
			out = uploadDTO(committed, nil)
			return e
		}
		target, e := q.LockTheme(ctx, uuid.UUID(current.TargetThemeID.Bytes))
		if e != nil {
			return notFound(e)
		}
		if target.Role != "unpublished" || target.Version != current.TargetBaseVersion.Int64 {
			conflict = true
			_, e = q.SetThemeUploadState(ctx, sqlc.SetThemeUploadStateParams{ID: operation, State: "conflict"})
			return e
		}
		previous, e := q.LatestThemeRevision(ctx, target.ID)
		if e != nil {
			return e
		}
		revision := previous
		if !bytes.Equal(previous.Digest, current.Digest) {
			if e = q.ReplaceThemeUploadManifest(ctx, target.ID); e != nil {
				return e
			}
			if e = s.writeFiles(ctx, q, store, target.ID, files); e != nil {
				return e
			}
			target, e = q.BumpThemeVersion(ctx, target.ID)
			if e != nil {
				return e
			}
			if e = recordRevision(ctx, q, store, target.ID, "cli"); e != nil {
				return e
			}
			revision, e = q.LatestThemeRevision(ctx, target.ID)
			if e != nil {
				return e
			}
		}
		committed, e := q.CompleteThemeUpload(ctx, sqlc.CompleteThemeUploadParams{ID: operation, RevisionID: pgtype.UUID{Bytes: revision.ID, Valid: true}, CommittedVersion: pgtype.Int8{Int64: target.Version, Valid: true}})
		out = uploadDTO(committed, nil)
		return e
	})
	if e == nil && conflict {
		e = ErrUploadConflict
	}
	return out, e
}
