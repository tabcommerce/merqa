package themes

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

type ScheduleRequest struct {
	PublishRequest
	RunAt time.Time `json:"run_at"`
}
type ScheduledPublication struct {
	OperationID string    `json:"operation_id"`
	ThemeID     string    `json:"theme_id"`
	RevisionID  string    `json:"revision_id"`
	Version     int64     `json:"version"`
	RunAt       time.Time `json:"run_at"`
	State       string    `json:"state"`
	LastError   string    `json:"last_error"`
	CreatedAt   time.Time `json:"created_at"`
}

var ErrScheduleTime = errors.New("choose a publication time between one minute and 90 days ahead")
var ErrSchedulePending = errors.New("cancel the store's pending publication before scheduling another")

func scheduleDTO(r sqlc.ThemeSchedule) ScheduledPublication {
	return ScheduledPublication{OperationID: r.ID.String(), ThemeID: r.ThemeID.String(), RevisionID: r.RevisionID.String(), Version: r.ThemeVersion, RunAt: r.RunAt, State: r.State, LastError: r.LastError, CreatedAt: r.CreatedAt}
}
func (s *Service) SchedulePublication(ctx context.Context, store, theme uuid.UUID, req ScheduleRequest) (ScheduledPublication, error) {
	if req.OperationID == uuid.Nil || req.RevisionID == uuid.Nil {
		return ScheduledPublication{}, ErrPublicationChanged
	}
	req.RunAt = req.RunAt.UTC()
	raw, _ := json.Marshal(req)
	identity, _ := json.Marshal(struct {
		Theme   uuid.UUID
		Request ScheduleRequest
	}{theme, req})
	hash := sumOf(identity)
	q := sqlc.New(s.deps.DB)
	old, e := q.GetThemeSchedule(ctx, req.OperationID)
	if e == nil {
		if !bytes.Equal(hash, old.RequestHash) {
			return ScheduledPublication{}, ErrPublicationChanged
		}
		return scheduleDTO(old), nil
	}
	if !errors.Is(e, pgx.ErrNoRows) {
		return ScheduledPublication{}, e
	}
	now := time.Now()
	if req.RunAt.Before(now.Add(time.Minute)) || req.RunAt.After(now.Add(90*24*time.Hour)) {
		return ScheduledPublication{}, ErrScheduleTime
	}
	review, e := s.PublicationReview(ctx, store, theme, req.RevisionID)
	if e != nil {
		return ScheduledPublication{}, e
	}
	if e = validatePublication(review, req.PublishRequest); e != nil {
		return ScheduledPublication{}, e
	}
	_, docs, e := s.Documents(ctx, store, theme)
	if e != nil {
		return ScheduledPublication{}, e
	}
	mem := memTheme{docs: map[string][]byte{}}
	for _, d := range docs {
		mem.docs[d.Path] = d.Content
	}
	required, e := requiresCustomData(ctx, mem)
	if e != nil {
		return ScheduledPublication{}, e
	}
	var out ScheduledPublication
	e = s.inTx(ctx, store, func(q *sqlc.Queries) error {
		old, e := q.GetThemeSchedule(ctx, req.OperationID)
		if e == nil {
			if !bytes.Equal(hash, old.RequestHash) {
				return ErrPublicationChanged
			}
			out = scheduleDTO(old)
			return nil
		}
		if !errors.Is(e, pgx.ErrNoRows) {
			return e
		}
		if _, e = q.LockStoreThemes(ctx); e != nil {
			return e
		}
		review, e := publicationReview(ctx, q, store, theme, req.RevisionID)
		if e != nil {
			return e
		}
		if e = validatePublication(review, req.PublishRequest); e != nil {
			return e
		}
		pending, e := q.HasPendingThemeSchedule(ctx)
		if e != nil {
			return e
		}
		if pending {
			return ErrSchedulePending
		}
		row, e := q.CreateThemeSchedule(ctx, sqlc.CreateThemeScheduleParams{ID: req.OperationID, ThemeID: theme, RevisionID: req.RevisionID, ThemeVersion: review.Candidate.Version, Request: raw, RequestHash: hash, RequiresCustomData: required, RunAt: req.RunAt})
		out = scheduleDTO(row)
		return e
	})
	return out, e
}
func (s *Service) ScheduleStatus(ctx context.Context, store, operation uuid.UUID) (ScheduledPublication, error) {
	r, e := sqlc.New(s.deps.DB).GetThemeSchedule(ctx, operation)
	return scheduleDTO(r), notFound(e)
}
func (s *Service) ScheduleList(ctx context.Context, store uuid.UUID) ([]ScheduledPublication, error) {
	rows, e := sqlc.New(s.deps.DB).ListThemeSchedules(ctx)
	out := make([]ScheduledPublication, 0, len(rows))
	for _, r := range rows {
		out = append(out, scheduleDTO(r))
	}
	return out, e
}
func (s *Service) CancelSchedule(ctx context.Context, store, operation uuid.UUID) (ScheduledPublication, error) {
	var out ScheduledPublication
	e := s.inTx(ctx, store, func(q *sqlc.Queries) error {
		row, e := q.GetThemeSchedule(ctx, operation)
		if e != nil {
			return notFound(e)
		}
		if row.State == "committed" {
			return ErrPublicationChanged
		}
		if row.State != "pending" {
			out = scheduleDTO(row)
			return nil
		}
		row, e = q.CancelThemeSchedule(ctx, operation)
		out = scheduleDTO(row)
		return e
	})
	return out, e
}
