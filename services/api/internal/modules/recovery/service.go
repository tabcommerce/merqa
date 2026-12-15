// Package recovery reads committed checkout recoveries and issues single-use storefront links.
package recovery

import (
	"context"
	"errors"
	"net/url"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/modules/audit"
)

var ErrLink = errors.New("the recovery link could not be verified; refresh the record before rotating a new link")

type Deps struct {
	StorefrontURL func(context.Context, uuid.UUID) (string, error)
	Record        func(context.Context, audit.Actor, audit.Write, error)
}
type Service struct {
	deps Deps
	db   *pgxpool.Pool
}

func New(d Deps) *Service { return &Service{deps: d} }

type RecoveryCustomization struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Value string `json:"value"`
}
type RecoveryItem struct {
	ProductID     int64                   `json:"product_id"`
	VariationID   int64                   `json:"variation_id"`
	Name          string                  `json:"name"`
	Quantity      int                     `json:"quantity"`
	ImageURL      string                  `json:"image_url,omitempty" doc:"The product's image, when it has one"`
	Customization []RecoveryCustomization `json:"customization"`
}
type Entry struct {
	ID            int64          `json:"id"`
	Email         string         `json:"email"`
	State         string         `json:"state" enum:"active,abandoned,restoring,interrupted,restored,converted,dismissed,expired"`
	Version       string         `json:"version"`
	CreatedAt     int64          `json:"created_at"`
	UpdatedAt     int64          `json:"updated_at"`
	Total         string         `json:"total"`
	Currency      string         `json:"currency"`
	Consent       string         `json:"consent" enum:"not_subscribed,pending,subscribed,unsubscribed"`
	LinkActive    bool           `json:"link_active"`
	LinkExpiresAt int64          `json:"link_expires_at"`
	RestoreUntil  int64          `json:"restore_until,omitempty"`
	OrderID       int64          `json:"order_id,omitempty"`
	ItemCount     int            `json:"item_count"`
	Items         []RecoveryItem `json:"items,omitempty"`
}
type Query struct {
	Page    int    `json:"page"`
	PerPage int    `json:"per_page"`
	Q       string `json:"q"`
	State   string `json:"state"`
}
type Page struct {
	Items   []Entry `json:"items"`
	Total   int     `json:"total"`
	Page    int     `json:"page"`
	PerPage int     `json:"per_page"`
}
type Link struct {
	URL       string `json:"url"`
	ExpiresAt int64  `json:"expires_at"`
}
type Mutation struct {
	ID              int64  `json:"id"`
	ExpectedVersion string `json:"expected_version"`
}

func (s *Service) List(ctx context.Context, store uuid.UUID, in Query) (Page, error) {
	if s.db == nil {
		return Page{}, errUnavailable
	}
	out, _, err := s.commerceRows(ctx, store, 0, in)
	return out, err
}
func (s *Service) Get(ctx context.Context, store uuid.UUID, id int64) (Entry, error) {
	if s.db == nil {
		return Entry{}, errUnavailable
	}
	out, _, err := s.original(ctx, store, id)
	return out, err
}
func (s *Service) Issue(ctx context.Context, actor audit.Actor, in Mutation) (out Link, err error) {
	defer func() { s.record(ctx, actor, in.ID, "issue-link", err) }()
	origin, err := s.deps.StorefrontURL(ctx, actor.StoreID)
	if err != nil {
		return Link{}, err
	}
	base, e := url.Parse(origin)
	if e != nil || base.Host == "" || base.User != nil || base.Path != "" || base.RawQuery != "" || base.Fragment != "" || (base.Scheme != "https" && base.Scheme != "http") {
		return Link{}, ErrLink
	}
	if s.db == nil {
		return Link{}, errUnavailable
	}
	return s.issueCommitted(ctx, actor.StoreID, in, *base)
}
func (s *Service) Change(ctx context.Context, actor audit.Actor, action string, in Mutation) (Entry, error) {
	if action != "revoke-link" && action != "dismiss" {
		return Entry{}, errors.New("unsupported recovery operation")
	}
	var out Entry
	err := errUnavailable
	if s.db != nil {
		out, err = s.changeCommitted(ctx, actor.StoreID, action, in)
	}
	s.record(ctx, actor, in.ID, action, err)
	return out, err
}
func (s *Service) record(ctx context.Context, actor audit.Actor, id int64, action string, err error) {
	if s.deps.Record == nil {
		return
	}
	if err != nil {
		if errors.Is(err, adminerr.ErrUnreachable) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			err = adminerr.ErrUnreachable
		} else {
			err = errors.New("Recovery operation did not complete; refresh its native state")
		}
	}
	// Audit actions are "<resource>.<verb>" in lowercase letters and underscores (audit_events_action_check);
	// the route's action names use hyphens.
	s.deps.Record(ctx, actor, audit.Write{Action: "checkout_recovery." + strings.ReplaceAll(action, "-", "_"), ResourceType: "checkout_recovery", ResourceID: strconv.FormatInt(id, 10)}, err)
}
