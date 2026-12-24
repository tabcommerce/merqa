package support

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	db "tabcommerce.io/domain/support/internal/supportdb"
)

var ErrDailyQuota = errors.New("support upload quota reached")

type CapacityChange struct {
	RetentionDays    int32  `json:"retention_days" enum:"30,90,180,365"`
	DailyUploadBytes int64  `json:"daily_upload_bytes" minimum:"5242880" maximum:"1099511627776"`
	ExpectedVersion  int64  `json:"expected_version" minimum:"0"`
	IdempotencyKey   string `json:"idempotency_key,omitempty" maxLength:"96"`
	ConfirmExpiry    bool   `json:"confirm_expiry,omitempty"`
}

type CapacityPolicy struct {
	Version          int64 `json:"version"`
	RetentionDays    int32 `json:"retention_days"`
	DailyUploadBytes int64 `json:"daily_upload_bytes"`
}

type CapacityImpact struct {
	ExpiringMessages      int64 `json:"expiring_messages"`
	ExpiringConversations int64 `json:"expiring_conversations"`
	ExpiringTextBytes     int64 `json:"expiring_text_bytes"`
	RequiresConfirmation  bool  `json:"requires_confirmation"`
}

type CapacityDay struct {
	Day             string     `json:"day"`
	UploadedBytes   int64      `json:"uploaded_bytes"`
	SampledAt       *time.Time `json:"sampled_at,omitempty"`
	TextBytes       int64      `json:"text_bytes"`
	AttachmentBytes int64      `json:"attachment_bytes"`
}

type Capacity struct {
	Policy          CapacityPolicy `json:"policy"`
	UploadedBytes   int64          `json:"uploaded_bytes"`
	Warning         bool           `json:"warning"`
	TextBytes       int64          `json:"text_bytes"`
	AttachmentBytes int64          `json:"attachment_bytes"`
	Days            []CapacityDay  `json:"days"`
}

// Capacity reports logical payload sizes. Daily upload charges include failed
// object writes and are independent of today's retained file snapshot.
func (s *Service) Capacity(ctx context.Context) (Capacity, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	q := db.New(s.db)
	p, err := q.ReadCapacity(ctx)
	if err != nil {
		return Capacity{}, err
	}
	current, err := q.UsageNow(ctx)
	if err != nil {
		return Capacity{}, err
	}
	days, err := q.UsageTrend(ctx)
	if err != nil {
		return Capacity{}, err
	}
	out := Capacity{
		Policy:        CapacityPolicy{p.Version, p.RetentionDays, p.DailyUploadBytes},
		UploadedBytes: current.UploadedBytes, Warning: current.UploadedBytes*5 >= p.DailyUploadBytes*4,
		TextBytes: current.TextBytes, AttachmentBytes: current.AttachmentBytes, Days: make([]CapacityDay, 0, len(days)),
	}
	for _, r := range days {
		day := CapacityDay{Day: r.Day.Time.UTC().Format(time.DateOnly), UploadedBytes: r.UploadedBytes, TextBytes: r.TextBytes, AttachmentBytes: r.AttachmentBytes}
		if r.SampledAt.Valid {
			day.SampledAt = &r.SampledAt.Time
		}
		out.Days = append(out.Days, day)
	}
	return out, nil
}

func (c CapacityChange) valid() bool {
	switch c.RetentionDays {
	case 30, 90, 180, 365:
		return c.ExpectedVersion >= 0 && c.DailyUploadBytes >= 5<<20 && c.DailyUploadBytes <= 1<<40
	}
	return false
}

func (s *Service) PreviewCapacity(ctx context.Context, c CapacityChange) (CapacityImpact, error) {
	if !c.valid() {
		return CapacityImpact{}, ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	q := db.New(s.db)
	p, err := q.ReadCapacity(ctx)
	if err != nil {
		return CapacityImpact{}, err
	}
	if c.RetentionDays >= p.RetentionDays {
		return CapacityImpact{}, nil
	}
	r, err := q.CapacityImpact(ctx, c.RetentionDays)
	if err != nil {
		return CapacityImpact{}, err
	}
	return CapacityImpact{ExpiringMessages: r.ExpiringMessages, ExpiringConversations: r.ExpiringConversations, ExpiringTextBytes: r.ExpiringTextBytes, RequiresConfirmation: true}, nil
}

// An explicit confirmation is required on every reduction. Preview counts
// describe the instant of the read and may increase before the change.
func (s *Service) ChangeCapacity(ctx context.Context, owner uuid.UUID, c CapacityChange) (CapacityPolicy, error) {
	if owner == uuid.Nil {
		return CapacityPolicy{}, ErrForbidden
	}
	if !c.valid() || !validKey(c.IdempotencyKey) {
		return CapacityPolicy{}, ErrInvalid
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return CapacityPolicy{}, err
	}
	defer tx.Rollback(context.Background())
	q := db.New(tx)
	p, err := q.LockCapacity(ctx)
	if err != nil {
		return CapacityPolicy{}, err
	}
	prior, err := q.CapacityReceipt(ctx, db.CapacityReceiptParams{ActorID: owner, ClientKey: c.IdempotencyKey})
	if err == nil {
		if prior.Version-1 != c.ExpectedVersion || prior.RetentionDays != c.RetentionDays || prior.DailyUploadBytes != c.DailyUploadBytes || prior.ConfirmExpiry != c.ConfirmExpiry {
			return CapacityPolicy{}, ErrConflict
		}
		return CapacityPolicy{prior.Version, prior.RetentionDays, prior.DailyUploadBytes}, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return CapacityPolicy{}, err
	}
	if c.ExpectedVersion != p.Version {
		return CapacityPolicy{}, ErrConflict
	}
	if c.RetentionDays < p.RetentionDays && !c.ConfirmExpiry {
		return CapacityPolicy{}, ErrInvalid
	}
	if err = q.ChangeCapacity(ctx, db.ChangeCapacityParams{Days: c.RetentionDays, DailyUploadBytes: c.DailyUploadBytes}); err != nil {
		return CapacityPolicy{}, err
	}
	if err = q.RecordCapacity(ctx, db.RecordCapacityParams{Version: p.Version + 1, ActorID: owner, ClientKey: c.IdempotencyKey, RetentionDays: c.RetentionDays, DailyUploadBytes: c.DailyUploadBytes, ConfirmExpiry: c.ConfirmExpiry}); err != nil {
		return CapacityPolicy{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return CapacityPolicy{}, err
	}
	return CapacityPolicy{p.Version + 1, c.RetentionDays, c.DailyUploadBytes}, nil
}

func (s *Service) charge(ctx context.Context, n int64) error {
	count, err := db.New(s.db).ChargeUpload(ctx, n)
	if err != nil {
		return err
	}
	if count != 1 {
		return ErrDailyQuota
	}
	return nil
}
