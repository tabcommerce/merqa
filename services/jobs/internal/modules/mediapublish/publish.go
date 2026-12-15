package mediapublish

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"tabcommerce.io/domain/merchantmedia"
	"tabcommerce.io/platform/assetstore"
)

type mediaPublisher struct {
	stage, public assetstore.R2
	pdf, raster   string
}

func (p mediaPublisher) prepare(ctx context.Context, task merchantmedia.Upload, publicationID uuid.UUID) (publication, error) {
	if strings.EqualFold(p.stage.Bucket, p.public.Bucket) {
		return publication{}, errors.New("media publication requires separate staging and public buckets")
	}
	stageKey, err := task.StagingKey()
	if err != nil {
		return publication{}, errInvalidMedia
	}
	input, _, err := p.stage.Open(ctx, stageKey)
	if err != nil {
		return publication{}, fmt.Errorf("open staged media: %w", err)
	}
	defer input.Close()
	var file publication
	switch {
	case task.ContentType == "application/pdf":
		file, err = preparePDF(ctx, p.pdf, input, task.Size, task.SHA256)
	case merchantmedia.IsVideo(task.ContentType):
		file, err = prepareVideo(ctx, input, task.Size, task.SHA256, task.ContentType)
	default:
		file, err = prepareRaster(ctx, p.raster, input, task.Size, task.SHA256, task.ContentType)
	}
	if err != nil {
		return publication{}, err
	}
	digest := file.digest
	if file.file == nil {
		digest = sha256.Sum256(file.body)
	}
	file.key, err = task.PublicKey(publicationID, file.contentType, digest)
	if err != nil {
		file.close()
	}
	return file, err
}
