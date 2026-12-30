package storeexit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"hash"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/google/uuid"
	"golang.org/x/sync/errgroup"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/exportzip"
)

// uploadPage bounds the receipt arrays and keeps the lease fixed from
// the first write. GC records precede PUT, including an uncertain PUT.
type uploadPage struct {
	a            *Archiver
	q            *sqlc.Queries
	store, token uuid.UUID
	dir          string
	files        []archiveFile
	total        int64
	count        int32
	media        bool
}

func (u *uploadPage) add(ctx context.Context, f archiveFile) error {
	if f.bytes < 1 || f.bytes > partBytes {
		return ErrInvalidBundle
	}
	u.files = append(u.files, f)
	if len(u.files) == 128 {
		return u.flush(ctx)
	}
	return nil
}

func (u *uploadPage) flush(ctx context.Context) error {
	if len(u.files) == 0 {
		return nil
	}
	puts := sqlc.RecordExitArchivePutsParams{FirstPage: u.count == 0, Token: u.token, UploadSeconds: int32(archiveUploadLease / time.Second)}
	for _, f := range u.files {
		puts.Names = append(puts.Names, f.name)
		puts.Sizes = append(puts.Sizes, f.bytes)
		puts.Digests = append(puts.Digests, f.sha256[:])
	}
	n, err := u.q.RecordExitArchivePuts(ctx, puts)
	if err != nil {
		return err
	}
	if n != int64(len(u.files)) {
		return ErrArchiveLease
	}
	send := func(ctx context.Context, f archiveFile) error {
		key := archiveKey(u.store, u.token, f.name)
		if err := u.a.put(ctx, key, filepath.Join(u.dir, f.name), f); err != nil {
			return err
		}
		// An immutable PUT may also acknowledge an existing object. Check
		// the bytes that a subsequent owner download would actually receive.
		body, size, err := u.a.Objects.Open(ctx, key)
		if err != nil {
			return err
		}
		h := sha256.New()
		read, err := io.Copy(h, io.LimitReader(body, f.bytes+1))
		if err = errors.Join(err, body.Close()); err != nil {
			return err
		}
		if size >= 0 && size != f.bytes || read != f.bytes || [32]byte(h.Sum(nil)) != f.sha256 {
			return ErrInvalidBundle
		}
		return nil
	}
	// Only media pages fan out. Wait for every readback before sending
	// index pages or the root. All readers stream from the private spool.
	if u.media {
		group, uploadCtx := errgroup.WithContext(ctx)
		group.SetLimit(4)
		for _, f := range u.files {
			group.Go(func() error { return send(uploadCtx, f) })
		}
		if err := group.Wait(); err != nil {
			return err
		}
	} else {
		for _, f := range u.files {
			if err := send(ctx, f); err != nil {
				return err
			}
		}
	}
	for _, f := range u.files {
		u.total += f.bytes
		u.count++
	}
	matched, err := u.q.CheckExitArchivePuts(ctx, sqlc.CheckExitArchivePutsParams{Token: u.token, Names: puts.Names, Sizes: puts.Sizes, Digests: puts.Digests})
	if err != nil {
		return err
	}
	if int(matched) != len(u.files) {
		return ErrInvalidBundle
	}
	u.files = u.files[:0]
	return nil
}

// stageLibrary freezes each content-addressed source after the database
// snapshot closes. A missing or replaced object invalidates the generation.
func (a *Archiver) stageLibrary(ctx context.Context, m bundleManifest, dir string) error {
	if len(m.Media) == 0 {
		return nil
	}
	lib, err := OpenLibrary(ctx, a.DB, m.Store, a.SealingKey)
	if err != nil {
		return err
	}
	return lib.stage(ctx, m, dir)
}

// Keep four independent streams in flight. Each item owns its indexed path,
// and the spool cannot be removed until every reader and writer has closed.
func (lib Library) stage(ctx context.Context, m bundleManifest, dir string) error {
	group, readCtx := errgroup.WithContext(ctx)
	group.SetLimit(4)
	for i, item := range m.Media {
		if readCtx.Err() != nil {
			break
		}
		group.Go(func() error {
			w := partWriter{dir: dir, index: i}
			err := lib.CopyVerified(readCtx, m.Store, item, &w)
			return errors.Join(err, w.close())
		})
	}
	if err := group.Wait(); err != nil {
		return err
	}
	return ctx.Err()
}

type partWriter struct {
	dir         string
	index, part int
	size        int64
	out         *os.File
}

func (w *partWriter) close() error {
	if w.out == nil {
		return nil
	}
	err := w.out.Close()
	w.out = nil
	return err
}
func (w *partWriter) Write(p []byte) (int, error) {
	total := 0
	for len(p) > 0 {
		if w.out == nil {
			f, err := os.OpenFile(filepath.Join(w.dir, libraryPartName(w.index, w.part)), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if err != nil {
				return total, err
			}
			w.out, w.size = f, 0
			w.part++
		}
		n, err := w.out.Write(p[:min(int64(len(p)), partBytes-w.size)])
		w.size += int64(n)
		total += n
		if err != nil {
			return total, err
		}
		p = p[n:]
		if w.size == partBytes {
			if err = w.close(); err != nil {
				return total, err
			}
		}
	}
	return total, nil
}

func (u *uploadPage) staged(ctx context.Context, root *os.Root, name string, size int64, whole hash.Hash) error {
	f, err := regularFile(root, name)
	if err != nil {
		return err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(h, whole), io.LimitReader(f, size+1))
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if n != size {
		return ErrInvalidBundle
	}
	return u.add(ctx, archiveFile{name, n, [32]byte(h.Sum(nil))})
}

// Walk only authenticated entries. Every logical file precedes the
// index pages, and the root is always the last object sent.
func (u *uploadPage) upload(ctx context.Context, root *os.Root, m bundleManifest, receipt string) error {
	for _, member := range m.Members {
		for _, part := range member.Parts {
			sum, err := hex.DecodeString(part.SHA256)
			if err != nil || len(sum) != sha256.Size {
				return ErrInvalidBundle
			}
			if err = u.add(ctx, archiveFile{part.Name, part.Bytes, [32]byte(sum)}); err != nil {
				return err
			}
		}
	}
	if len(m.Media) > 0 {
		if err := u.flush(ctx); err != nil {
			return err
		}
		u.media = true
	}
	for i, item := range m.Media {
		h := sha256.New()
		for part, left := 0, item.Size; left > 0; part++ {
			size := min(left, partBytes)
			if err := u.staged(ctx, root, libraryPartName(i, part), size, h); err != nil {
				return err
			}
			left -= size
		}
		if hex.EncodeToString(h.Sum(nil)) != item.SHA256 {
			return ErrInvalidBundle
		}
	}
	if u.media {
		if err := u.flush(ctx); err != nil {
			return err
		}
		u.media = false
	}
	if m.Index != nil {
		err := m.Index.Walk(func(name, expected string) ([]byte, error) {
			in, err := regularFile(root, name)
			if err != nil {
				return nil, err
			}
			defer in.Close()
			raw, err := io.ReadAll(io.LimitReader(in, exportzip.PageBytes+1))
			if err != nil || len(raw) > exportzip.PageBytes || digest(raw) != expected {
				return nil, ErrInvalidBundle
			}
			return raw, u.add(ctx, archiveFile{name, int64(len(raw)), sha256.Sum256(raw)})
		}, func(exportzip.Part) error { return nil }, func(int, MediaFile) error { return nil })
		if err != nil {
			return err
		}
	}
	raw, err := root.ReadFile("manifest.json")
	if err != nil {
		return err
	}
	if digest(raw) != receipt {
		return ErrInvalidBundle
	}
	if err = u.add(ctx, archiveFile{"manifest.json", int64(len(raw)), sha256.Sum256(raw)}); err != nil {
		return err
	}
	return u.flush(ctx)
}
