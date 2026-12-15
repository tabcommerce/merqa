package mediapublish

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/domain/merchantmedia"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/assetstore"
)

type Worker struct {
	DB         *pgxpool.Pool
	Stage      assetstore.R2
	Public     assetstore.R2
	PublicBase string
	PDFTool    string
	RasterTool string
	Now        func() time.Time
}

const publishConcurrency = 4

const (
	// imageBudget and videoBudget bound one publication's transfers; videoLease is the claim a video
	// holds (ClaimMediaPublications: five minutes for video, 90 seconds otherwise).
	imageBudget = 45 * time.Second
	videoBudget = 4 * time.Minute
	videoLease  = 5 * time.Minute
	// JobTimeout is the merchant_media_publish task's timeout: longer than the video budget, so a
	// video transfer is never cut by the task, and within the video lease.
	JobTimeout = videoBudget + 30*time.Second
	// recordTimeout bounds the database writes that follow a transfer; they run even when the
	// worker's own context has ended, so an outcome is never lost to the deadline.
	recordTimeout = 10 * time.Second
)

func (s Worker) Run(ctx context.Context) error {
	q := sqlc.New(s.DB)
	if err := q.ReclaimExpiredMediaBatch(ctx, pgTime(s.clock())); err != nil {
		return err
	}
	lease := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	jobs, err := q.ClaimMediaPublications(ctx, sqlc.ClaimMediaPublicationsParams{LeaseID: lease, NowAt: pgTime(s.clock())})
	if err != nil {
		return err
	}
	var (
		mu      sync.Mutex
		failure error
		wg      sync.WaitGroup
		slots   = make(chan struct{}, publishConcurrency)
	)
	for _, job := range jobs {
		slots <- struct{}{}
		wg.Add(1)
		go func(job sqlc.ClaimMediaPublicationsRow) {
			defer func() { <-slots; wg.Done() }()
			// A panic is this upload's failure (its lease expires and it is claimed again), not the end of the process.
			defer func() {
				if r := recover(); r != nil {
					mu.Lock()
					failure = errors.Join(failure, fmt.Errorf("media publication panicked: %v", r))
					mu.Unlock()
				}
			}()
			if err := s.publish(ctx, q, sqlc.ClaimMediaPublicationRow(job), lease); err != nil {
				mu.Lock()
				failure = errors.Join(failure, err)
				mu.Unlock()
			}
		}(job)
	}
	wg.Wait()
	return errors.Join(failure, s.cleanup(ctx, q))
}

func (s Worker) publish(ctx context.Context, q *sqlc.Queries, job sqlc.ClaimMediaPublicationRow, lease pgtype.UUID) error {
	upload := stagedUpload(job.StoreID, job.ID, job.BodyBytes, job.ContentType, job.SourceSha256)
	// Video claims hold a five-minute lease (ClaimMediaPublications); its transfers stay inside it.
	budget := imageBudget
	if merchantmedia.IsVideo(job.ContentType) {
		budget = videoBudget
	}
	ioCtx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	post, cancelPost := context.WithTimeout(context.WithoutCancel(ctx), recordTimeout)
	defer cancelPost()
	publisher := mediaPublisher{stage: s.Stage, public: s.Public, pdf: s.PDFTool, raster: s.RasterTool}
	file, err := publisher.prepare(ioCtx, upload, job.PublicationID)
	defer file.close()
	if errors.Is(err, errInvalidMedia) || (err == nil && job.PublicKey != "" && job.PublicKey != file.key) {
		return s.release(post, job.StoreID, func(tx *sqlc.Queries) (int64, error) {
			released, err := tx.RejectClaimedMedia(post, sqlc.RejectClaimedMediaParams{ID: job.ID, LeaseID: lease})
			if errors.Is(err, pgx.ErrNoRows) {
				return 0, nil
			}
			return released, err
		})
	}
	if err == nil && ctx.Err() != nil {
		err = ctx.Err() // prepared, but stopped before the public write
	}
	if err == nil {
		changed, recordErr := q.RecordMediaPublicationKey(post, sqlc.RecordMediaPublicationKeyParams{PublicKey: file.key, ID: job.ID, LeaseID: lease, NowAt: pgTime(s.clock())})
		if recordErr != nil || changed == 0 {
			return recordErr
		}
		err = file.put(ioCtx, s.Public)
	}
	if err != nil {
		if ctx.Err() != nil {
			// Jobs stopped this run, not the upload: hand the claim back without spending its attempt.
			return q.RequeueMediaPublication(post, sqlc.RequeueMediaPublicationParams{ID: job.ID, LeaseID: lease, RetryAt: s.clock()})
		}
		delay := min(time.Duration(job.ValidationAttempts)*15*time.Second, 2*time.Minute)
		return q.RetryMediaPublication(post, sqlc.RetryMediaPublicationParams{ID: job.ID, LeaseID: lease, RetryAt: s.clock().Add(delay)})
	}
	// A completed public write is finalized even if the run is ending.
	return s.finalizeReady(post, job.StoreID, job.ID, lease, file.key, file.bytes(), job.BodyBytes)
}

func (s Worker) finalizeReady(ctx context.Context, store, id uuid.UUID, lease pgtype.UUID, publicKey string, publishedBytes, reservedBytes int64) error {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	q := sqlc.New(tx)
	if _, err := q.LockMediaUsage(ctx); errors.Is(err, pgx.ErrNoRows) {
		return nil // Store exit removed the ledger.
	} else if err != nil {
		return err
	}
	changed, err := q.ReadyMediaPublication(ctx, sqlc.ReadyMediaPublicationParams{PublicKey: publicKey, PublishedBytes: publishedBytes, ID: id, LeaseID: lease, NowAt: pgTime(s.clock())})
	if err != nil {
		return err
	}
	if changed == 0 {
		return nil
	}
	if err := q.RegisterPublishedMedia(ctx, sqlc.RegisterPublishedMediaParams{ID: id, PublicUrl: s.PublicBase + "/" + publicKey}); err != nil {
		return err
	}
	if publishedBytes != reservedBytes {
		if err := q.AdjustMediaBytes(ctx, publishedBytes-reservedBytes); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// Lock usage first, in the same order as API reservation. No object storage
// requests happen inside this transaction.
func (s Worker) release(ctx context.Context, store uuid.UUID, update func(*sqlc.Queries) (int64, error)) error {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	q := sqlc.New(tx)
	if _, err := q.LockMediaUsage(ctx); errors.Is(err, pgx.ErrNoRows) {
		return nil // Store exit removed the ledger.
	} else if err != nil {
		return err
	}
	released, err := update(q)
	if err != nil {
		return err
	}
	if released != 0 {
		if err := q.ReleaseMediaBytes(ctx, released); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (s Worker) cleanup(ctx context.Context, q *sqlc.Queries) error {
	finished, err := q.StagedMediaForCleanup(ctx, pgTime(s.clock()))
	if err != nil {
		return err
	}
	var failure error
	cleaned := sqlc.MarkMediaStagesCleanedParams{}
	for _, row := range finished {
		upload := stagedUpload(row.StoreID, row.ID, row.BodyBytes, row.ContentType, row.SourceSha256)
		key, err := upload.StagingKey()
		if err != nil {
			failure = errors.Join(failure, err)
			continue
		}
		if row.State != "ready" && row.PublicKey != "" {
			// An ambiguous PUT may have created the exact unadvertised key recorded under the lease.
			if err := s.Public.Delete(ctx, row.PublicKey); err != nil {
				failure = errors.Join(failure, err)
				continue
			}
		}
		if err := s.Stage.Delete(ctx, key); err != nil {
			failure = errors.Join(failure, err)
			continue
		}
		cleaned.Ids = append(cleaned.Ids, row.ID)

		cleaned.ExpectedStates = append(cleaned.ExpectedStates, row.State)
	}
	if len(cleaned.Ids) == 0 {
		return failure
	}
	return errors.Join(failure, q.MarkMediaStagesCleaned(ctx, cleaned))
}

func stagedUpload(store, id uuid.UUID, size int64, contentType string, digest []byte) merchantmedia.Upload {
	upload := merchantmedia.Upload{StoreID: store, ID: id, Size: size, ContentType: contentType}
	copy(upload.SHA256[:], digest)
	return upload
}

func (s Worker) clock() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func pgTime(t time.Time) pgtype.Timestamptz {
	return pgtype.Timestamptz{Time: t, Valid: true}
}
