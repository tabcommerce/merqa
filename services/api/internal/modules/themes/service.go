// Package themes is the theme library (architecture §4.2): install the
// starter, copy, rename, delete, publish, and save files with per-file
// compare-and-swap. Every write is one PostgreSQL transaction and every
// saved theme passes engine validation, so the library only ever holds
// renderable themes.
package themes

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/modules/themecatalog"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/starter"
	"tabcommerce.io/themeproto"
	"tabcommerce.io/themeproto/client"
	"tabcommerce.io/themeproto/refs"
)

// MaxThemesPerStore is the theme library size (architecture §4.2).
const MaxThemesPerStore = 20

type Deps struct {
	// DevelopmentEnabled allows ZIP import, code editing and the theme CLI.
	DevelopmentEnabled bool
	DB                 *pgxpool.Pool
	Assets             assetstore.Dir
	ContentObjects     *assetstore.ThemeObjects
	MirrorObjects      *assetstore.ThemeObjects
	SnapshotObjects    *assetstore.ThemeObjects
	CatalogEnabled     bool
	Catalog            *themecatalog.Service
	// SnapshotsEnabled: this deployment captures desktop previews of store themes.
	SnapshotsEnabled bool

	// Starter is the build this process installs and offers as the update
	// to themes from other builds; empty means the embedded starter.
	Starter Starter

	// MarketOverrides lets merchants write market override files
	// (packages/contracts/theme-market-overrides.md "Editions"); set by the
	// EE registration.
	MarketOverrides bool
}

// Starter is one starter build: its display version and files.
type Starter struct {
	Version string
	Files   map[string][]byte
}

type Service struct {
	writeTx     pgx.Tx
	exportLimit int64
	deps        Deps
	digest      []byte // of deps.Starter, its release identity
}

func New(deps Deps) *Service {
	s := &Service{exportLimit: maxExportBytes, deps: deps}
	if deps.Starter.Files == nil {
		s.deps.Starter.Version = starter.Version
		s.digest = starter.CurrentDigest()
	} else {
		s.digest = starter.Digest(deps.Starter.Files)
	}
	return s
}

func (s *Service) starterFiles() (map[string][]byte, error) {
	if files := s.deps.Starter.Files; files != nil {
		return files, nil
	}
	return starter.Files()
}

type Theme struct {
	ID        uuid.UUID
	Name      string
	Role      string
	Version   int64
	CreatedAt time.Time
	UpdatedAt time.Time
	// StarterVersion is the starter release the theme came from; empty when
	// it has no lineage. UpdateVersion is set when the current starter is a
	// different release the theme can be updated to.
	StarterVersion  string
	UpdateVersion   string
	CatalogSource   *CatalogSource
	SnapshotState   string
	SnapshotVersion int64
	HasSnapshot     bool
}

type File struct {
	Path   string
	SHA256 string
	Size   int
}

// Document is a non-asset file body with its hash, as the editor reads it.
type Document struct {
	Path    string
	SHA256  string
	Content []byte
}

var (
	ErrStoreExited = errors.New("the store is disconnecting or disconnected")
	ErrNotFound    = errors.New("theme not found")
	ErrLibraryFull = fmt.Errorf("a store holds at most %d themes", MaxThemesPerStore)
	ErrDeleteMain  = errors.New("the live theme cannot be deleted; publish another theme first")
)

// FileConflict reports a file whose current hash is not what the caller
// last read. Current is empty when the file does not exist.
type FileConflict struct {
	Path     string
	Expected string
	Current  string
}

// ConflictError is a save rejected because files changed underneath the
// editor (another tab, another user).
type ConflictError struct {
	Files []FileConflict
}

func (e *ConflictError) Error() string {
	return fmt.Sprintf("%d file(s) changed since they were loaded", len(e.Files))
}

// PublishConflictError is a publish whose expected live theme is stale.
type PublishConflictError struct {
	CurrentMain *uuid.UUID
}

func (e *PublishConflictError) Error() string {
	return "the live theme changed since the library was loaded"
}

// InvalidError lists why a theme cannot be saved.
type InvalidError struct {
	Issues []themeproto.Issue
}

func (e *InvalidError) Error() string {
	return fmt.Sprintf("the theme has %d problem(s)", len(e.Issues))
}

func (s *Service) toTheme(t sqlc.Theme) Theme {
	out := Theme{ID: t.ID, Name: t.Name, Role: t.Role, Version: t.Version, CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt}
	if t.StarterVersion.Valid {
		out.StarterVersion = t.StarterVersion.String
		if !bytes.Equal(t.StarterRelease, s.digest) {
			out.UpdateVersion = s.deps.Starter.Version
		}
	}
	return out
}

func hexSum(sum []byte) string { return hex.EncodeToString(sum) }

func sumOf(body []byte) []byte {
	s := sha256.Sum256(body)
	return s[:]
}

func notFound(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

func (s *Service) inTx(ctx context.Context, storeID uuid.UUID, fn func(q *sqlc.Queries) error) error {
	begin := s.deps.DB.Begin
	if s.writeTx != nil {
		begin = s.writeTx.Begin
	}
	tx, err := begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after commit
	q := sqlc.New(tx)
	if _, err := q.LockThemeStore(ctx); err != nil {
		return notFound(err)
	}
	state, err := q.GetStoreExit(ctx)
	if err != nil {
		return err
	}
	if state.Phase != "connected" {
		return ErrStoreExited
	}
	if err = q.LockThemeBodiesForWrite(ctx); err != nil {
		return err
	}

	if err := fn(sqlc.New(tx)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// readTx runs read-only theme reads in one consistent snapshot without the
// store row lock or the body advisory lock, so they never wait for writers.
func (s *Service) readTx(ctx context.Context, storeID uuid.UUID, fn func(q *sqlc.Queries) error) error {
	tx, err := s.deps.DB.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // read-only
	q := sqlc.New(tx)
	state, err := q.GetStoreExit(ctx)
	if err != nil {
		return notFound(err)
	}
	if state.Phase != "connected" {
		return ErrStoreExited
	}
	return fn(q)
}

// themeSnapshot is one version of a theme read without locks: its row, its
// manifest and its document bodies. A writer that validated a snapshot
// compares the version under the theme row lock before writing.
type themeSnapshot struct {
	theme sqlc.Theme
	files []sqlc.ListThemeFilesRow
	docs  map[string][]byte
}

// PreviewRefs resolves exactly the settings read by the initial preview URL (/),
// including layout groups and blocks. Share links read their pinned revision.
func (s *Service) PreviewRefs(ctx context.Context, storeID, themeID, revisionID uuid.UUID) ([]refs.Ref, error) {
	if revisionID != uuid.Nil {
		mem, err := s.revisionTheme(ctx, storeID, revisionID)
		if err != nil {
			return nil, err
		}
		return previewRefs(ctx, mem)
	}
	snap, err := s.snapshot(ctx, storeID, themeID)
	if err != nil {
		return nil, err
	}
	return previewRefs(ctx, memTheme{docs: snap.docs})
}

// snapshot reads a theme in one consistent read and its content objects after
// that read ends, so no transaction is open during object storage reads.
func (s *Service) snapshot(ctx context.Context, storeID, themeID uuid.UUID) (themeSnapshot, error) {
	snap := themeSnapshot{docs: map[string][]byte{}}
	var refs []assetstore.ThemeObjectRef
	err := s.readTx(ctx, storeID, func(q *sqlc.Queries) error {
		var err error
		if snap.theme, err = q.GetTheme(ctx, themeID); err != nil {
			return notFound(err)
		}
		if snap.files, err = q.ListThemeFiles(ctx, themeID); err != nil {
			return err
		}
		if s.deps.ContentObjects != nil {
			needs := contentNeeds{}
			for _, f := range snap.files {
				if !themeproto.IsAsset(f.Path) {
					needs.add(f.Sha256, int64(f.Size))
				}
			}
			refs, err = resolveThemeContent(ctx, q, needs, false)
			return err
		}
		docs, err := q.ListThemeDocuments(ctx, themeID)
		for _, d := range docs {
			snap.docs[d.Path] = d.Body
		}
		return err
	})
	if err != nil || s.deps.ContentObjects == nil {
		return snap, err
	}
	bodies, err := s.readThemeContent(ctx, refs)
	if err != nil {
		return snap, err
	}
	for _, f := range snap.files {
		if !themeproto.IsAsset(f.Path) {
			snap.docs[f.Path] = bodies[[sha256.Size]byte(f.Sha256)]
		}
	}
	return snap, nil
}

// notifyChanged announces a new live theme or version to every Storefront
// instance; PostgreSQL delivers it on commit (architecture §4.5).
func notifyChanged(ctx context.Context, q *sqlc.Queries, t sqlc.Theme) error {
	storeID, err := q.InstanceID(ctx)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(map[string]any{"store_id": storeID, "theme_id": t.ID, "version": t.Version})
	if err != nil {
		return err
	}
	return q.NotifyThemeChanged(ctx, string(payload))
}

func (s *Service) List(ctx context.Context, storeID uuid.UUID) ([]Theme, error) {
	return s.list(ctx, storeID, false)
}

// Library adds signed update offers only on the merchant library page.
// Developer clients and internal reads never refresh the remote directory.
func (s *Service) Library(ctx context.Context, storeID uuid.UUID) ([]Theme, error) {
	return s.list(ctx, storeID, s.CatalogAvailable(storeID))
}

func (s *Service) list(ctx context.Context, storeID uuid.UUID, offers bool) ([]Theme, error) {
	q := sqlc.New(s.deps.DB)
	rows, err := q.ListThemes(ctx)
	if err != nil {
		return nil, err
	}
	sources, err := q.StoreThemeCatalogSources(ctx, sqlc.StoreThemeCatalogSourcesParams{})
	if err != nil {
		return nil, err
	}
	snapshots, err := q.ListStoreThemeSnapshots(ctx)
	if err != nil {
		return nil, err
	}
	if len(sources) > 0 && offers {
		s.directoryOffers(ctx, sources)
	}
	byTheme := map[uuid.UUID]sqlc.StoreThemeCatalogSourcesRow{}
	for _, src := range sources {
		byTheme[src.ThemeID] = src
	}
	snapByTheme := map[uuid.UUID]sqlc.ListStoreThemeSnapshotsRow{}
	for _, snap := range snapshots {
		snapByTheme[snap.ThemeID] = snap
	}
	out := make([]Theme, 0, len(rows))
	for _, row := range rows {
		th := applyCatalogSource(s.toTheme(row), byTheme[row.ID], offers)
		if snap, ok := snapByTheme[row.ID]; ok {
			th = s.snapshotMeta(th, snap.ObjectID.Valid, snap.State, snap.CapturedVersion)
		}
		out = append(out, th)
	}
	return out, nil
}

func (s *Service) Get(ctx context.Context, storeID, themeID uuid.UUID) (Theme, []File, error) {
	q := sqlc.New(s.deps.DB)
	t, err := q.GetTheme(ctx, themeID)
	if err != nil {
		return Theme{}, nil, notFound(err)
	}
	rows, err := q.ListThemeFiles(ctx, themeID)
	if err != nil {
		return Theme{}, nil, err
	}
	files := make([]File, 0, len(rows))
	for _, row := range rows {
		files = append(files, File{Path: row.Path, SHA256: hexSum(row.Sha256), Size: int(row.Size)})
	}
	src, err := catalogSource(ctx, q, storeID, themeID)
	if err != nil {
		return Theme{}, nil, err
	}
	if src.EntryID != uuid.Nil && s.CatalogAvailable(storeID) {
		sources := []sqlc.StoreThemeCatalogSourcesRow{src}
		s.directoryOffers(ctx, sources)
		src = sources[0]
	}
	th := applyCatalogSource(s.toTheme(t), src, false)
	if snap, err := q.GetThemeSnapshot(ctx, themeID); err == nil {
		th = s.snapshotMeta(th, snap.ObjectID.Valid && len(snap.Sha256) == sha256.Size, snap.State, snap.CapturedVersion)
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return Theme{}, nil, err
	}
	return th, files, nil
}

// Documents returns a theme's non-asset files with their hashes.
func (s *Service) Documents(ctx context.Context, storeID, themeID uuid.UUID) (Theme, []Document, error) {
	q := sqlc.New(s.deps.DB)
	t, err := q.GetTheme(ctx, themeID)
	if err != nil {
		return Theme{}, nil, notFound(err)
	}
	if s.deps.ContentObjects != nil {
		docs, err := s.canonicalDocuments(ctx, q, storeID, themeID, t.Version)
		return s.toTheme(t), docs, err
	}
	rows, err := q.ListThemeDocuments(ctx, themeID)
	if err != nil {
		return Theme{}, nil, err
	}
	docs := make([]Document, 0, len(rows))
	for _, row := range rows {
		docs = append(docs, Document{Path: row.Path, SHA256: hexSum(row.Sha256), Content: row.Body})
	}
	return s.toTheme(t), docs, nil
}

// DevelopmentEnabled reports the deployment capability gate.
func (s *Service) DevelopmentEnabled() bool { return s.deps.DevelopmentEnabled }

func (s *Service) CatalogAvailable(_ uuid.UUID) bool {
	return s.deps.CatalogEnabled && s.deps.Catalog != nil
}

func (s *Service) canonicalDocuments(ctx context.Context, q *sqlc.Queries, storeID, themeID uuid.UUID, version int64) ([]Document, error) {
	rows, err := q.CanonicalCurrentThemeFiles(ctx, sqlc.CanonicalCurrentThemeFilesParams{ThemeID: themeID, ThemeVersion: version})
	if err != nil {
		return nil, err
	}
	needs := contentNeeds{}
	for _, row := range rows {
		if !themeproto.IsAsset(row.Path) {
			needs.add(row.Sha256, int64(row.Size))
		}
	}
	refs, err := resolveThemeContent(ctx, q, needs, false)
	if err != nil {
		return nil, err
	}
	bodies, err := s.readThemeContent(ctx, refs)
	if err != nil {
		return nil, err
	}
	docs := make([]Document, 0, len(rows))
	for _, row := range rows {
		if !themeproto.IsAsset(row.Path) {
			docs = append(docs, Document{Path: row.Path, SHA256: hexSum(row.Sha256), Content: bodies[[sha256.Size]byte(row.Sha256)]})
		}
	}
	return docs, nil
}

// LocalEdit builds one sample document. Only resource IDs, allocated by the
// catalog transaction, may change between validation and commit.
type LocalEdit func([]byte) (map[string]any, error)

// PrepareLocal validates the sample against the installed Base before taking
// any catalog locks. The returned commit rechecks the validated theme version.
func (s Service) PrepareLocal(ctx context.Context, store, id uuid.UUID, edits map[string]LocalEdit) (func(pgx.Tx) error, error) {
	if s.writerObjects() != nil {
		return nil, errors.New("initial theme edits require local storage")
	}
	_, files, err := s.Documents(ctx, store, id)
	if err != nil {
		return nil, err
	}
	docs := map[string]map[string]any{}
	var changes []Change
	for _, f := range files {
		edit, ok := edits[f.Path]
		if !ok {
			continue
		}
		doc, err := edit(f.Content)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f.Path, err)
		}
		docs[f.Path] = doc
		body, err := json.Marshal(doc)
		if err != nil {
			return nil, err
		}
		changes = append(changes, Change{Path: f.Path, Content: body, ExpectedSHA256: f.SHA256})
	}
	if len(changes) != len(edits) {
		return nil, errors.New("missing Base file")
	}
	c, err := s.saveCandidate(client.WithTenant(ctx, store.String()), store, id, changes, nil)
	if err != nil {
		return nil, err
	}
	return func(tx pgx.Tx) error {
		for path, doc := range docs {
			body, err := json.Marshal(doc)
			if err != nil {
				return err
			}
			c.mem.docs[path] = body
			c.written[path] = body
		}
		s.writeTx = tx
		_, _, err := s.commitSave(ctx, store, id, "save", c)
		return err
	}, nil
}
