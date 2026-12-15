package reviews

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strconv"

	"github.com/google/uuid"
)

const (
	MaxReviewPhotos = 5
	MaxReviewVideos = 1
	MaxPhotoBytes   = 5 << 20
	MaxVideoBytes   = 20 << 20
)

var ErrInvalidMedia = errors.New("invalid review media")

// MediaScope identifies one server-allocated upload under a platform review.
// The caller must obtain the scope from authenticated, store-bound records,
// never from a request-supplied path, filename or bucket.
type MediaScope struct {
	StoreID, SourceID uuid.UUID
	ReviewID          int64
	UploadID          uuid.UUID
}

func (s MediaScope) valid() bool {
	return s.StoreID != uuid.Nil && s.SourceID != uuid.Nil && s.ReviewID > 0 && s.UploadID != uuid.Nil
}

func (s MediaScope) prefix() string {
	return "stores/" + s.StoreID.String() + "/reviews/" + strconv.FormatInt(s.ReviewID, 10) + "/"
}

// MediaReservation is immutable after the transaction reserving an item slot
// and shared plan bytes. Replays of a reservation must reuse all these fields.
type MediaReservation struct {
	MediaScope
	MIME   string
	Size   int64
	SHA256 [sha256.Size]byte
}

func MediaByteLimit(mime string) int64 {
	switch mime {
	case "image/jpeg", "image/png", "image/webp":
		return MaxPhotoBytes
	case "video/mp4", "video/webm":
		return MaxVideoBytes
	default:
		return 0
	}
}

func (r MediaReservation) StagingKey() (string, error) {
	if !r.valid() || r.Size < 1 || r.Size > MediaByteLimit(r.MIME) || r.SHA256 == ([sha256.Size]byte{}) {
		return "", ErrInvalidMedia
	}
	return r.prefix() + "stage/" + r.UploadID.String(), nil
}

// ValidatedMedia is a private object receipt, not an approval or a URL.
// Commit only against the same current reservation and lease, settling the
// actual Size exactly once under the shared quota. A stale or unaffordable
// result stays unreferenced for GC; it never replaces an existing reference.
type ValidatedMedia struct {
	MediaScope
	MIME   string
	Size   int64
	SHA256 [sha256.Size]byte
	Key    string
}

func (s MediaScope) ValidatedKey(digest [sha256.Size]byte) (string, error) {
	if !s.valid() || digest == ([sha256.Size]byte{}) {
		return "", ErrInvalidMedia
	}
	return s.prefix() + "validated/" + s.UploadID.String() + "/" + hex.EncodeToString(digest[:]), nil
}

// MediaReadState must be loaded afresh for each request (including range,
// download, HEAD and conditional GET). The row must still be attached to the
// same review and current source; no row after erasure means no read.
type MediaReadState struct {
	Media                         ValidatedMedia
	ReviewApproved, MediaApproved bool
}

// ReadHeaders is the final authorization check, before opening any bytes or
// returning 206/304. grant is nil for public reads; otherwise the server must
// first authorize the current owner capability or merchant for this exact
// object. requestHost comes from the trusted HTTPS listener, not a forwarded
// header; ugcHost is its configured dedicated, cookieless media host.
func (s MediaReadState) ReadHeaders(target MediaScope, grant *MediaScope, requestHost, ugcHost string) (http.Header, error) {
	m := s.Media
	key, err := target.ValidatedKey(m.SHA256)
	if err != nil || ugcHost == "" || requestHost != ugcHost || target != m.MediaScope || key != m.Key || m.Size < 1 || m.Size > MediaByteLimit(m.MIME) {
		return nil, ErrInvalidMedia
	}
	if !(s.ReviewApproved && s.MediaApproved) && (grant == nil || *grant != target) {
		return nil, ErrInvalidMedia
	}
	return http.Header{
		"Content-Type": {m.MIME}, "Cache-Control": {"private, no-store"}, "X-Content-Type-Options": {"nosniff"}, "Content-Security-Policy": {"default-src 'none'; sandbox"},
	}, nil
}
