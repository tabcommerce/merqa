package reviews

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/google/uuid"
	model "tabcommerce.io/domain/reviews"
)

// ExitObjectReader is the signed GET capability of the private review bucket.
type ExitObjectReader interface {
	Open(context.Context, string) (io.ReadCloser, int64, error)
}

// MaterializeExit writes an offline ZIP from a completed, immutable, private
// StageExit directory for store. Never pass an uploaded archive or directory.
// Call outside any transaction or lock; w must be private and disposable on
// error. Success verifies bytes, not permission to publish. A coordinator must
// make publication conditional on current authorization and the snapshot's
// generation, serialized with erasure/revocation; a prior check alone races.
func MaterializeExit(ctx context.Context, store uuid.UUID, localDir string, privateObjects ExitObjectReader, w io.Writer) error {
	if store == uuid.Nil || localDir == "" || w == nil {
		return errors.New("invalid review exit destination or scope")
	}
	z := zip.NewWriter(w)
	for _, name := range []string{"reviews.json", "reviews.csv"} {
		f, err := os.Open(filepath.Join(localDir, name))
		if err != nil {
			return err
		}
		entry, err := z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate})
		if err == nil {
			_, err = io.Copy(entry, exitContextReader{ctx, f})
		}
		if err = errors.Join(err, f.Close()); err != nil {
			return err
		}
	}
	// Use the same authoritative media list we just archived, not a second
	// inventory that could silently omit a missing or truncated final row.
	err := visitExitMedia(ctx, store, localDir, func(row exitMediaReceipt, key string) error {
		return row.write(ctx, key, privateObjects, z)
	})
	if err != nil {
		return err
	}
	return z.Close()
}

func visitExitMedia(ctx context.Context, store uuid.UUID, localDir string, visit func(exitMediaReceipt, string) error) error {
	f, err := os.Open(filepath.Join(localDir, "reviews.json"))
	if err != nil {
		return err
	}
	defer f.Close()
	dec := json.NewDecoder(exitContextReader{ctx, f})
	dec.UseNumber()
	// StageExit writes this exact v1 sequence, including empty arrays. Check
	// its header before opening any object, even for a metadata-only archive.
	expect := func(tokens ...json.Token) error {
		for _, want := range tokens {
			got, err := dec.Token()
			if err != nil {
				return err
			}
			if got != want {
				return errors.New("invalid review exit manifest")
			}
		}
		return nil
	}
	if err := expect(json.Delim('{'), "version", json.Number("1"), "store", store.String()); err != nil {
		return err
	}
	for _, name := range []string{"records", "receipts"} {
		if err := expect(name, json.Delim('[')); err != nil {
			return err
		}
		var row json.RawMessage // reuse one row, never decode an entire section
		for dec.More() {
			if err := dec.Decode(&row); err != nil {
				return err
			}
		}
		if err := expect(json.Delim(']')); err != nil {
			return err
		}
	}
	if err := expect("media", json.Delim('[')); err != nil {
		return err
	}
	seen := make(map[uuid.UUID]struct{})
	for dec.More() {
		var row exitMediaReceipt
		if err := dec.Decode(&row); err != nil {
			return err
		}
		if _, ok := seen[row.ID]; ok {
			return errors.New("duplicate exit media member")
		}
		seen[row.ID] = struct{}{}
		key, err := row.key(store)
		if err != nil {
			return err
		}
		if err := visit(row, key); err != nil {
			return fmt.Errorf("review exit media %s: %w", row.ID, err)
		}
	}
	if err := expect(json.Delim(']'), json.Delim('}')); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("trailing review exit data")
	}
	return ctx.Err()
}

type exitMediaReceipt struct {
	SourceID        uuid.UUID `json:"source_id"`
	ReviewID        int64     `json:"review_id"`
	ID              uuid.UUID `json:"id"`
	MediaID         int64     `json:"media_id"`
	ApprovedVersion *int64    `json:"approved_version"`
	ContentType     string    `json:"content_type"`
	ActualBytes     int64     `json:"actual_bytes"`
	ActualSHA256    string    `json:"actual_sha256"`
}

func (r exitMediaReceipt) key(store uuid.UUID) (string, error) {
	if r.MediaID < 1 || r.ApprovedVersion == nil || *r.ApprovedVersion < 0 {
		return "", model.ErrInvalidMedia
	}
	if r.ActualBytes < 1 || r.ActualBytes > model.MediaByteLimit(r.ContentType) || len(r.ActualSHA256) != sha256.Size*2 {
		return "", model.ErrInvalidMedia
	}
	digest, err := hex.DecodeString(r.ActualSHA256)
	if err != nil || hex.EncodeToString(digest) != r.ActualSHA256 {
		return "", model.ErrInvalidMedia
	}
	scope := model.MediaScope{StoreID: store, SourceID: r.SourceID, ReviewID: r.ReviewID, UploadID: r.ID}
	return scope.ValidatedKey([sha256.Size]byte(digest))
}

func (r exitMediaReceipt) write(ctx context.Context, key string, objects ExitObjectReader, z *zip.Writer) (err error) {
	if objects == nil {
		return errors.New("missing private review object reader")
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return err
	}
	body, size, err := objects.Open(ctx, key)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, body.Close()) }()
	if size != -1 && size != r.ActualBytes {
		return model.ErrInvalidMedia
	}
	entry, err := z.CreateHeader(&zip.FileHeader{Name: "media/" + r.ID.String(), Method: zip.Store})
	if err != nil {
		return err
	}
	return r.copyBytes(ctx, entry, body)
}

func (r exitMediaReceipt) copyBytes(ctx context.Context, entry io.Writer, body io.Reader) error {
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(entry, hash), io.LimitReader(exitContextReader{ctx, body}, r.ActualBytes+1))
	if err != nil {
		return err
	}
	if n != r.ActualBytes || hex.EncodeToString(hash.Sum(nil)) != r.ActualSHA256 {
		return model.ErrInvalidMedia
	}
	return ctx.Err()
}

type exitContextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r exitContextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}
