package themes

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"time"

	"github.com/google/uuid"
	"golang.org/x/sync/errgroup"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/themeproto"
)

const maxExportBytes = 64 << 20
const maxExportReferences = MaxThemesPerStore * themeproto.MaxFiles

// ErrExportTooLarge: the library's unique content exceeds the export limit.
var ErrExportTooLarge = errors.New("theme export exceeds 64 MiB")

// ErrExportIncomplete: a file the export would read is missing from storage.
var ErrExportIncomplete = errors.New("theme export found a missing file")

// ThemeExport is a checked snapshot of a store's theme library, ready to be
// written as a ZIP. Preparing it does the refusals (limit, missing content)
// before a response starts.
type ThemeExport struct {
	s      *Service
	rows   []sqlc.ExportStoreThemesRow
	refs   map[[sha256.Size]byte]assetstore.ThemeObjectRef
	bodies map[[sha256.Size]byte][]byte // legacy storage: document bodies
}

// Export snapshots saved files, never credentials or preview-session state.
func (s *Service) Export(ctx context.Context, store uuid.UUID) ([]byte, error) {
	var buffer bytes.Buffer
	if err := s.ExportTo(ctx, store, &buffer); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

// ExportTo writes the library's ZIP to w; nothing is written when it is refused.
func (s *Service) ExportTo(ctx context.Context, store uuid.UUID, w io.Writer) error {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	export, err := s.PrepareExport(ctx, store)
	if err != nil {
		return err
	}
	return export.WriteTo(ctx, w)
}

// PrepareExport takes the snapshot and checks it: the limit counts each
// unique body once, however many themes share it.
func (s *Service) PrepareExport(ctx context.Context, store uuid.UUID) (*ThemeExport, error) {
	rows, refs, err := s.exportSnapshot(ctx, store)
	if errors.Is(err, ErrRevisionIncomplete) {
		return nil, errors.Join(ErrExportIncomplete, err)
	}
	if err != nil {
		return nil, err
	}
	out := &ThemeExport{s: s, rows: rows, refs: map[[sha256.Size]byte]assetstore.ThemeObjectRef{}}
	for _, ref := range refs {
		out.refs[ref.Hash] = ref
	}
	if s.deps.ContentObjects == nil {
		docs := contentNeeds{}
		for _, r := range rows {
			if !themeproto.IsAsset(r.Path) {
				docs.add(r.Sha256, int64(r.Size))
			}
		}
		out.bodies, err = readLegacyExportBodies(ctx, sqlc.New(s.deps.DB), docs)
		if err != nil {
			return nil, err
		}
	}
	if err := out.checkPresent(ctx); err != nil {
		return nil, err
	}
	return out, nil
}

// checkPresent confirms storage holds every file WriteTo will read, so a lost
// body refuses the export instead of cutting a streamed archive short.
func (e *ThemeExport) checkPresent(ctx context.Context) error {
	if objects := e.s.deps.ContentObjects; objects != nil {
		workers, ctx := errgroup.WithContext(ctx)
		workers.SetLimit(8)
		for _, ref := range e.refs {
			workers.Go(func() error {
				present, err := objects.Present(ctx, ref)
				if err == nil && !present {
					err = ErrExportIncomplete
				}
				return err
			})
		}
		return workers.Wait()
	}
	for _, r := range e.rows {
		if !themeproto.IsAsset(r.Path) {
			if b, ok := e.bodies[[sha256.Size]byte(r.Sha256)]; !ok || len(b) != int(r.Size) {
				return ErrExportIncomplete
			}
			continue
		}
		filename, err := e.s.deps.Assets.Path(hex.EncodeToString(r.Sha256))
		if errors.Is(err, fs.ErrNotExist) {
			return ErrExportIncomplete
		}
		if err != nil {
			return err
		}
		info, err := os.Stat(filename)
		if err != nil {
			return errors.Join(ErrExportIncomplete, err)
		}
		if info.Size() != int64(r.Size) {
			return ErrExportIncomplete
		}
	}
	return nil
}

type exportManifest struct {
	ID      uuid.UUID `json:"id"`
	Name    string    `json:"name"`
	Role    string    `json:"role"`
	Version int64     `json:"version"`
}

// WriteTo streams the archive theme by theme: object bodies are read for one
// theme at a time and dropped once written.
func (e *ThemeExport) WriteTo(ctx context.Context, w io.Writer) error {
	archive := zip.NewWriter(w)
	manifests := []exportManifest{}
	for start := 0; start < len(e.rows); {
		end := start
		for end < len(e.rows) && e.rows[end].ID == e.rows[start].ID {
			end++
		}
		group := e.rows[start:end]
		first := group[0]
		manifests = append(manifests, exportManifest{first.ID, first.Name, first.Role, first.Version})
		if err := e.writeTheme(ctx, archive, group); err != nil {
			return err
		}
		start = end
	}
	out, err := archive.Create("themes.json")
	if err != nil {
		return err
	}
	if err = json.NewEncoder(out).Encode(manifests); err != nil {
		return err
	}
	return archive.Close()
}

func (e *ThemeExport) writeTheme(ctx context.Context, archive *zip.Writer, rows []sqlc.ExportStoreThemesRow) error {
	var canonical map[[sha256.Size]byte][]byte
	if e.s.deps.ContentObjects != nil {
		refs := make([]assetstore.ThemeObjectRef, 0, len(rows))
		seen := map[[sha256.Size]byte]bool{}
		for _, r := range rows {
			sum := [sha256.Size]byte(r.Sha256)
			if !seen[sum] {
				seen[sum] = true
				refs = append(refs, e.refs[sum])
			}
		}
		var err error
		if canonical, err = e.s.readThemeContent(ctx, refs); err != nil {
			return err
		}
	}
	for _, r := range rows {
		if path.Clean(r.Path) != r.Path || strings.HasPrefix(r.Path, "/") || strings.HasPrefix(r.Path, "../") {
			return errors.New("invalid theme file path")
		}
		sum := [sha256.Size]byte(r.Sha256)
		var body []byte
		switch {
		case canonical != nil:
			body = canonical[sum]
		case themeproto.IsAsset(r.Path):
			filename, err := e.s.deps.Assets.Path(hex.EncodeToString(r.Sha256))
			if err != nil {
				return err
			}
			file, err := os.Open(filename)
			if err != nil {
				return err
			}
			body, err = io.ReadAll(io.LimitReader(file, int64(r.Size)+1))
			file.Close()
			if err != nil {
				return err
			}
		default:
			body = e.bodies[sum]
		}
		if len(body) != int(r.Size) || sha256.Sum256(body) != sum {
			return errors.New("theme export found a missing or corrupt file")
		}
		out, err := archive.Create(r.ID.String() + "/" + r.Path)
		if err != nil {
			return err
		}
		if _, err = out.Write(body); err != nil {
			return err
		}
	}
	return nil
}

func uniqueBytes(rows []sqlc.ExportStoreThemesRow) int64 {
	seen := map[[sha256.Size]byte]bool{}
	total := int64(0)
	for _, r := range rows {
		if sum := [sha256.Size]byte(r.Sha256); !seen[sum] {
			seen[sum] = true
			total += int64(r.Size)
		}
	}
	return total
}

func (s *Service) exportSnapshot(ctx context.Context, store uuid.UUID) ([]sqlc.ExportStoreThemesRow, []assetstore.ThemeObjectRef, error) {
	params := int32(maxExportReferences + 1)
	if s.deps.ContentObjects == nil {
		rows, err := sqlc.New(s.deps.DB).ExportStoreThemes(ctx, params)
		if err == nil && (len(rows) > maxExportReferences || uniqueBytes(rows) > s.exportLimit) {
			err = ErrExportTooLarge
		}
		return rows, nil, err
	}
	tx, err := s.deps.DB.Begin(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	q := sqlc.New(tx)
	if err := q.LockThemeBodiesForWrite(ctx); err != nil {
		return nil, nil, err
	}
	rows, err := q.ExportStoreThemes(ctx, params)
	if err != nil {
		return nil, nil, err
	}
	if len(rows) > maxExportReferences || uniqueBytes(rows) > s.exportLimit {
		return nil, nil, ErrExportTooLarge
	}
	needs := contentNeeds{}
	for _, row := range rows {
		needs.add(row.Sha256, int64(row.Size))
	}
	refs, err := resolveThemeContent(ctx, q, needs, true)
	if err != nil {
		return nil, nil, err
	}
	return rows, refs, tx.Commit(ctx)
}

// ReadExportContent reads a bounded batch of digests from the store export's
// already tenant-scoped historical revision and font manifest.
func (e *ThemeExport) ReadExportContent(ctx context.Context, sizes map[[sha256.Size]byte]int64) (map[[sha256.Size]byte][]byte, error) {
	needs := contentNeeds(sizes)
	q := sqlc.New(e.s.deps.DB)
	if e.s.deps.ContentObjects != nil {
		refs, err := resolveThemeContent(ctx, q, needs, true)
		if err != nil {
			return nil, err
		}
		return e.s.readThemeContent(ctx, refs)
	}
	bodies, err := readLegacyExportBodies(ctx, q, needs)
	if err != nil {
		return nil, err
	}
	for hash, size := range needs {
		if _, ok := bodies[hash]; ok {
			continue
		}
		path, err := e.s.deps.Assets.Path(hex.EncodeToString(hash[:]))
		if err != nil {
			return nil, err
		}
		file, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		body, err := io.ReadAll(io.LimitReader(file, size+1))
		file.Close()
		if err != nil {
			return nil, err
		}
		bodies[hash] = body
	}
	return bodies, nil
}

// Bind the declared sizes as well as digests so corrupted legacy metadata
// cannot cause an oversized bytea to be transferred into the API process.
func readLegacyExportBodies(ctx context.Context, q *sqlc.Queries, needs contentNeeds) (map[[sha256.Size]byte][]byte, error) {
	var params sqlc.ExportThemeBodiesParams
	for hash, size := range needs {
		params.Hashes = append(params.Hashes, hash[:])
		params.Sizes = append(params.Sizes, int32(size))
	}
	rows, err := q.ExportThemeBodies(ctx, params)
	if err != nil {
		return nil, err
	}
	bodies := make(map[[sha256.Size]byte][]byte, len(rows))
	for _, row := range rows {
		bodies[[sha256.Size]byte(row.Sha256)] = row.Body
	}
	return bodies, nil
}
