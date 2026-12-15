// Package merchantmedia defines the server-owned reservation and object layout for merchant media.
package merchantmedia

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"

	"github.com/google/uuid"
)

// MaxUploadBytes bounds raster images and PDF; MaxVideoBytes bounds MP4/WebM,
// which are published without re-encoding.
const (
	MaxUploadBytes int64 = 20 << 20
	MaxVideoBytes  int64 = 100 << 20
)

var ErrInvalidUpload = errors.New("invalid media upload reservation")

// Upload is built from a verified store and a persisted, server-generated upload ID.
type Upload struct {
	StoreID     uuid.UUID
	ID          uuid.UUID
	Size        int64
	ContentType string
	SHA256      [sha256.Size]byte
}

var extensions = map[string]string{
	"image/jpeg":      ".jpg",
	"image/png":       ".png",
	"image/webp":      ".webp",
	"image/gif":       ".gif",
	"image/avif":      ".avif",
	"application/pdf": ".pdf",
	"video/mp4":       ".mp4",
	"video/webm":      ".webm",
}

// IsVideo reports a supported video type.
func IsVideo(contentType string) bool {
	return contentType == "video/mp4" || contentType == "video/webm"
}

// MaxBytes is the reservation limit for a supported type, or 0 when unsupported.
func MaxBytes(contentType string) int64 {
	switch {
	case extensions[contentType] == "":
		return 0
	case IsVideo(contentType):
		return MaxVideoBytes
	default:
		return MaxUploadBytes
	}
}

func ValidatePayload(size int64, contentType string, digest [sha256.Size]byte) error {
	if size < 1 || size > MaxBytes(contentType) || digest == ([sha256.Size]byte{}) {
		return ErrInvalidUpload
	}
	return nil
}

func (u Upload) prefix() (string, error) {
	if u.StoreID == uuid.Nil || u.ID == uuid.Nil || ValidatePayload(u.Size, u.ContentType, u.SHA256) != nil {
		return "", ErrInvalidUpload
	}
	return "stores/" + u.StoreID.String() + "/", nil
}

// StagingKey is the sole object writable by the upload reservation.
func (u Upload) StagingKey() (string, error) {
	prefix, err := u.prefix()
	if err != nil {
		return "", err
	}
	return prefix + "stage/" + u.ID.String(), nil
}

// PublicKey is content addressed under this store and upload. The digest and
// MIME type are those of the bytes the validator prepares for publication.
func (u Upload) PublicKey(publication uuid.UUID, contentType string, digest [sha256.Size]byte) (string, error) {
	prefix, err := u.prefix()
	if err != nil {
		return "", err
	}
	ext := extensions[contentType]
	if publication == uuid.Nil || ext == "" || digest == ([sha256.Size]byte{}) {
		return "", ErrInvalidUpload
	}
	return prefix + "uploads/" + publication.String() + "/" + hex.EncodeToString(digest[:]) + ext, nil
}
