package reviews

import (
	"bytes"
	"context"
	"crypto/sha256"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"time"

	model "tabcommerce.io/domain/reviews"
	"tabcommerce.io/platform/assetstore"
)

// MediaPublisher uses a non-public bucket, without public R2/CDN bindings.
// Upload credentials may only write the single staging key, never validated/.
type MediaPublisher struct{ Private assetstore.R2 }

// Publish runs between (not inside) the claim and completion transactions.
// Never promotes an ACL: the read gate, not the object store, owns approval.
func (p MediaPublisher) Publish(ctx context.Context, r model.MediaReservation) (model.ValidatedMedia, error) {
	return p.publish(ctx, r, nil)
}

func (p MediaPublisher) publish(ctx context.Context, r model.MediaReservation, beforePut func(context.Context, model.ValidatedMedia) error) (model.ValidatedMedia, error) {
	var zero model.ValidatedMedia
	key, err := r.StagingKey()
	if err != nil {
		return zero, err
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	reader, size, err := p.Private.Open(ctx, key)
	if err != nil {
		return zero, err
	}
	defer reader.Close()
	if size >= 0 && size != r.Size {
		return zero, model.ErrInvalidMedia
	}
	body, err := io.ReadAll(io.LimitReader(reader, r.Size+1))
	if err != nil {
		return zero, err
	}
	if int64(len(body)) != r.Size || sha256.Sum256(body) != r.SHA256 {
		return zero, model.ErrInvalidMedia
	}
	body, err = prepareReviewMedia(ctx, body, r.MIME)
	if err != nil {
		return zero, err
	}
	sum := sha256.Sum256(body)
	key, err = r.ValidatedKey(sum)
	if err != nil {
		return zero, err
	}
	receipt := model.ValidatedMedia{MediaScope: r.MediaScope, MIME: r.MIME, Size: int64(len(body)), SHA256: sum, Key: key}
	if beforePut != nil {
		if err := beforePut(ctx, receipt); err != nil {
			return zero, err
		}
	}
	// Ordinary signed PUT in the private bucket, not PutImmutable: the latter
	// marks responses publicly cacheable. Same digest means identical bytes.
	if err = p.Private.Put(ctx, key, body, r.MIME); err != nil {
		return zero, err
	}
	return receipt, nil
}

// DecodeConfig before allocation; 16 MP bounds an expanded RGBA64 raster to
// 128 MiB. Reject extreme single dimensions as well as oversized area.
func reviewDimensions(w, h int) bool {
	return w > 0 && h > 0 && w <= 8192 && h <= 8192 && int64(w)*int64(h) <= 16<<20
}

func prepareReviewMedia(ctx context.Context, body []byte, mime string) ([]byte, error) {
	if http.DetectContentType(body) != mime {
		return nil, model.ErrInvalidMedia
	}
	switch mime {
	case "image/webp":
		return cleanWebP(ctx, body)
	case "video/mp4", "video/webm":
		if err := checkVideo(ctx, body, mime); err != nil {
			return nil, err
		}
		return body, nil
	}
	if mime != "image/jpeg" && mime != "image/png" {
		return nil, model.ErrInvalidMedia
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(body))
	if err != nil || !reviewDimensions(cfg.Width, cfg.Height) {
		return nil, model.ErrInvalidMedia
	}
	im, _, err := image.Decode(bytes.NewReader(body))
	if err != nil {
		return nil, model.ErrInvalidMedia
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	out := mediaBuffer{limit: model.MaxPhotoBytes}
	if mime == "image/jpeg" {
		err = jpeg.Encode(&out, im, &jpeg.Options{Quality: 85})
	} else {
		err = png.Encode(&out, im)
	}
	if err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

type mediaBuffer struct {
	buffer bytes.Buffer
	limit  int
}

func (w *mediaBuffer) Bytes() []byte { return w.buffer.Bytes() }

func (w *mediaBuffer) Write(p []byte) (int, error) {
	if len(p) > w.limit-w.buffer.Len() {
		return 0, model.ErrInvalidMedia
	}
	return w.buffer.Write(p)
}
