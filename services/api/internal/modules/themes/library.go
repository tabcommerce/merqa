package themes

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"sort"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/starter"
	"tabcommerce.io/themeproto"
	"tabcommerce.io/themeproto/client"
)

// EnsureStarter preserves the theme installed before the first owner claimed the store.
func (s *Service) EnsureStarter(ctx context.Context, id uuid.UUID) (Theme, error) {
	list, err := s.List(ctx, id)
	if err != nil {
		return Theme{}, err
	}
	if len(list) > 0 {
		return list[0], nil
	}
	return s.InstallStarter(ctx, id, "")
}

// EnsureSampleTheme initializes an empty sample store from an operator's
// local theme ZIP. It is an imported theme, never an update of Base.
func (s *Service) EnsureSampleTheme(ctx context.Context, store uuid.UUID, archive string) (Theme, error) {
	if archive == "" {
		return s.EnsureStarter(ctx, store)
	}
	list, err := s.List(ctx, store)
	if err != nil {
		return Theme{}, err
	}
	if len(list) > 0 {
		return list[0], nil
	}
	f, err := os.Open(archive)
	if err != nil {
		return Theme{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return Theme{}, err
	}
	files, _, err := s.validateCatalogZIP(client.WithTenant(ctx, store.String()), f, info.Size())
	if err != nil {
		return Theme{}, err
	}
	for path := range files {
		if err := s.checkMarketFiles(path); err != nil {
			return Theme{}, err
		}
	}
	return s.install(ctx, store, "Sample theme", "", files)
}

// InstallStarter adds the starter theme to a store's library. The first
// theme a store gets becomes its live theme.
func (s *Service) InstallStarter(ctx context.Context, storeID uuid.UUID, name string) (Theme, error) {
	if strings.TrimSpace(name) == "" {
		name = starter.Name
	}
	files, err := s.starterFiles()
	if err != nil {
		return Theme{}, err
	}
	return s.install(ctx, storeID, name, s.deps.Starter.Version, files)
}

type StarterOffer struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// StarterOffer is independent of the remote directory and uses the original
// release, since a merchant can rename a copy or import a theme called Base.
func (s *Service) StarterOffer(ctx context.Context) (*StarterOffer, error) {
	present, err := sqlc.New(s.deps.DB).HasStarterTheme(ctx)
	if err != nil || present {
		return nil, err
	}
	return &StarterOffer{Name: starter.Name, Version: s.deps.Starter.Version}, nil
}

// AddStarter always adds a draft. Only initialization chooses a live theme.
func (s *Service) AddStarter(ctx context.Context, storeID uuid.UUID, name string) (Theme, error) {
	if strings.TrimSpace(name) == "" {
		name = starter.Name
	}
	files, err := s.starterFiles()
	if err != nil {
		return Theme{}, err
	}
	return s.installWithRole(ctx, storeID, name, s.deps.Starter.Version, files, true)
}

// install adds a starter build to a store's library and records the release
// it came from, the base for later theme updates (architecture §4.2).
func (s *Service) install(ctx context.Context, storeID uuid.UUID, name, version string, files map[string][]byte) (Theme, error) {
	return s.installWithRole(ctx, storeID, name, version, files, false)
}

func (s *Service) installWithRole(ctx context.Context, storeID uuid.UUID, name, version string, files map[string][]byte, forceDraft bool) (Theme, error) {
	ctx = client.WithTenant(ctx, storeID.String())
	mem := memTheme{docs: map[string][]byte{}, assets: map[string]bool{}}
	for p, body := range files {
		if themeproto.IsAsset(p) {
			mem.assets[p] = true
		} else {
			mem.docs[p] = body
		}
	}
	validation, err := mem.validate(ctx)
	if err != nil {
		return Theme{}, err
	}
	if len(validation) > 0 {
		return Theme{}, &InvalidError{Issues: validation}
	}
	if err := s.storeAssets(files); err != nil {
		return Theme{}, err
	}

	if err := s.StageFiles(ctx, storeID, files); err != nil {
		return Theme{}, err
	}
	m := manifestOf(files)
	release := starter.Digest(files)

	var created Theme
	err = s.inTx(ctx, storeID, func(q *sqlc.Queries) error {
		existing, err := q.LockStoreThemes(ctx)
		if err != nil {
			return err
		}
		if len(existing) >= MaxThemesPerStore {
			return ErrLibraryFull
		}
		role := "unpublished"
		if !forceDraft {
			role = "main"
			for _, t := range existing {
				if t.Role == "main" {
					role = "unpublished"
					break
				}
			}
		}
		params := sqlc.CreateThemeParams{Name: name, Role: role}
		if version != "" {
			if err := recordRelease(ctx, q, release, version, m); err != nil {
				return err
			}
			params.StarterRelease = release
			params.StarterVersion = pgtype.Text{String: version, Valid: true}
		}
		t, err := q.CreateTheme(ctx, params)
		if err != nil {
			return err
		}
		if err := s.writeFiles(ctx, q, storeID, t.ID, files); err != nil {
			return err
		}
		if err := recordRevision(ctx, q, storeID, t.ID, "install"); err != nil {
			return err
		}
		if role == "main" {
			if err := notifyChanged(ctx, q, t); err != nil {
				return err
			}
		}
		created = s.toTheme(t)
		return nil
	})
	return created, err
}

// storeAssets validates a build's assets and writes them to the asset store.
// Assets are content-addressed, so writing them before the transaction is
// safe: an aborted write leaves only unreferenced bodies for blob collection
// (architecture §4.2).
func (s *Service) storeAssets(files map[string][]byte) error {
	var issues []themeproto.Issue
	for p, body := range files {
		if themeproto.IsAsset(p) {
			issues = append(issues, themeproto.ValidateAsset(p, body)...)
		}
	}
	if len(issues) > 0 {
		return &InvalidError{Issues: issues}
	}
	for p, body := range files {
		if themeproto.IsAsset(p) {
			if err := s.deps.Assets.Put(sha256.Sum256(body), body); err != nil {
				return fmt.Errorf("store asset %s: %w", p, err)
			}
		}
	}
	return nil
}

// confirmAsset checks a public asset file under the shared body lock and
// rewrites it when it is missing and its bytes are available.
func (s *Service) confirmAsset(sum []byte, size int32, body []byte) error {
	if p, err := s.deps.Assets.Path(hexSum(sum)); err == nil {
		if info, err := os.Stat(p); err == nil && info.Size() == int64(size) {
			return nil
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if body == nil || len(body) != int(size) || !bytes.Equal(sumOf(body), sum) {
		return ErrRevisionIncomplete
	}
	return s.deps.Assets.Put([sha256.Size]byte(sum), body)
}

// recordRelease records a starter build's release the first time it is used;
// the manifest is written with the row, once, and never changed.
func recordRelease(ctx context.Context, q *sqlc.Queries, digest []byte, version string, m manifest) error {
	recorded, err := q.InsertStarterRelease(ctx, sqlc.InsertStarterReleaseParams{Digest: digest, Version: version})
	if err != nil {
		return err
	}
	if recorded != 0 {
		if err := q.InsertStarterReleaseFiles(ctx, sqlc.InsertStarterReleaseFilesParams{Digest: digest, Paths: m.paths, Sha256s: m.sums, Sizes: m.sizes}); err != nil {
			return err
		}
	}
	return nil
}

// writeFiles stores a theme's files: document blobs and manifest rows.
func (s *Service) writeFiles(ctx context.Context, q *sqlc.Queries, storeID, themeID uuid.UUID, files map[string][]byte) error {
	return s.writeManifest(ctx, q, storeID, themeID, manifestOf(files), files)
}

// writeManifest stores the bodies of the manifest's documents (from docs) and
// upserts its rows, in one batch each. Asset bodies must already be in the
// asset store.
func (s *Service) writeManifest(ctx context.Context, q *sqlc.Queries, storeID, themeID uuid.UUID, m manifest, docs map[string][]byte) error {
	if s.deps.ContentObjects != nil {
		needs := contentNeeds{}
		for i, sum := range m.sums {
			needs.add(sum, int64(m.sizes[i]))
		}
		if _, err := resolveThemeContent(ctx, q, needs, false); err != nil {
			return err
		}
		// Under the shared body lock GC cannot remove a public asset any more;
		// one removed after it was staged is put back from the bytes at hand.
		for i, p := range m.paths {
			if themeproto.IsAsset(p) {
				if err := s.confirmAsset(m.sums[i], m.sizes[i], docs[p]); err != nil {
					return err
				}
			}
		}
		if err := q.UpsertThemeFiles(ctx, sqlc.UpsertThemeFilesParams{ThemeID: themeID, Paths: m.paths, Sha256s: m.sums, Sizes: m.sizes}); err != nil {
			return err
		}
		return indexThemeDocuments(ctx, q, docs)
	}
	if err := s.writeDatabaseBodies(ctx, q, m, docs); err != nil {
		return err
	}
	return q.UpsertThemeFiles(ctx, sqlc.UpsertThemeFilesParams{ThemeID: themeID, Paths: m.paths, Sha256s: m.sums, Sizes: m.sizes})
}

// Both installed themes and official release manifests pin these bodies.
// Bound pgx's bytea array encoding buffer independently of the theme size.
func (s *Service) writeDatabaseBodies(ctx context.Context, q *sqlc.Queries, m manifest, docs map[string][]byte) error {
	var sums, bodies [][]byte
	for i, p := range m.paths {
		if themeproto.IsAsset(p) {
			path, err := s.deps.Assets.Path(hexSum(m.sums[i]))
			if err != nil {
				return ErrRevisionIncomplete
			}
			file, err := os.Open(path)
			if err != nil {
				return ErrRevisionIncomplete
			}
			hash := sha256.New()
			n, err := io.Copy(hash, io.LimitReader(file, int64(m.sizes[i])+1))
			file.Close()
			if err != nil || n != int64(m.sizes[i]) || !bytes.Equal(hash.Sum(nil), m.sums[i]) {
				return ErrRevisionIncomplete
			}
			continue
		}
		sums = append(sums, m.sums[i])
		bodies = append(bodies, docs[p])
	}
	for len(bodies) > 0 {
		n, size := 0, 0
		for n < len(bodies) && size < 1<<20 {
			size += len(bodies[n])
			n++
		}
		if err := q.InsertBlobs(ctx, sqlc.InsertBlobsParams{Sha256s: sums[:n], Bodies: bodies[:n]}); err != nil {
			return err
		}
		sums, bodies = sums[n:], bodies[n:]
	}
	return nil
}

// manifest is a file set as sorted paths with each file's sha256 and size.
type manifest struct {
	paths []string
	sums  [][]byte
	sizes []int32
}

func manifestOf(files map[string][]byte) manifest {
	m := manifest{paths: make([]string, 0, len(files))}
	for p := range files {
		m.paths = append(m.paths, p)
	}
	sort.Strings(m.paths)
	for _, p := range m.paths {
		m.sums = append(m.sums, sumOf(files[p]))
		m.sizes = append(m.sizes, int32(len(files[p])))
	}
	return m
}

// Copy duplicates a theme's manifest; file bodies are shared by hash.
func (s *Service) Copy(ctx context.Context, storeID, themeID uuid.UUID, name string) (Theme, error) {
	var created Theme
	err := s.inTx(ctx, storeID, func(q *sqlc.Queries) error {
		existing, err := q.LockStoreThemes(ctx)
		if err != nil {
			return err
		}
		var source *sqlc.Theme
		for i := range existing {
			if existing[i].ID == themeID {
				source = &existing[i]
			}
		}
		if source == nil {
			return ErrNotFound
		}
		if len(existing) >= MaxThemesPerStore {
			return ErrLibraryFull
		}
		if strings.TrimSpace(name) == "" {
			name = derivedName("Copy of ", source.Name)
		}
		t, err := q.CreateTheme(ctx, sqlc.CreateThemeParams{Name: name, Role: "unpublished",
			StarterRelease: source.StarterRelease, StarterVersion: source.StarterVersion, CatalogEntryID: source.CatalogEntryID, CatalogReleaseID: source.CatalogReleaseID})
		if err != nil {
			return err
		}
		if err := q.CopyThemeFiles(ctx, sqlc.CopyThemeFilesParams{ToThemeID: t.ID, FromThemeID: themeID}); err != nil {
			return err
		}
		if err := q.CopyThemePlacements(ctx, sqlc.CopyThemePlacementsParams{TargetID: t.ID, SourceID: themeID}); err != nil {
			return err
		}
		if err := recordRevision(ctx, q, storeID, t.ID, "copy"); err != nil {
			return err
		}
		if err = recordOrigin(ctx, q, storeID, t.ID, themeID, uuid.Nil); err != nil {
			return err
		}
		created = s.toTheme(t)
		return nil
	})
	return created, err
}

func (s *Service) Rename(ctx context.Context, storeID, themeID uuid.UUID, name string) (Theme, error) {
	t, err := sqlc.New(s.deps.DB).RenameTheme(ctx, sqlc.RenameThemeParams{ID: themeID, Name: name})
	if err != nil {
		return Theme{}, notFound(err)
	}
	return s.toTheme(t), nil
}

type DeleteReview struct {
	Version       int64
	Role          string
	CurrentMainID uuid.UUID
	ScheduleID    uuid.UUID
}

func (s *Service) DeletionReview(ctx context.Context, storeID, themeID uuid.UUID) (DeleteReview, error) {
	return readDeleteReview(ctx, sqlc.New(s.deps.DB), storeID, themeID)
}

func readDeleteReview(ctx context.Context, q *sqlc.Queries, storeID, themeID uuid.UUID) (DeleteReview, error) {
	r, err := q.GetThemeDeletionReview(ctx, themeID)
	if err != nil {
		return DeleteReview{}, notFound(err)
	}
	return DeleteReview{Version: r.Version, Role: r.Role, CurrentMainID: r.CurrentMainID, ScheduleID: r.ScheduleID}, nil
}

func (s *Service) Delete(ctx context.Context, storeID, themeID uuid.UUID) error {
	return s.DeleteReviewed(ctx, storeID, themeID, 0, uuid.Nil)
}

// DeleteReviewed cancels the exact pending intent, releases its previous
// publication pin, and deletes the draft in the same store transaction.
func (s *Service) DeleteReviewed(ctx context.Context, storeID, themeID uuid.UUID, version int64, scheduleID uuid.UUID) error {
	return s.inTx(ctx, storeID, func(q *sqlc.Queries) error {
		r, err := readDeleteReview(ctx, q, storeID, themeID)
		if err != nil {
			return err
		}
		if r.Role == "main" {
			return ErrDeleteMain
		}
		if version != 0 && r.Version != version {
			return ErrPublicationChanged
		}
		if r.ScheduleID != uuid.Nil && scheduleID == uuid.Nil {
			return ErrPublicationPinned
		}
		if scheduleID != r.ScheduleID || (scheduleID != uuid.Nil && version == 0) {
			return ErrPublicationChanged
		}
		if scheduleID != uuid.Nil {
			if _, err := q.CancelThemeSchedule(ctx, scheduleID); err != nil {
				return err
			}
		}
		if err := q.ReleasePreviousThemePin(ctx, themeID); err != nil {
			return err
		}
		_, err = q.DeleteTheme(ctx, themeID)
		return err
	})
}

// derivedName names a theme made from another within the 100-character
// limit, cutting whole characters.
func derivedName(prefix, name string) string {
	r := []rune(prefix + name)
	if len(r) > 100 {
		r = r[:100]
	}
	return string(r)
}
