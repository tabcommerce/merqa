package storeexit

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"

	"github.com/google/uuid"
	"tabcommerce.io/jobs/internal/persistence/postgres/exitrestore"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/assetstore"
)

// The outer receipt was verified before opening the ZIP. Only fixed names and
// verified content digests become local paths. The target generation is private.
func prepareExitThemes(ctx context.Context, q *sqlc.Queries, store uuid.UUID, member bundleMember, spool, root string) (*stagedThemes, error) {
	phase, err := q.ThemeStorageControl(ctx)
	if err != nil {
		return nil, err
	}
	if phase.Phase != "legacy" && phase.Phase != "primary" {
		return nil, ErrInvalidBundle
	}
	dir, err := os.MkdirTemp(spool, "theme-restore-")
	if err != nil {
		return nil, err
	}
	s := &stagedThemes{dir: dir, store: store, primary: phase.Phase == "primary", epoch: phase.Epoch}
	z, err := openExitThemeZIP(filepath.Join(spool, member.Name))
	if err != nil {
		return nil, err
	}
	defer z.Close()
	next := 0
	entry := func(name string, limit int64) (io.ReadCloser, error) {
		if next == len(z.File) || ctx.Err() != nil {
			return nil, errors.Join(ErrInvalidBundle, ctx.Err())
		}
		f := z.File[next]
		if f.Name != name || !f.Mode().IsRegular() || f.Method != zip.Store || f.CompressedSize64 != f.UncompressedSize64 || f.UncompressedSize64 > uint64(limit) {
			return nil, ErrInvalidBundle
		}
		next++
		return f.Open()
	}
	r, err := entry("store.json", 128)
	if err != nil {
		return nil, err
	}
	b, err := io.ReadAll(io.LimitReader(r, 129))
	want, _ := json.Marshal(map[string]int{"version": 1})
	if err = errors.Join(err, r.Close()); err != nil || !bytes.Equal(b, append(want, '\n')) {
		return nil, errors.Join(ErrInvalidBundle, err)
	}
	for _, section := range themeSections {
		name := section + ".ndjson"
		r, err := entry(name, member.Bytes)
		if err != nil {
			return nil, err
		}
		f, err := os.OpenFile(s.metadata(section), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			r.Close()
			return nil, err
		}
		if err = errors.Join(copyThemeBytes(ctx, f, io.LimitReader(r, member.Bytes+1)), f.Close(), r.Close()); err != nil {
			return nil, err
		}
	}
	if err := s.validate(ctx); err != nil || s.rows != member.Rows {
		return nil, errors.Join(ErrInvalidBundle, err)
	}
	storage := offlineThemeSource(root)
	assets := assetstore.Dir{Root: storage.LegacyAssets, Private: true}
	for _, hash := range s.hashes() {
		b := s.bodies[hash]
		r, err := entry("bodies/"+hash, b.ref.Size)
		if err != nil {
			return nil, err
		}
		data, err := io.ReadAll(io.LimitReader(r, b.ref.Size+1))
		if err = errors.Join(err, r.Close()); err != nil || int64(len(data)) != b.ref.Size || digest(data) != hash {
			return nil, errors.Join(ErrInvalidBundle, err)
		}
		if s.primary {
			b.ref.Generation = uuid.New()
			if err := storage.Objects.Put(ctx, b.ref, data); err != nil {
				return nil, err
			}
			s.bodies[hash] = b
			continue
		}
		if b.asset {
			if err := assets.Put(b.ref.Hash, data); err != nil {
				return nil, err
			}
		}
		if b.document {
			if err := os.WriteFile(s.document(hash), data, 0600); err != nil {
				return nil, err
			}
		}
	}
	if next != len(z.File) {
		return nil, ErrInvalidBundle
	}
	// Check the canonical member again from the new private generation, before
	// beginning any writes to PG. This also rejects alternate ZIP envelopes.
	sum := sha256.New()
	if err := writeExitThemeZIP(ctx, s, storage, sum); err != nil || hex.EncodeToString(sum.Sum(nil)) != member.SHA256 {
		return nil, errors.Join(ErrInvalidBundle, err)
	}
	return s, nil
}

func restoreExitThemes(ctx context.Context, q *exitrestore.Queries, read *sqlc.Queries, store uuid.UUID, s *stagedThemes, check string) error {
	phase := "legacy"
	if s.primary {
		phase = "primary"
	}
	if _, err := q.LockExitThemeRestorePhase(ctx, exitrestore.LockExitThemeRestorePhaseParams{Phase: phase, Epoch: s.epoch}); err != nil {
		return err
	}
	if err := restoreThemeBodies(ctx, q, s); err != nil {
		return err
	}
	writers := map[string]func([]byte) error{
		"library": func(b []byte) error {
			return q.RestoreExitThemeLibrary(ctx, b)
		},
		"revisions": func(b []byte) error {
			return q.RestoreExitThemeRevisions(ctx, b)
		},
		"current-files": func(b []byte) error {
			return q.RestoreExitThemeCurrentFiles(ctx, b)
		},
		"revision-files": func(b []byte) error {
			return q.RestoreExitThemeRevisionFiles(ctx, b)
		},
		"origins": func(b []byte) error {
			return q.RestoreExitThemeOrigins(ctx, b)
		},
		"publication-slots": func(b []byte) error {
			return q.RestoreExitThemePublicationSlots(ctx, b)
		},
		"provenance": func(b []byte) error {
			return q.RestoreExitThemeProvenance(ctx, b)
		},
	}
	for _, section := range themeSections {
		write := writers[section]
		if write == nil {
			return ErrInvalidBundle
		}
		var page []json.RawMessage
		flush := func() error {
			if len(page) == 0 {
				return nil
			}
			b, err := json.Marshal(page)
			if err != nil {
				return err
			}
			page = page[:0]
			return write(b)
		}
		if err := eachThemeLine(ctx, s.metadata(section), func(line []byte) error {
			page = append(page, slices.Clone(line))
			if len(page) == 128 {
				return flush()
			}
			return nil
		}); err != nil {
			return err
		}
		if err := flush(); err != nil {
			return err
		}
	}
	// Re-read authoritative facts from PG before making anything visible.
	// Inert provenance is re-exportable but never supplies active FK values.
	restored, err := stageExitThemes(ctx, read, store, check)
	if err != nil || restored.primary != s.primary || restored.rows != s.rows {
		return errors.Join(ErrInvalidBundle, err)
	}
	if err := holdExitThemes(ctx, read, restored, 0); err != nil {
		return err
	}
	for _, section := range themeSections {
		want, got := sha256.New(), sha256.New()
		if err := errors.Join(writeThemeFile(ctx, s.metadata(section), want), writeThemeFile(ctx, restored.metadata(section), got)); err != nil {
			return err
		}
		if !bytes.Equal(want.Sum(nil), got.Sum(nil)) {
			return ErrInvalidBundle
		}
	}
	return q.QuiesceExitThemeEdgeState(ctx)
}

func restoreThemeBodies(ctx context.Context, q *exitrestore.Queries, s *stagedThemes) error {
	hashes := s.hashes()
	for len(hashes) != 0 {
		n := min(16, len(hashes))
		page := hashes[:n]
		hashes = hashes[n:]
		p := exitrestore.RestoreExitThemeGenerationsParams{}
		docs := exitrestore.RestoreExitThemeDocumentsParams{}
		for _, hash := range page {
			b := s.bodies[hash]
			if s.primary {
				p.Ids, p.Hashes, p.Sizes = append(p.Ids, b.ref.Generation), append(p.Hashes, b.ref.Hash[:]), append(p.Sizes, b.ref.Size)
			} else if b.document {
				body, err := os.ReadFile(s.document(hash))
				if err != nil {
					return err
				}
				docs.Hashes, docs.Bodies = append(docs.Hashes, b.ref.Hash[:]), append(docs.Bodies, body)
			}
		}
		if len(p.Ids) > 0 {
			if err := q.RestoreExitThemeGenerations(ctx, p); err != nil {
				return err
			}
		}
		if len(docs.Hashes) > 0 {
			if err := q.RestoreExitThemeDocuments(ctx, docs); err != nil {
				return err
			}
		}
	}
	return nil
}
