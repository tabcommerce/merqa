package storeexit

import (
	"archive/zip"
	"bufio"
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

	"github.com/google/uuid"
	"golang.org/x/sync/errgroup"
	"tabcommerce.io/domain/themedev"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/themeproto"
)

const savedThemesName = "saved-themes.zip"
const savedThemesRelations = "themes,theme_files,theme_revisions,theme_revision_files,theme_origins,theme_publication_pins"

var themeSections = []string{"library", "revisions", "current-files", "revision-files", "origins", "publication-slots", "provenance"}

// ThemeSource is configured by Jobs, never from a request or an archive. The
// persisted storage phase, not backend presence, decides which reader to use.
type ThemeSource struct {
	Objects      *assetstore.ThemeObjects
	LegacyAssets string
}

func offlineThemeSource(root string) ThemeSource {
	return ThemeSource{Objects: assetstore.NewDirectoryThemeObjects(filepath.Join(root, "theme-objects")),
		LegacyAssets: filepath.Join(root, "theme-assets")}
}

type exitThemeBody struct {
	ref      assetstore.ThemeObjectRef
	document bool
	asset    bool
}

type stagedThemes struct {
	dir     string
	store   uuid.UUID
	primary bool
	epoch   int64 // Offline target storage epoch observed before preparing private bytes.
	rows    int64
	bodies  map[string]exitThemeBody
}

func themePrimary(phase string) (bool, error) {
	switch phase {
	case "primary", "frozen_primary":
		return true, nil
	case "legacy", "frozen_legacy":
		return false, nil
	default:
		return false, ErrInvalidBundle
	}
}

func stageExitThemes(ctx context.Context, q *sqlc.Queries, store uuid.UUID, spool string) (*stagedThemes, error) {
	phase, err := q.ThemeStorageControl(ctx)
	if err != nil {
		return nil, err
	}
	primary, err := themePrimary(phase.Phase)
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(spool, "theme-facts-")
	if err != nil {
		return nil, err
	}
	s := &stagedThemes{dir: dir, store: store, primary: primary}
	for _, section := range themeSections {
		if err := stageThemeSection(ctx, q, store, section, s.metadata(section)); err != nil {
			return nil, err
		}
	}
	if err := s.validate(ctx); err != nil {
		return nil, err
	}
	if !primary {
		if err := s.stageDocuments(ctx, q); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func stageThemeSection(ctx context.Context, q *sqlc.Queries, store uuid.UUID, section, dest string) (err error) {
	f, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	w := bufio.NewWriter(f)
	defer func() { err = errors.Join(err, w.Flush(), f.Close()) }()
	p := sqlc.ExitThemeFactsParams{Section: section}
	for {
		rows, err := q.ExitThemeFacts(ctx, p)
		if err != nil || len(rows) == 0 {
			return err
		}
		var buf bytes.Buffer
		for _, row := range rows {
			buf.Reset()
			if section == "provenance" {
				// Keep v10's canonical provenance field order and reject duplicate
				// fields at validation.
				var fields map[string]json.RawMessage
				if err = json.Unmarshal(row.Fact, &fields); err != nil {
					return err
				}
				line, err := json.Marshal(fields)
				if err != nil {
					return err
				}
				buf.Write(line)
			} else if err = json.Compact(&buf, row.Fact); err != nil {
				return err
			}
			buf.WriteByte('\n')
			if _, err = w.Write(buf.Bytes()); err != nil {
				return err
			}
			p.AfterParent, p.AfterItem = row.Parent, row.Item
		}
	}
}

func (s *stagedThemes) metadata(section string) string {
	return filepath.Join(s.dir, section+".ndjson")
}
func (s *stagedThemes) document(hash string) string { return filepath.Join(s.dir, "doc-"+hash) }

type themeExitFact struct {
	ID            uuid.UUID  `json:"id"`
	Parent        uuid.UUID  `json:"parent"`
	ThemeID       uuid.UUID  `json:"theme_id"`
	RevisionID    uuid.UUID  `json:"revision_id"`
	Kind          string     `json:"kind"`
	Role          string     `json:"role"`
	Slot          string     `json:"slot"`
	Version       int64      `json:"version"`
	Digest        string     `json:"digest"`
	Path          string     `json:"path"`
	SHA256        string     `json:"sha256"`
	Size          *int64     `json:"size"`
	StarterDigest *string    `json:"starter_digest"`
	Starter       *string    `json:"starter_version"`
	Catalog       *uuid.UUID `json:"catalog_entry_id"`
	Release       *uuid.UUID `json:"catalog_release_id"`
}

func (s *stagedThemes) validate(ctx context.Context) error {
	s.bodies = make(map[string]exitThemeBody)
	library, revisions := make(map[uuid.UUID]themeExitFact), make(map[uuid.UUID]themeExitFact)
	current, history := make(map[uuid.UUID]string), make(map[uuid.UUID]string)
	for _, section := range themeSections {
		last := ""
		var parent uuid.UUID
		checksum := sha256.New()
		flushFiles := func() {
			if parent == uuid.Nil {
				return
			}
			digests := current
			if section == "revision-files" {
				digests = history
			}
			digests[parent] = hex.EncodeToString(checksum.Sum(nil))
			checksum.Reset()
		}
		if err := eachThemeLine(ctx, s.metadata(section), func(line []byte) error {
			var f themeExitFact
			if err := json.Unmarshal(line, &f); err != nil {
				return ErrInvalidBundle
			}
			key := ""
			switch section {
			case "library":
				if f.ID == uuid.Nil || f.Version < 1 || (f.Role != "main" && f.Role != "unpublished") {
					return ErrInvalidBundle
				}
				library[f.ID], key = f, f.ID.String()
			case "revisions":
				if f.ID == uuid.Nil || f.Version < 1 || f.Version > library[f.ThemeID].Version || !themeHash(f.Digest) {
					return ErrInvalidBundle
				}
				revisions[f.ID], key = f, f.ID.String()
			case "current-files", "revision-files":
				parents := library
				if section == "revision-files" {
					parents = revisions
				}
				asset, limit := savedThemeFileLimit(f.Path)
				if limit == 0 || parents[f.Parent].ID == uuid.Nil || !themeHash(f.SHA256) || f.Size == nil || *f.Size < 0 || *f.Size > limit {
					return ErrInvalidBundle
				}
				if f.Parent != parent {
					flushFiles()
					parent = f.Parent
				}
				b, ok := s.bodies[f.SHA256]
				if ok && b.ref.Size != *f.Size {
					return ErrInvalidBundle
				}
				hash, _ := hex.DecodeString(f.SHA256)
				// RecordThemeRevision hashes raw path, NUL and SHA-256 in C order.
				// The strictly increasing file keys below verify that order.
				io.WriteString(checksum, f.Path+"\x00")
				checksum.Write(hash)
				b.ref = assetstore.ThemeObjectRef{Hash: [sha256.Size]byte(hash), Kind: assetstore.ThemeFile, Size: *f.Size}
				b.asset = b.asset || asset
				b.document = b.document || !asset
				s.bodies[f.SHA256], key = b, f.Parent.String()+"/"+f.Path
				if !ok && !exitThemeZIPFits(len(s.bodies)) {
					return fmt.Errorf("%w: saved theme ZIP directory budget exceeded", ErrInvalidBundle)
				}
			case "origins":
				if library[f.ThemeID].ID == uuid.Nil {
					return ErrInvalidBundle
				}
				key = f.ThemeID.String()
			case "publication-slots":
				if revisions[f.RevisionID].ID == uuid.Nil || (f.Slot != "current" && f.Slot != "previous") {
					return ErrInvalidBundle
				}
				key = f.Slot
			case "provenance":
				// These IDs are facts, not authority to fetch or recreate global releases.
				if (f.Kind != "library" || library[f.ID].ID == uuid.Nil) && (f.Kind != "revisions" || revisions[f.ID].ID == uuid.Nil) {
					return ErrInvalidBundle
				}
				if (f.StarterDigest == nil) != (f.Starter == nil) || (f.Catalog == nil) != (f.Release == nil) ||
					(f.StarterDigest == nil && f.Catalog == nil) || (f.StarterDigest != nil && !themeHash(*f.StarterDigest)) ||
					(f.Catalog != nil && (*f.Catalog == uuid.Nil || *f.Release == uuid.Nil)) {
					return ErrInvalidBundle
				}
				var fields map[string]json.RawMessage
				if err := json.Unmarshal(line, &fields); err != nil || len(fields) != 6 {
					return ErrInvalidBundle
				}
				for _, name := range []string{"kind", "id", "starter_digest", "starter_version", "catalog_entry_id", "catalog_release_id"} {
					if fields[name] == nil {
						return ErrInvalidBundle
					}
				}
				if canonical, err := json.Marshal(fields); err != nil || !bytes.Equal(canonical, line) {
					return ErrInvalidBundle
				}
				key = f.Kind + ":" + f.ID.String()
			default:
				return ErrInvalidBundle
			}
			if key <= last {
				return ErrInvalidBundle
			}
			last = key
			s.rows++
			return nil
		}); err != nil {
			return fmt.Errorf("theme %s: %w", section, err)
		}
		flushFiles()
	}
	empty := digest(nil)
	matched := make(map[uuid.UUID]bool)
	for id, r := range revisions {
		actual, ok := history[id]
		if !ok {
			actual = empty
		}
		if actual != r.Digest {
			return ErrInvalidBundle
		}
		if library[r.ThemeID].Version == r.Version {
			currentDigest, ok := current[r.ThemeID]
			if !ok {
				currentDigest = empty
			}
			if currentDigest != r.Digest {
				return ErrInvalidBundle
			}
			matched[r.ThemeID] = true
		}
	}
	if len(matched) != len(library) {
		return ErrInvalidBundle
	}
	return nil
}

// Saved paths are manifest data, never ZIP names or filesystem paths. The
// editor uses engine rules; the CLI also stores a few development documents.
func savedThemeFileLimit(p string) (asset bool, limit int64) {
	if themeproto.ValidatePath(p) == nil {
		if themeproto.IsAsset(p) {
			return true, themeproto.MaxAssetBytes
		}
		return false, themeproto.MaxFileBytes
	}
	if kind, err := themedev.Classify(p); err == nil && kind == themedev.Development {
		return false, themedev.MaxDevelopmentBytes
	}
	return false, 0
}

func themeHash(value string) bool {
	sum, err := hex.DecodeString(value)
	return err == nil && len(sum) == sha256.Size && hex.EncodeToString(sum) == value
}

func eachThemeLine(ctx context.Context, name string, consume func([]byte) error) error {
	f, err := os.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	lines := bufio.NewScanner(f)
	lines.Buffer(make([]byte, 4096), 16<<10)
	for lines.Scan() {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := consume(lines.Bytes()); err != nil {
			return err
		}
	}
	return lines.Err()
}

func (s *stagedThemes) hashes() []string {
	hashes := make([]string, 0, len(s.bodies))
	for hash := range s.bodies {
		hashes = append(hashes, hash)
	}
	slices.Sort(hashes)
	return hashes
}

func (s *stagedThemes) stageDocuments(ctx context.Context, q *sqlc.Queries) error {
	hashes := s.hashes()
	for len(hashes) != 0 {
		n := min(16, len(hashes))
		page := hashes[:n]
		hashes = hashes[n:]
		p := sqlc.ExitThemeDocumentBodiesParams{}
		for _, hash := range page {
			b := s.bodies[hash]
			if b.document {
				p.Hashes, p.Sizes = append(p.Hashes, b.ref.Hash[:]), append(p.Sizes, b.ref.Size)
			}
		}
		if len(p.Hashes) == 0 {
			continue
		}
		rows, err := q.ExitThemeDocumentBodies(ctx, p)
		if err != nil || len(rows) != len(p.Hashes) {
			return errors.Join(ErrInvalidBundle, err)
		}
		for _, row := range rows {
			hash := hex.EncodeToString(row.Sha256)
			if digest(row.Body) != hash {
				return ErrInvalidBundle
			}
			if err := os.WriteFile(s.document(hash), row.Body, 0600); err != nil {
				return err
			}
		}
	}
	return nil
}

func holdExitThemes(ctx context.Context, q *sqlc.Queries, s *stagedThemes, seconds int32) error {
	if !s.primary {
		return nil
	}
	hashes := s.hashes()
	for len(hashes) != 0 {
		n := min(256, len(hashes))
		page := hashes[:n]
		hashes = hashes[n:]
		p := sqlc.HoldExitThemeGenerationsParams{HoldSeconds: seconds}
		for _, hash := range page {
			b := s.bodies[hash]
			p.Hashes, p.Sizes = append(p.Hashes, b.ref.Hash[:]), append(p.Sizes, b.ref.Size)
		}
		var rows []sqlc.ReadExitThemeGenerationsRow
		if seconds > 0 {
			claimed, err := q.HoldExitThemeGenerations(ctx, p)
			if err != nil {
				return err
			}
			for _, row := range claimed {
				rows = append(rows, sqlc.ReadExitThemeGenerationsRow(row))
			}
		} else {
			var err error
			rows, err = q.ReadExitThemeGenerations(ctx, sqlc.ReadExitThemeGenerationsParams{Hashes: p.Hashes, Sizes: p.Sizes})
			if err != nil {
				return err
			}
		}
		if len(rows) != len(page) {
			return ErrInvalidBundle
		}
		for _, row := range rows {
			hash := hex.EncodeToString(row.Sha256)
			b := s.bodies[hash]
			b.ref.Generation = row.ID
			s.bodies[hash] = b
		}
	}
	return nil
}

func materializeExitThemes(ctx context.Context, s *stagedThemes, source ThemeSource, dest string) (err error) {
	f, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	return errors.Join(writeExitThemeZIP(ctx, s, source, f), f.Close())
}

func writeExitThemeZIP(ctx context.Context, s *stagedThemes, source ThemeSource, dest io.Writer) (err error) {
	if !exitThemeZIPFits(len(s.bodies)) {
		return fmt.Errorf("%w: saved theme ZIP directory budget exceeded", ErrInvalidBundle)
	}
	z := zip.NewWriter(dest)
	defer func() { err = errors.Join(err, z.Close()) }()
	w, err := z.CreateHeader(&zip.FileHeader{Name: "store.json", Method: zip.Store})
	if err != nil {
		return err
	}
	if err = json.NewEncoder(w).Encode(map[string]int{"version": 1}); err != nil {
		return err
	}
	for _, section := range themeSections {
		w, err := z.CreateHeader(&zip.FileHeader{Name: section + ".ndjson", Method: zip.Store})
		if err != nil {
			return err
		}
		if err := writeThemeFile(ctx, s.metadata(section), w); err != nil {
			return err
		}
	}
	hashes := s.hashes()
	for len(hashes) != 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		n := 1
		bodies := [16][]byte{}
		if s.primary {
			if source.Objects == nil {
				return ErrInvalidBundle
			}
			// Bound the request fan-out and retained verified bytes. A slow
			// generation cannot serialize the whole archive under the GC hold.
			n = 0
			var size int64
			group, readCtx := errgroup.WithContext(ctx)
			for n < min(len(bodies), len(hashes)) {
				ref := s.bodies[hashes[n]].ref
				if n > 0 && size+ref.Size > 32<<20 {
					break
				}
				i := n
				group.Go(func() error {
					data, err := source.Objects.ReadGeneration(readCtx, ref)
					bodies[i] = data
					return err
				})
				size += ref.Size
				n++
			}
			if err := group.Wait(); err != nil {
				return errors.Join(ErrInvalidBundle, err)
			}
		} else {
			hash := hashes[0]
			b := s.bodies[hash]
			if b.asset {
				if source.LegacyAssets == "" {
					return ErrInvalidBundle
				}
				bodies[0], err = readThemeAsset(source.LegacyAssets, hash, b.ref.Size)
			} else {
				bodies[0], err = os.ReadFile(s.document(hash))
			}
			if err != nil || int64(len(bodies[0])) != b.ref.Size || digest(bodies[0]) != hash {
				return errors.Join(ErrInvalidBundle, err)
			}
		}
		for i, hash := range hashes[:n] {
			if err := ctx.Err(); err != nil {
				return err
			}
			w, err := z.CreateHeader(&zip.FileHeader{Name: "bodies/" + hash, Method: zip.Store})
			if err != nil {
				return err
			}
			if _, err = w.Write(bodies[i]); err != nil {
				return err
			}
		}
		hashes = hashes[n:]
	}
	return ctx.Err()
}

func readThemeAsset(dir, hash string, size int64) ([]byte, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	f, err := regularFile(root, hash)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, size+1))
}

func writeThemeFile(ctx context.Context, name string, dest io.Writer) error {
	f, err := os.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	return copyThemeBytes(ctx, dest, f)
}

func copyThemeBytes(ctx context.Context, dest io.Writer, src io.Reader) error {
	buf := make([]byte, 32<<10)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := src.Read(buf)
		if n > 0 {
			if written, e := dest.Write(buf[:n]); e != nil {
				return e
			} else if written != n {
				return io.ErrShortWrite
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}
