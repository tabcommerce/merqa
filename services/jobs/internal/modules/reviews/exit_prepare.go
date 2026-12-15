package reviews

import (
	"archive/zip"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/google/uuid"
)

// PrepareExitRestore reads the immutable reviews.zip whose outer digest the
// coordinator already verified against a trusted receipt. Both destinations
// must be distinct, empty, exclusively owned private directories; discard both
// on error. This is offline preparation, not permission to serve a download.
// No DB transaction is open and the object generation must not be live.
func PrepareExitRestore(ctx context.Context, store uuid.UUID, verifiedZIPPath, stageDir, generationDir string) error {
	if store == uuid.Nil {
		return errors.New("missing review exit store")
	}
	var previous os.FileInfo
	for _, dir := range []string{stageDir, generationDir} {
		info, err := os.Lstat(dir)
		if err != nil {
			return err
		}
		if !info.IsDir() || os.SameFile(info, previous) {
			return errors.New("review restore requires separate private directories")
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		if len(entries) != 0 {
			return errors.New("review restore destination not empty")
		}
		previous = info
	}
	z, err := zip.OpenReader(verifiedZIPPath)
	if err != nil {
		return err
	}
	defer z.Close()
	files := make(map[string]*zip.File, len(z.File))
	for _, f := range z.File {
		if !f.Mode().IsRegular() || files[f.Name] != nil {
			return errors.New("invalid or duplicate review ZIP member")
		}
		files[f.Name] = f
	}
	// Never use a path from a ZIP header for a local file. Only the two
	// fixed names and validated receipt-derived object keys are destinations.
	extract := func(name, dst string, row *exitMediaReceipt) error {
		f := files[name]
		if f == nil {
			return errors.New("missing review ZIP member")
		}
		delete(files, name)
		if row != nil && (f.Method != zip.Store || f.UncompressedSize64 != uint64(row.ActualBytes)) {
			return errors.New("invalid review ZIP media header")
		}
		r, err := f.Open()
		if err != nil {
			return err
		}
		defer r.Close()
		w, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		if row == nil {
			_, err = io.Copy(w, exitContextReader{ctx, r})
		} else {
			err = row.copyBytes(ctx, w, r)
		}
		return errors.Join(err, w.Close())
	}
	for _, name := range []string{"reviews.json", "reviews.csv"} {
		if err := extract(name, filepath.Join(stageDir, name), nil); err != nil {
			return err
		}
	}
	err = visitExitMedia(ctx, store, stageDir, func(row exitMediaReceipt, key string) error {
		dst := filepath.Join(generationDir, key)
		if err := os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
			return err
		}
		return extract("media/"+row.ID.String(), dst, &row)
	})
	if err != nil {
		return err
	}
	if len(files) != 0 {
		return errors.New("unexpected review ZIP member")
	}
	return nil
}
