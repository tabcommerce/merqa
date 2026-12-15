package reviews

import (
	"context"
	"errors"
	"strconv"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	model "tabcommerce.io/domain/reviews"
)

type Filter struct {
	Search             string `json:"search,omitempty"`
	IncludeAllStatuses bool   `json:"-"`
	ReviewID           int64  `json:"review_id,omitempty"`
	ProductID          int64  `json:"product_id,omitempty"`
	Page               int    `json:"page"`
	PerPage            int    `json:"per_page,omitempty"`
	Status             string `json:"status"`
	Rating             int    `json:"rating,omitempty"`
	MediaOnly          bool   `json:"media_only,omitempty"`
}
type Moderation struct {
	ID      int64  `json:"id" minimum:"1"`
	Action  string `json:"action" enum:"approve,hold,spam,trash,reply,edit_reply,delete_reply,remove_media"`
	Version string `json:"expected_version" minLength:"1" maxLength:"64"`
	Key     string `json:"idempotency_key" minLength:"16" maxLength:"100" pattern:"^[A-Za-z0-9_-]+$"`
	Text    string `json:"text,omitempty" maxLength:"5000"`
	MediaID int64  `json:"media_id,omitempty" minimum:"0"`
	ReplyID int64  `json:"reply_id,omitempty" minimum:"0"`
}

// List pages the store's reviews for moderation. The caller's route has authorized the reader.
func (s *Service) List(ctx context.Context, store uuid.UUID, in Filter) (model.List, error) {
	return (RecordStore{s.deps.DB}).List(ctx, NativeScope(store), in)
}

// Moderate applies one moderation action at the review's expected version, exactly once per
// idempotency key, and records it in the activity log.
func (s *Service) Moderate(ctx context.Context, a audit.Actor, in Moderation) (model.Review, error) {
	out, err := (RecordStore{s.deps.DB}).Moderate(ctx, NativeScope(a.StoreID), in)
	s.deps.Audit.Record(ctx, a, audit.Write{Action: "review." + in.Action, ResourceType: "review", ResourceID: strconv.FormatInt(in.ID, 10), Request: map[string]any{"action": in.Action, "media_id": in.MediaID, "reply_id": in.ReplyID}, After: map[string]any{"status": out.Status, "version": out.Version}}, err)
	if err != nil {
		return model.Review{}, err
	}
	return out, nil
}

type Preview struct {
	MIME  string `json:"mime_type"`
	Bytes string `json:"bytes"`
}

// Media reads one validated attachment of a submitted review from private storage, approved or not,
// for the moderator.
func (s *Service) Media(ctx context.Context, store uuid.UUID, id int64) (Preview, error) {
	scope := NativeScope(store)
	out, err := (RecordStore{s.deps.DB}).preview(ctx, scope.Store, sqlc.ReadPrivateReviewMediaParams{SourceID: scope.Source, MediaID: id}, s.deps.PrivateMedia)
	if errors.Is(err, pgx.ErrNoRows) {
		return Preview{}, ErrMediaAuthority
	}
	return out, err
}

type Delivery struct {
	OrderID   int64  `json:"order_id,omitempty"`
	Customer  string `json:"customer,omitempty"`
	ID        string `json:"id"`
	State     string `json:"state"`
	UpdatedAt string `json:"updated_at"`
}

func (s *Service) Deliveries(ctx context.Context, store uuid.UUID) ([]Delivery, error) {
	rows, err := sqlc.New(s.deps.DB).ListReviewDeliveries(ctx)
	out := []Delivery{}
	for _, r := range rows {
		out = append(out, Delivery{OrderID: r.OrderID, Customer: r.Customer, ID: r.OperationID, State: r.State, UpdatedAt: r.UpdatedAt.Format("2006-01-02T15:04:05Z07:00")})
	}
	return out, err
}
func (s *Service) Acknowledge(ctx context.Context, store uuid.UUID, id string) error {
	_, err := sqlc.New(s.deps.DB).AcknowledgeReviewDelivery(ctx, id)
	return err
}

func (s *Service) SavePolicy(ctx context.Context, a audit.Actor, in Settings) (Settings, error) {
	before, err := s.Settings(ctx, a.StoreID)
	if err != nil {
		return Settings{}, err
	}
	out, err := s.SaveSettings(ctx, a.StoreID, in)
	s.deps.Audit.Record(ctx, a, audit.Write{Action: "reviews.settings", ResourceType: "review_settings", Before: before, After: out}, err)
	return out, err
}
func (s *Service) ResolveDelivery(ctx context.Context, a audit.Actor, id string) error {
	err := s.Acknowledge(ctx, a.StoreID, id)
	s.deps.Audit.Record(ctx, a, audit.Write{Action: "reviews.delivery_acknowledge", ResourceType: "review_delivery", ResourceID: id}, err)
	return err
}
