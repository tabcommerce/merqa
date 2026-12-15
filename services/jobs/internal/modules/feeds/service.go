// Package feeds generates private catalogs from the native product catalog.
package feeds

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/jobs/internal/modules/storejobs"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/assetstore"
)

type version struct {
	ObjectID uuid.UUID `json:"object_id"`
	Digest   string    `json:"file_hash"`
	Size     int64     `json:"-"`
}

type publication struct {
	LinkID      uuid.UUID `json:"link_id"`
	ObjectID    uuid.UUID `json:"object_id"`
	FileHash    string    `json:"file_hash"`
	FileSize    int64     `json:"file_size"`
	Items       int32     `json:"items"`
	GeneratedAt time.Time `json:"generated_at"`
	Confirmed   bool      `json:"confirmed"`
}

const (
	// Job names this sweep in store_job_status and River.
	Job = "product_feeds"
	// StoreTimeout caps one store's feed visit.
	StoreTimeout = 10 * time.Minute
	// SweepTimeout caps one product_feeds periodic sweep.
	SweepTimeout = StoreTimeout + 2*time.Minute
)

type Service struct {
	Logger     *slog.Logger
	StagingDir string

	DB          *pgxpool.Pool
	MultiMarket bool
	Queries     *sqlc.Queries

	Objects *assetstore.ThemeObjects
}

func (s *Service) Run(ctx context.Context, stores *storejobs.Service) error {
	reclaimErr := s.reclaim(ctx)
	rows, err := s.Queries.ListDueFeedConnections(ctx, sqlc.ListDueFeedConnectionsParams{Job: Job, AsOf: pgtype.Timestamptz{Time: time.Now(), Valid: true}})
	if err != nil {
		return errors.Join(reclaimErr, err)
	}
	stores.SweepLocalStores(ctx, Job, StoreTimeout, rows, func(ctx context.Context, store uuid.UUID) error {
		return s.GenerateStore(ctx, store, nil)
	})
	return reclaimErr
}

var errFeedTooLarge = errors.New("feed exceeds byte limit")
var errStaging = errors.New("platform feed staging unavailable")

func copyBudget(size int64) time.Duration {
	const rate = 1 << 20
	return 30*time.Second + time.Duration((size+rate-1)/rate)*time.Second
}
func (s *Service) log() *slog.Logger {
	if s.Logger != nil {
		return s.Logger
	}
	return slog.Default()
}
