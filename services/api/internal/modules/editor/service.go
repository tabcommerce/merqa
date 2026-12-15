// Package editor serves the theme editor (architecture §4.3, §4.4): the
// editing context (documents and schemas) and preview sessions, whose
// overlay carries unsaved documents to the preview origin.
package editor

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/modules/themes"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/themeeditor"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/config"
	"tabcommerce.io/themeproto"
	"tabcommerce.io/themeproto/client"
	"tabcommerce.io/themeproto/settings"
)

const (
	editorSessionTTL = 2 * time.Hour
	linkSessionTTL   = 7 * 24 * time.Hour
	// Overlay limits (themeeditor): the documents of one template plus its
	// groups and settings fit comfortably.
	MaxOverlayFiles     = themeeditor.MaxOverlayFiles
	MaxOverlayFileBytes = themeeditor.MaxOverlayFileBytes
	MaxOverlayBytes     = themeeditor.MaxOverlayBytes
)

type Deps struct {
	DB             *pgxpool.Pool
	OverlayObjects *assetstore.ThemeObjects
	// AcquireSample runs after the session commits, never under a theme lock.
	AcquireSample func(ctx context.Context, storeID, themeID, revisionID, sessionID uuid.UUID) error
	// Documents reads a theme's documents (themes.Service.Documents).
	Documents func(ctx context.Context, storeID, themeID uuid.UUID) (themes.Theme, []themes.Document, error)
	// PreviewOrigin is the preview origin or a pattern with a {token} placeholder,
	// e.g. "https://{token}.preview.example.net".
	PreviewOrigin string
	Now           func() time.Time
	// MarketOverrides lets overlays carry market override files (themes.Deps).
	MarketOverrides bool
}

type Service struct {
	deps Deps

	// Retain schema results for only the most recent saved snapshot.
	mu   sync.Mutex
	key  string
	memo *themeproto.MemoStore
}

type savedReader struct {
	themeproto.OverlayReader
	*themeproto.MemoStore
}

func (s *Service) reader(docs []themes.Document) savedReader {
	snapshot := themeproto.Snapshot{Files: make(map[string][]byte, len(docs))}
	for _, d := range docs {
		snapshot.Files[d.Path] = d.Content
		snapshot.Paths = append(snapshot.Paths, d.Path)
	}
	sort.Strings(snapshot.Paths)
	key := snapshot.Key()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.key != key {
		s.key = key
		s.memo = &themeproto.MemoStore{}
	}
	return savedReader{themeproto.OverlayReader{Base: themeproto.NoopReader{}, Files: snapshot.Files}, s.memo}
}

func New(deps Deps) *Service {
	if _, err := config.ParsePreview(deps.PreviewOrigin, "", ""); err != nil {
		panic(err)
	}
	return &Service{deps: deps}
}

var (
	ErrNotFound      = errors.New("not found")
	ErrStaleSequence = themeeditor.ErrStaleSequence
)

// OverlayError lists why an overlay update was refused.
type OverlayError = themeeditor.OverlayError

// Context is the shared editor context (themeeditor) for one stored theme.
type Context struct {
	Theme themes.Theme `json:"-"`
	themeeditor.Context
}

// Context returns everything the editor needs to edit one theme, with schema
// strings in locale (themeeditor.ContextFromReader).
func (s *Service) Context(ctx context.Context, storeID, themeID uuid.UUID, locale string) (Context, error) {
	t, docs, err := s.deps.Documents(ctx, storeID, themeID)
	if err != nil {
		if errors.Is(err, themes.ErrNotFound) {
			return Context{}, ErrNotFound
		}
		return Context{}, err
	}
	ctx = client.WithTenant(themes.WorkerContext(ctx), storeID.String())
	built, err := themeeditor.ContextFromReader(ctx, s.reader(docs), locale)
	if err != nil {
		return Context{}, err
	}
	return Context{Theme: t, Context: built}, nil
}

// previewQuota bounds a store's active previews of one kind.
const previewQuota = 100

var ErrPreviewQuota = errors.New("at most 100 active previews of one kind are allowed per store")

type PreviewSession struct {
	// CanCreateTestOrder is never set: a preview cannot place an order (test_order.go).
	CanCreateTestOrder bool      `json:"can_create_test_order,omitempty"`
	RevisionID         string    `json:"revision_id,omitempty"`
	ID                 uuid.UUID `json:"id"`
	Kind               string    `json:"kind" enum:"editor,link,revision"`
	ThemeID            uuid.UUID `json:"theme_id"`
	Origin             string    `json:"origin"`
	URL                string    `json:"url"`
	Sequence           int64     `json:"sequence"`
	ExpiresAt          time.Time `json:"expires_at"`
}

var tokenEncoding = base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)

// CreatePreviewSession issues a preview token bound to the store, theme and
// expiry. Editor sessions carry unsaved documents; link sessions render the
// saved theme for sharing. Only the hash of the URL capability is stored.
func (s *Service) CreatePreviewSession(ctx context.Context, storeID, themeID uuid.UUID, kind string) (PreviewSession, error) {
	if kind != "editor" && kind != "link" {
		return PreviewSession{}, fmt.Errorf("unknown preview kind %q", kind)
	}
	return s.createPreview(ctx, storeID, themeID, uuid.Nil, kind, time.Time{})
}
func (s *Service) CreateRevisionPreview(ctx context.Context, storeID, revisionID uuid.UUID) (PreviewSession, error) {
	return s.createPreview(ctx, storeID, uuid.Nil, revisionID, "revision", time.Time{})
}

// CreateSupportPreview never creates a shareable link. Short previews have
// fixed expiry in both UpdatePreviewOverlay and UpdatePreviewObjectOverlay.
func (s *Service) CreateSupportPreview(ctx context.Context, storeID, themeID uuid.UUID, deadline time.Time) (PreviewSession, error) {
	if deadline.IsZero() {
		return PreviewSession{}, ErrNotFound
	}
	return s.createPreview(ctx, storeID, themeID, uuid.Nil, "editor", deadline)
}
func (s *Service) createPreview(ctx context.Context, storeID, themeID, revisionID uuid.UUID, kind string, deadline time.Time) (PreviewSession, error) {
	ttl := editorSessionTTL
	if kind == "link" {
		ttl = linkSessionTTL
	}
	if kind == "revision" {
		ttl = 24 * time.Hour
	}
	raw := make([]byte, 20)
	if _, e := rand.Read(raw); e != nil {
		return PreviewSession{}, e
	}
	token := tokenEncoding.EncodeToString(raw)
	hash := sha256.Sum256([]byte(token))
	tx, e := s.deps.DB.Begin(ctx)
	if e != nil {
		return PreviewSession{}, e
	}
	defer tx.Rollback(ctx)
	q := sqlc.New(tx)
	if _, e = q.LockThemeStore(ctx); e != nil {
		return PreviewSession{}, ErrNotFound
	}
	exit, e := q.GetStoreExit(ctx)
	if e != nil {
		return PreviewSession{}, e
	}
	if exit.Phase != "connected" {
		return PreviewSession{}, themes.ErrStoreExited
	}
	if e = q.LockThemeBodiesForWrite(ctx); e != nil {
		return PreviewSession{}, e
	}
	// Each kind has its own quota, so share links never lock the editor out;
	// at the quota the store's oldest session of the kind makes room.
	count, e := q.CountActiveThemePreviewsOfKind(ctx, kind)
	if e != nil {
		return PreviewSession{}, e
	}
	if count >= previewQuota {
		evicted, e := q.EvictOldestThemePreviewOfKind(ctx, kind)
		if e != nil {
			return PreviewSession{}, e
		}
		if count-evicted >= previewQuota {
			return PreviewSession{}, ErrPreviewQuota
		}
	}
	if revisionID != uuid.Nil {
		revision, e := q.GetThemeRevision(ctx, revisionID)
		if errors.Is(e, pgx.ErrNoRows) {
			return PreviewSession{}, ErrNotFound
		}
		if e != nil {
			return PreviewSession{}, e
		}
		themeID = revision.ThemeID
	} else {
		if _, e = q.LockTheme(ctx, themeID); errors.Is(e, pgx.ErrNoRows) {
			return PreviewSession{}, ErrNotFound
		} else if e != nil {
			return PreviewSession{}, e
		}
		if kind == "link" {
			revision, e := q.LatestThemeRevision(ctx, themeID)
			if e != nil {
				return PreviewSession{}, e
			}
			revisionID = revision.ID
		}
	}
	expires := s.deps.Now().Add(ttl)
	if !deadline.IsZero() {
		expires = s.deps.Now().Add(30 * time.Minute)
		if deadline.Before(expires) {
			expires = deadline
		}
	}
	row, e := q.CreatePreviewSession(ctx, sqlc.CreatePreviewSessionParams{ThemeID: themeID, TokenHash: hash[:], Kind: kind, ExpiresAt: expires, RevisionID: pgtype.UUID{Bytes: revisionID, Valid: revisionID != uuid.Nil}})
	if e != nil {
		return PreviewSession{}, e
	}
	if e = tx.Commit(ctx); e != nil {
		return PreviewSession{}, e
	}
	if s.deps.AcquireSample != nil {
		if e := s.deps.AcquireSample(ctx, storeID, themeID, revisionID, row.ID); e != nil {
			return PreviewSession{}, e
		}
	}
	origin, address := config.PreviewURL(s.deps.PreviewOrigin, token)
	out := PreviewSession{ID: row.ID, Kind: row.Kind, ThemeID: row.ThemeID, Origin: origin, URL: address, Sequence: row.Sequence, ExpiresAt: row.ExpiresAt}
	if row.RevisionID.Valid {
		out.RevisionID = uuid.UUID(row.RevisionID.Bytes).String()
	}
	return out, nil
}

// UpdateOverlay replaces an editor session's unsaved documents. Only
// templates, section groups, settings data and the checkout layout may be
// overlaid — the documents the editor changes — and sequence must increase.
func (s *Service) UpdateOverlay(ctx context.Context, storeID, sessionID uuid.UUID, sequence int64, files map[string]string) (int64, error) {
	if err := themeeditor.ValidateOverlay(files); err != nil {
		return 0, err
	}
	if !s.deps.MarketOverrides {
		for p := range files {
			if settings.IsMarketFile(p) {
				return 0, themes.ErrMarketOverridesUnavailable
			}
		}
	}

	// Authorize before loading documents, launching a worker or staging bytes.
	q := sqlc.New(s.deps.DB)
	session, err := checkOverlayTarget(ctx, q, sessionID, sequence)
	if err != nil {
		return session.Sequence, err
	}
	if len(files) > 0 {
		_, docs, err := s.deps.Documents(ctx, storeID, session.ThemeID)
		if err != nil {
			return 0, err
		}
		edits := make(map[string][]byte, len(files))
		for path, body := range files {
			edits[path] = []byte(body)
		}
		// Each preview gets a fresh reader. Never reuse the saved theme's memo
		// for a view that includes session-specific files.
		view := themeproto.OverlayReader{Base: s.reader(docs), Files: edits}
		ctx = client.WithTenant(themes.WorkerContext(ctx), storeID.String())
		issues, err := client.Validate(ctx, view, nil)
		if err != nil {
			return 0, err
		}
		if len(issues) > 0 {
			return 0, &OverlayError{Issues: issues}
		}
	}

	if s.deps.OverlayObjects != nil && len(files) == 0 {
		return s.updateObjectOverlay(ctx, storeID, sessionID, sequence, nil)
	}
	overlay, err := json.Marshal(files)
	if err != nil {
		return 0, err
	}
	if s.deps.OverlayObjects != nil {
		return s.updateObjectOverlay(ctx, storeID, sessionID, sequence, overlay)
	}
	applied, err := q.UpdatePreviewOverlay(ctx, sqlc.UpdatePreviewOverlayParams{ID: sessionID, Overlay: overlay, Sequence: sequence})
	if err == nil {
		return applied, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return 0, err
	}
	session, err = checkOverlayTarget(ctx, q, sessionID, sequence)
	if err != nil {
		return session.Sequence, err
	}
	return session.Sequence, ErrStaleSequence
}
