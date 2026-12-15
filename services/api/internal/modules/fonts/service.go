// Package fonts is the font library's storage (architecture §4.4.1): the
// platform's families (imported from Fontsource by the fonts command or the
// ops console) and each store's uploads. Files go to the content-addressed
// asset store; font_families / font_faces reference them.
package fonts

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/fonts"
	"tabcommerce.io/platform/assetstore"
	protofonts "tabcommerce.io/themeproto/fonts"
)

var (
	ErrNotFound = errors.New("fonts: not found")
	ErrExists   = errors.New("fonts: already in the library")
	ErrInvalid  = errors.New("fonts: invalid font")
	ErrQuota    = errors.New("fonts: the store's font library is full")
)

// PageSize is how many families one search returns.
const PageSize = 40

type Deps struct {
	DB         *pgxpool.Pool
	StageFiles func(context.Context, uuid.UUID, map[string][]byte) error
	Assets     assetstore.Dir
	// AssetsBaseURL serves asset bodies: <base>/<sha256>/<file name>.
	AssetsBaseURL string
	Audit         *audit.Log
}

// Store upload quotas: families and the bytes of all their files.
const (
	MaxStoreFamilies  = 30
	MaxStoreFontBytes = 30 << 20
)

type Service struct {
	deps        Deps
	familyLimit int
	byteLimit   int64
}

func New(deps Deps) *Service {
	return &Service{deps: deps, familyLimit: MaxStoreFamilies, byteLimit: MaxStoreFontBytes}
}

// Variant is one style and weight, with a latin file for previews.
type Variant struct {
	Style  string `json:"style" enum:"normal,italic"`
	Weight int    `json:"weight" minimum:"100" maximum:"900"`
	URL    string `json:"url"`
}

// Family is a family as the editor lists it.
type Family struct {
	Handle   string    `json:"handle"`
	Name     string    `json:"name"`
	Category string    `json:"category" enum:"sans_serif,serif,display,handwriting,monospace"`
	Fallback string    `json:"fallback"`
	Store    bool      `json:"store"`
	Status   string    `json:"status" enum:"active,retired"`
	Variants []Variant `json:"variants"`
}

// Page is one page of a search; Next is the cursor of the following one.
type Page struct {
	Families []Family `json:"families"`
	Next     string   `json:"next,omitempty"`
}

func storeID(id uuid.UUID) pgtype.UUID { return pgtype.UUID{Bytes: id, Valid: id != uuid.Nil} }

// Search lists active platform fonts and the store's own.
func (s *Service) Search(ctx context.Context, store uuid.UUID, q, category string, offset int) (Page, error) {
	rows, err := sqlc.New(s.deps.DB).SearchFontFamilies(ctx, sqlc.SearchFontFamiliesParams{Category: category, Q: strings.TrimSpace(q), RowOffset: int32(offset), RowLimit: PageSize + 1})
	if err != nil {
		return Page{}, err
	}
	page := Page{}
	if len(rows) > PageSize {
		rows = rows[:PageSize]
		page.Next = fmt.Sprint(offset + PageSize)
	}
	page.Families, err = s.describe(ctx, rows)
	return page, err
}

// Lookup describes saved family handles (retired ones too: they still render).
func (s *Service) Lookup(ctx context.Context, store uuid.UUID, handles []string) ([]Family, error) {
	rows, err := sqlc.New(s.deps.DB).LookupFontFamilies(ctx, handles)
	if err != nil {
		return nil, err
	}
	return s.describe(ctx, rows)
}

// Library returns the families as the renderer needs them, keyed by handle.
func (s *Service) Library(ctx context.Context, store uuid.UUID, handles []string) (map[string]protofonts.FontFamily, error) {
	if len(handles) == 0 {
		return nil, nil
	}
	rows, err := sqlc.New(s.deps.DB).LookupFontFamilies(ctx, handles)
	if err != nil {
		return nil, err
	}
	faces, err := s.faces(ctx, rows)
	if err != nil {
		return nil, err
	}
	out := make(map[string]protofonts.FontFamily, len(rows))
	for _, row := range rows {
		family := protofonts.FontFamily{Handle: row.Handle, Name: row.Name, Fallback: row.Fallback}
		for _, face := range faces[row.ID] {
			family.Faces = append(family.Faces, protofonts.FontFace{Style: face.Style, Weight: int(face.Weight), Subset: face.Subset, UnicodeRange: face.UnicodeRange, URL: s.url(row.Handle, face), Format: face.Format})
		}
		out[row.Handle] = family
	}
	return out, nil
}

func (s *Service) faces(ctx context.Context, rows []sqlc.FontFamily) (map[uuid.UUID][]sqlc.FontFace, error) {
	ids := make([]uuid.UUID, len(rows))
	for i, row := range rows {
		ids[i] = row.ID
	}
	list, err := sqlc.New(s.deps.DB).ListFontFaces(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := map[uuid.UUID][]sqlc.FontFace{}
	for _, face := range list {
		out[face.FamilyID] = append(out[face.FamilyID], face)
	}
	return out, nil
}

func (s *Service) describe(ctx context.Context, rows []sqlc.FontFamily) ([]Family, error) {
	faces, err := s.faces(ctx, rows)
	if err != nil {
		return nil, err
	}
	out := make([]Family, 0, len(rows))
	for _, row := range rows {
		family := Family{Handle: row.Handle, Name: row.Name, Category: row.Category, Fallback: row.Fallback, Store: row.Scope == "store", Status: row.Status, Variants: []Variant{}}
		index := map[string]int{}
		for _, face := range faces[row.ID] {
			key := fmt.Sprint(face.Style, face.Weight)
			at, seen := index[key]
			if !seen {
				index[key] = len(family.Variants)
				family.Variants = append(family.Variants, Variant{Style: face.Style, Weight: int(face.Weight), URL: s.url(row.Handle, face)})
				continue
			}
			if face.Subset == "latin" {
				family.Variants[at].URL = s.url(row.Handle, face)
			}
		}
		out = append(out, family)
	}
	return out, nil
}

// url is the face's public address: content-addressed, cached for good.
func (s *Service) url(handle string, face sqlc.FontFace) string {
	letter := "n"
	if face.Style == "italic" {
		letter = "i"
	}
	name := fmt.Sprintf("%s-%s%d-%s.%s", handle, letter, face.Weight/100, face.Subset, face.Format)
	return strings.TrimRight(s.deps.AssetsBaseURL, "/") + "/" + hex.EncodeToString(face.Sha256) + "/" + name
}

// Import stores a platform family fetched from its source. An identical
// source already stored is a no-op (imported=false); a different one is
// ErrExists: rows and files are written once, so re-importing a newer
// release is not supported yet.
//
// ponytail: one release per family. Upgrade path: versioned families (new
// row, old one retired) with the renderer's cache keyed by family id.
func (s *Service) Import(ctx context.Context, family fonts.Family) (imported bool, err error) {
	if !fonts.ValidPlatformHandle(family.Handle) || len(family.Faces) == 0 || !printable(family) {
		return false, ErrInvalid
	}
	q := sqlc.New(s.deps.DB)
	if existing, err := q.GetPlatformFontFamily(ctx, family.Handle); err == nil {
		if existing.Source == family.Source {
			return false, nil
		}
		return false, fmt.Errorf("%w: %s is stored from %s", ErrExists, family.Handle, existing.Source)
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return false, err
	}
	return true, s.store(ctx, pgtype.UUID{}, family)
}

// printable reports whether a family's name and unicode ranges may be
// printed into storefront CSS: they reach every page's <style>.
func printable(family fonts.Family) bool {
	if !fonts.ValidName(family.Name) {
		return false
	}
	for _, face := range family.Faces {
		if face.UnicodeRange != "" && !protofonts.ValidUnicodeRange(face.UnicodeRange) {
			return false
		}
	}
	return true
}

// store writes the files, then the family and its faces in one transaction.
func (s *Service) store(ctx context.Context, store pgtype.UUID, family fonts.Family) error {
	if !printable(family) {
		return ErrInvalid
	}
	for _, face := range family.Faces {
		if sha256.Sum256(face.Body) != face.SHA256 {
			return ErrInvalid
		}
		if err := s.deps.Assets.Put(face.SHA256, face.Body); err != nil {
			return err
		}
	}
	if err := s.stageFaces(ctx, uuid.UUID(store.Bytes), family.Faces); err != nil {
		return err
	}

	tx, err := s.deps.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	q := sqlc.New(tx)
	scope := "platform"
	if store.Valid {
		scope = "store"
	}
	row, err := q.CreateFontFamily(ctx, sqlc.CreateFontFamilyParams{Scope: scope, ID: uuid.New(), Handle: family.Handle, Name: family.Name, Category: family.Category, Fallback: family.Fallback, License: family.License, Source: family.Source})
	if err != nil {
		if unique(err) {
			return ErrExists
		}
		return err
	}
	if err := s.addFaces(ctx, q, row.ID, family.Faces); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Service) addFaces(ctx context.Context, q *sqlc.Queries, family uuid.UUID, faces []fonts.Face) error {
	type row struct {
		Style        string `json:"style"`
		Weight       int    `json:"weight"`
		Subset       string `json:"subset"`
		UnicodeRange string `json:"unicode_range"`
		SHA256       string `json:"sha256"`
		Size         int    `json:"size"`
		Format       string `json:"format"`
	}
	rows := make([]row, len(faces))
	for i, face := range faces {
		rows[i] = row{Style: face.Style, Weight: face.Weight, Subset: face.Subset, UnicodeRange: face.UnicodeRange, SHA256: hex.EncodeToString(face.SHA256[:]), Size: len(face.Body), Format: face.Format}
	}
	body, err := json.Marshal(rows)
	if err != nil {
		return err
	}
	if err := q.CreateFontFaces(ctx, sqlc.CreateFontFacesParams{FamilyID: family, Faces: body}); err != nil {
		if unique(err) {
			return ErrExists
		}
		return err
	}
	return nil
}

// PlatformSource is the source a platform family was imported from ("" when
// it is not in the library).
func (s *Service) PlatformSource(ctx context.Context, handle string) (string, error) {
	row, err := sqlc.New(s.deps.DB).GetPlatformFontFamily(ctx, handle)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return row.Source, err
}

// ImportFrom imports a Fontsource family by id, skipping one whose stored
// release is current before downloading anything. The fonts command and the
// ops console both run it.
func (s *Service) ImportFrom(ctx context.Context, source fonts.Fontsource, id string) (string, error) {
	current, err := source.Source(ctx, id)
	if err != nil {
		return "", err
	}
	if stored, err := s.PlatformSource(ctx, fonts.PlatformHandle(id)); err != nil {
		return "", err
	} else if stored == current {
		return "already imported", nil
	}
	family, err := source.Fetch(ctx, id)
	if err != nil {
		return "", err
	}
	imported, err := s.Import(ctx, family)
	if err != nil {
		return "", err
	}
	if !imported {
		return "already imported", nil
	}
	size := 0
	for _, f := range family.Faces {
		size += len(f.Body)
	}
	return fmt.Sprintf("imported %d files, %d KB", len(family.Faces), size/1024), nil
}

// PlatformFamily is a platform font as the ops console lists it.
type PlatformFamily struct {
	Family
	License string `json:"license"`
	Source  string `json:"source"`
	Files   int    `json:"files"`
	Bytes   int64  `json:"bytes"`
}

// Platform lists every platform font, retired ones included.
func (s *Service) Platform(ctx context.Context, q string) ([]PlatformFamily, error) {
	rows, err := sqlc.New(s.deps.DB).ListPlatformFontFamilies(ctx, strings.TrimSpace(q))
	if err != nil {
		return nil, err
	}
	families := make([]sqlc.FontFamily, len(rows))
	for i, r := range rows {
		families[i] = sqlc.FontFamily{ID: r.ID, Scope: r.Scope, Handle: r.Handle, Name: r.Name, Category: r.Category, Fallback: r.Fallback, License: r.License, Source: r.Source, Status: r.Status, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt}
	}
	described, err := s.describe(ctx, families)
	if err != nil {
		return nil, err
	}
	out := make([]PlatformFamily, len(rows))
	for i, r := range rows {
		out[i] = PlatformFamily{Family: described[i], License: r.License, Source: r.Source, Files: int(r.Faces), Bytes: r.Bytes}
	}
	return out, nil
}

// SetStatus retires a platform family (hidden from pickers, still rendered
// where saved) or makes it active again.
func (s *Service) SetStatus(ctx context.Context, handle, status string) (Family, error) {
	if status != "active" && status != "retired" {
		return Family{}, ErrInvalid
	}
	row, err := sqlc.New(s.deps.DB).SetPlatformFontStatus(ctx, sqlc.SetPlatformFontStatusParams{Handle: handle, Status: status})
	if errors.Is(err, pgx.ErrNoRows) {
		return Family{}, ErrNotFound
	}
	if err != nil {
		return Family{}, err
	}
	out, err := s.describe(ctx, []sqlc.FontFamily{row})
	if err != nil {
		return Family{}, err
	}
	return out[0], nil
}

// Upload is one file a store adds: a new family, or another style of one.
type Upload struct {
	Name   string
	Weight int
	Style  string
	Body   []byte
	// Rights is the merchant's confirmation that they may use the font.
	Rights bool
}

// Upload adds a store font file. The family is "custom_<name>"; the same
// style and weight twice is ErrExists.
func (s *Service) Upload(ctx context.Context, actor audit.Actor, in Upload) (Family, error) {
	handle, ok := fonts.StoreHandle(in.Name)
	name := strings.TrimSpace(in.Name)
	if !ok || !fonts.ValidName(in.Name) || !in.Rights || (in.Style != "normal" && in.Style != "italic") || in.Weight < 100 || in.Weight > 900 || in.Weight%100 != 0 {
		return Family{}, ErrInvalid
	}
	format, err := fonts.CheckFile(in.Body)
	if err != nil {
		return Family{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	face := fonts.Face{Style: in.Style, Weight: in.Weight, Subset: "all", Format: format, SHA256: sha256.Sum256(in.Body), Body: in.Body}
	q := sqlc.New(s.deps.DB)
	existing, err := q.GetStoreFontFamily(ctx, handle)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return Family{}, err
	}
	// Quotas are checked before anything is written to the public asset store.
	usage, uerr := q.StoreFontUsage(ctx)
	if uerr != nil {
		return Family{}, uerr
	}
	if (errors.Is(err, pgx.ErrNoRows) && int(usage.Families) >= s.familyLimit) || usage.Bytes+int64(len(in.Body)) > s.byteLimit {
		return Family{}, ErrQuota
	}
	if err := s.deps.Assets.Put(face.SHA256, face.Body); err != nil {
		return Family{}, err
	}
	switch {
	case err == nil:
		if err := s.stageFaces(ctx, actor.StoreID, []fonts.Face{face}); err != nil {
			return Family{}, err
		}
		if err := s.addFaces(ctx, q, existing.ID, []fonts.Face{face}); err != nil {
			return Family{}, err
		}
	case errors.Is(err, pgx.ErrNoRows):
		family := fonts.Family{Handle: handle, Name: name, Category: "display", Fallback: "sans-serif", License: "merchant", Source: "upload", Faces: []fonts.Face{face}}
		if err := s.store(ctx, storeID(actor.StoreID), family); err != nil {
			return Family{}, err
		}
	default:
		return Family{}, err
	}
	if s.deps.Audit != nil {
		s.deps.Audit.Record(ctx, actor, audit.Write{Action: "font.upload", ResourceType: "font", ResourceID: handle, Request: map[string]any{"name": name, "style": in.Style, "weight": in.Weight, "sha256": hex.EncodeToString(face.SHA256[:]), "size": len(in.Body)}}, nil)
	}
	out, err := s.Lookup(ctx, actor.StoreID, []string{handle})
	if err != nil || len(out) == 0 {
		return Family{}, errors.Join(err, ErrNotFound)
	}
	return out[0], nil
}

func unique(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "23505"
}

func (s *Service) stageFaces(ctx context.Context, store uuid.UUID, faces []fonts.Face) error {
	if s.deps.StageFiles == nil {
		return nil
	}
	files := make(map[string][]byte, len(faces))
	for _, face := range faces {
		files[hex.EncodeToString(face.SHA256[:])] = face.Body
	}
	return s.deps.StageFiles(ctx, store, files)
}
