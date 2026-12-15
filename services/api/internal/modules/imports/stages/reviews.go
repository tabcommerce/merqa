package stages

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/modules/reviews"
)

func WriteReview(ctx context.Context, tx pgx.Tx, store uuid.UUID, target, product int64, raw json.RawMessage) (int64, error) {
	var item struct {
		Body       string
		Rating     int16
		Verified   bool
		Moderation json.Number `json:"moderation_state"`
		CreatedAt  string      `json:"created_at"`
	}
	if err := json.Unmarshal(raw, &item); err != nil {
		return 0, err
	}
	if item.Moderation != "0" && item.Moderation != "1" {
		return 0, errors.New("unknown source review moderation state")
	}
	at, err := time.Parse(time.DateTime, item.CreatedAt)
	if err != nil {
		return 0, err
	}
	return reviews.ImportHistoricalReview(ctx, tx, store, target, product, reviews.HistoricalReview{Body: item.Body, Rating: item.Rating, Approved: item.Moderation == "1", Verified: item.Verified, CreatedAt: at})
}
