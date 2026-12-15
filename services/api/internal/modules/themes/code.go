package themes

import (
	"bytes"
	"context"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/themedev"
	"tabcommerce.io/themeproto"
	"tabcommerce.io/themeproto/client"
)

type CodeContext struct {
	Theme    Theme
	Manifest themedev.RevisionManifest
	Writable bool
}
type CodeSaveRequest struct {
	OperationID    uuid.UUID `json:"operation_id"`
	BaseRevisionID uuid.UUID `json:"base_revision_id"`
	Path           string    `json:"path" minLength:"1" maxLength:"200"`
	Content        *string   `json:"content,omitempty" maxLength:"1048576"`
	Delete         bool      `json:"delete,omitempty"`
}

// CodeContext fixes one revision; subsequent reads never follow newer saves.
func (s *Service) CodeContext(ctx context.Context, store, id uuid.UUID) (CodeContext, error) {
	var out CodeContext
	err := s.readTx(ctx, store, func(q *sqlc.Queries) error {
		row, e := q.GetTheme(ctx, id)
		if e != nil {
			return notFound(e)
		}
		revision, e := q.LatestThemeRevision(ctx, id)
		if e != nil {
			return notFound(e)
		}
		out.Manifest, e = revisionManifest(ctx, q, store, revision.ID)
		if e != nil {
			return e
		}
		out.Theme = s.toTheme(row)
		out.Writable = s.DevelopmentEnabled()
		return nil
	})
	return out, err
}
func codePath(p string) bool {
	if _, e := themedev.Classify(p); e != nil {
		return false
	}
	switch path.Ext(p) {
	case ".liquid", ".json", ".css", ".js", ".svg", ".txt", ".md":
		return true
	}
	return false
}
func (s *Service) CodeFile(ctx context.Context, store, revision uuid.UUID, p string) (string, error) {
	if !codePath(p) {
		return "", ErrUploadInvalid
	}
	b, e := s.RevisionFile(ctx, store, revision, p)
	if e != nil {
		return "", e
	}
	if len(b) > 1<<20 || !utf8.Valid(b) || strings.ContainsRune(string(b), 0) {
		return "", ErrUploadInvalid
	}
	return string(b), nil
}

// SaveCode uses the existing durable transfer protocol: main creates a copy,
// draft commits compare the entire base revision, and retries retain identity.
func (s *Service) SaveCode(ctx context.Context, store, id uuid.UUID, req CodeSaveRequest) (Upload, error) {
	if !s.DevelopmentEnabled() {
		return Upload{}, ErrDevelopmentDisabled
	}
	if !codePath(req.Path) || req.OperationID == uuid.Nil || req.BaseRevisionID == uuid.Nil || req.Delete == (req.Content != nil) {
		return Upload{}, ErrUploadInvalid
	}
	var body []byte
	if req.Content != nil {
		body = []byte(*req.Content)
		if len(body) > 1<<20 || !utf8.Valid(body) || strings.ContainsRune(*req.Content, 0) {
			return Upload{}, ErrUploadInvalid
		}
	}
	base, e := s.RevisionManifest(ctx, store, req.BaseRevisionID)
	if e != nil {
		return Upload{}, e
	}
	if base.Revision.ThemeID != id.String() {
		return Upload{}, ErrNotFound
	}
	files := make([]themedev.Entry, 0, len(base.Files)+1)
	found := false
	for _, entry := range base.Files {
		if entry.Path == req.Path {
			found = true
			continue
		}
		files = append(files, entry)
	}
	if req.Delete && !found {
		return Upload{}, ErrUploadInvalid
	}
	if !req.Delete {
		entry, e := themedev.Describe(req.Path, body)
		if e != nil {
			return Upload{}, ErrUploadInvalid
		}
		files = append(files, entry)
	}
	digest, e := themedev.Digest(files)
	if e != nil {
		return Upload{}, ErrUploadInvalid
	}
	prepared, e := s.PrepareUpload(ctx, store, PrepareUpload{OperationID: req.OperationID, ThemeID: id, BaseRevisionID: req.BaseRevisionID, Digest: digest, Files: files, Runtime: themedev.LocalRuntime()})
	if e != nil {
		return Upload{}, e
	}
	if prepared.State == "committed" {
		return prepared, nil
	}
	for _, missing := range prepared.Missing {
		if missing.Path != req.Path || req.Delete {
			return Upload{}, ErrUploadIncomplete
		}
		if e = s.UploadBlob(ctx, store, req.OperationID, missing.SHA256, body); e != nil {
			return Upload{}, e
		}
	}
	return s.commitCode(ctx, store, req.OperationID, req.Path, body, req.Delete)
}

// commitCode commits a one-file code save incrementally: it validates the
// target's documents (read through the object cache) with the one change, never
// reads asset bodies, and replaces only the changed manifest row. The upload
// row keeps the operation's identity and receipt; whole-package admission is
// not needed because nothing large is materialized.
func (s *Service) commitCode(ctx context.Context, store, operation uuid.UUID, p string, body []byte, deleting bool) (Upload, error) {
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
	if !u.TargetThemeID.Valid || !u.TargetBaseVersion.Valid {
		return Upload{}, ErrUploadInvalid
	}
	target := uuid.UUID(u.TargetThemeID.Bytes)
	entries, e := q.ThemeUploadFiles(ctx, operation)
	if e != nil {
		return Upload{}, e
	}
	observed, docs, e := s.Documents(ctx, store, target)
	if e != nil {
		return Upload{}, e
	}
	if observed.Version != u.TargetBaseVersion.Int64 {
		return Upload{}, ErrUploadConflict
	}
	// The upload manifest is the base revision plus the one change; the
	// documents read must be exactly its unchanged documents.
	mem := memTheme{docs: map[string][]byte{}, assets: map[string]bool{}}
	want := map[string]string{}
	for _, f := range entries {
		if !f.Ready {
			return Upload{}, ErrUploadIncomplete
		}
		if f.Kind == string(themedev.Asset) {
			mem.assets[f.Path] = true
		} else if f.Path != p {
			want[f.Path] = hexSum(f.Sha256)
		}
	}
	for _, d := range docs {
		if d.Path == p {
			continue
		}
		if want[d.Path] != d.SHA256 {
			return Upload{}, ErrUploadConflict
		}
		delete(want, d.Path)
		mem.docs[d.Path] = d.Content
	}
	if len(want) > 0 {
		return Upload{}, ErrUploadConflict
	}
	asset := themeproto.IsAsset(p)
	if !deleting {
		if e = validateUploadedBody(p, body); e != nil {
			return Upload{}, e
		}
		if asset {
			mem.assets[p] = true
		} else {
			mem.docs[p] = body
		}
	}
	ctx = client.WithTenant(ctx, store.String())
	validation, err := mem.validate(ctx)
	if err != nil {
		return Upload{}, err
	}
	if len(validation) > 0 {
		return Upload{}, &InvalidError{Issues: validation}
	}
	if !deleting && asset {
		if e = s.storeAssets(map[string][]byte{p: body}); e != nil {
			return Upload{}, e
		}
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
		locked, e := q.LockTheme(ctx, target)
		if e != nil {
			return notFound(e)
		}
		if locked.Role != "unpublished" || locked.Version != current.TargetBaseVersion.Int64 {
			conflict = true
			_, e = q.SetThemeUploadState(ctx, sqlc.SetThemeUploadStateParams{ID: operation, State: "conflict"})
			return e
		}
		if deleting {
			e = q.DeleteThemeFiles(ctx, sqlc.DeleteThemeFilesParams{ThemeID: target, Paths: []string{p}})
		} else {
			e = s.writeFiles(ctx, q, store, target, map[string][]byte{p: body})
		}
		if e != nil {
			return e
		}
		bumped, e := q.BumpThemeVersion(ctx, target)
		if e != nil {
			return e
		}
		if e = recordRevision(ctx, q, store, target, "cli"); e != nil {
			return e
		}
		revision, e := q.LatestThemeRevision(ctx, target)
		if e != nil {
			return e
		}
		if !bytes.Equal(revision.Digest, current.Digest) {
			return ErrUploadIncomplete
		}
		committed, e := q.CompleteThemeUpload(ctx, sqlc.CompleteThemeUploadParams{ID: operation, RevisionID: pgtype.UUID{Bytes: revision.ID, Valid: true}, CommittedVersion: pgtype.Int8{Int64: bumped.Version, Valid: true}})
		out = uploadDTO(committed, nil)
		return e
	})
	if e == nil && conflict {
		e = ErrUploadConflict
	}
	return out, e
}
