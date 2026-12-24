package products

import (
	"context"
	"io"

	"github.com/google/uuid"

	"tabcommerce.io/domain/downloads"
)

func (s *Service) UploadDigital(ctx context.Context, key uuid.UUID, name string, r io.ReaderAt, size int64) (downloads.DigitalFile, error) {
	return downloads.Upload(ctx, s.deps.DB, key, name, r, size)
}

func (s *Service) DigitalOffers(ctx context.Context, id int64) ([]downloads.DigitalOffer, error) {
	return downloads.ReadOffers(ctx, s.deps.DB, id)
}
