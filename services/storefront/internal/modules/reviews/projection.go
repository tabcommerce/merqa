package reviews

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"

	"github.com/google/uuid"

	model "tabcommerce.io/domain/reviews"
	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
)

// PublicProduct is resolved by the catalog, never decoded from the shopper's request.
type PublicProduct struct {
	Store          uuid.UUID
	ID             int64
	Name           string
	ReviewsAllowed bool
}

// Projection serves the v2 public list and product-page SSR from the same snapshot.
type Projection struct {
	DB      sqlc.DBTX
	UGCHost string // dedicated host from service configuration, not request headers
}

func (p Projection) List(ctx context.Context, product PublicProduct, f Filter) (model.List, error) {
	return ListSnapshot(ctx, sqlc.New(p.DB), p.UGCHost, product, f)
}

// ListSnapshot uses the catalog transaction that established product visibility.
func ListSnapshot(ctx context.Context, q *sqlc.Queries, ugcHost string, product PublicProduct, f Filter) (model.List, error) {
	if product.Store == uuid.Nil || product.ID < 1 || (f.ProductID != 0 && f.ProductID != product.ID) || f.Page < 0 || f.Page > 10000 || f.Rating < 0 || f.Rating > 5 {
		return model.List{}, errors.New("invalid review projection scope or filter")
	}
	page := max(1, f.Page)
	out := model.List{Page: page, Items: []model.Review{}, ReviewsAllowed: product.ReviewsAllowed, RatingCounts: map[string]int{"1": 0, "2": 0, "3": 0, "4": 0, "5": 0}}
	r, err := q.PublicReviewProjection(ctx, sqlc.PublicReviewProjectionParams{ProductID: product.ID, Stars: int16(f.Rating), MediaOnly: f.MediaOnly, StartAt: int32((page - 1) * 10)})
	if err != nil {
		return model.List{}, err
	}
	if err = json.Unmarshal(r.RatingCounts, &out.RatingCounts); err != nil {
		return model.List{}, err
	}
	var sum, n int
	for i := 1; i <= 5; i++ {
		count := out.RatingCounts[strconv.Itoa(i)]
		n += count
		sum += i * count
	}
	if n > 0 {
		out.Average = float64(sum) / float64(n)
	}
	if ugcHost == "" && f.MediaOnly {
		return out, nil
	}
	if err = json.Unmarshal(r.Items, &out.Items); err != nil {
		return model.List{}, err
	}
	for i := range out.Items {
		out.Items[i].ProductName = product.Name
		if ugcHost == "" {
			out.Items[i].Media = []model.Media{}
			continue
		}
		for j := range out.Items[i].Media {
			m := &out.Items[i].Media[j]
			m.URL = "https://" + ugcHost + "/reviews/" + product.Store.String() + "/" + strconv.FormatInt(m.ID, 10)
		}
	}
	out.Total = int(r.Total)
	out.Pages = (out.Total + 9) / 10
	return out, nil
}

// DownloadObject resolves the visible product and approved media in one statement before R2 I/O.
func (p Projection) DownloadObject(ctx context.Context, store uuid.UUID, id int64) (model.ValidatedMedia, error) {
	r, err := sqlc.New(p.DB).PublicReviewMediaObject(ctx, id)
	if err != nil {
		return model.ValidatedMedia{}, err
	}
	if len(r.ActualSha256) != 32 {
		return model.ValidatedMedia{}, ErrMediaNotVisible
	}
	o := model.ValidatedMedia{MediaScope: model.MediaScope{StoreID: store, SourceID: r.SourceID, ReviewID: r.ReviewID, UploadID: r.UploadID}, MIME: r.ContentType, Size: r.ActualBytes, SHA256: [32]byte(r.ActualSha256)}
	o.Key, err = o.ValidatedKey(o.SHA256)
	return o, err
}
