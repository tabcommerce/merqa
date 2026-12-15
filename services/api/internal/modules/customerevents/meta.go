package customerevents

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/metagraph"
)

var ErrCredential = errors.New("provide a valid pixel ID and a token with access to that dataset")
var ErrChanged = errors.New("conversion settings changed during verification; reload and try again")

var funnelNames = []string{"PageView", "ViewContent", "AddToCart", "InitiateCheckout"}

type ConversionInput struct {
	FunnelEvents      *[]string
	ResetFunnelEvents bool
	PixelID           string
	Enabled           bool
	AccessToken       string
	TestEventCode     string
}
type ConversionStatus struct {
	FunnelEvents          *[]string
	EffectiveFunnelEvents []string
	FunnelSent            int64
	Configured            bool
	PixelID               string
	Enabled               bool
	TestEventCode         string
	State                 string
	LastError             string
	Counts                map[string]int64
}

func conversionSettings(ctx context.Context, q *sqlc.Queries, store uuid.UUID) (sqlc.MetaConversionSetting, error) {
	row, err := q.GetConversionSettings(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return row, nil
	}
	return row, err
}

func (s *Service) Conversions(ctx context.Context, store uuid.UUID) (ConversionStatus, error) {
	q := sqlc.New(s.deps.DB)
	row, err := conversionSettings(ctx, q, store)
	if err != nil {
		return ConversionStatus{}, err
	}
	out := ConversionStatus{Configured: row.Singleton, PixelID: row.PixelID, Enabled: row.Enabled, State: row.State, TestEventCode: row.TestEventCode, LastError: row.LastError, Counts: map[string]int64{"pending": 0, "held": 0, "sent": 0, "failed": 0, "skipped": 0}}
	out.EffectiveFunnelEvents = funnelNames
	if row.FunnelEvents != nil {
		out.FunnelEvents = &row.FunnelEvents
		out.EffectiveFunnelEvents = row.FunnelEvents
	}
	out.FunnelSent, err = q.CountSentFunnel(ctx)
	if err != nil {
		return ConversionStatus{}, err
	}
	counts, err := q.CountConversionDeliveries(ctx)
	for _, v := range counts {
		out.Counts[v.State] = v.Total
	}
	return out, err
}

func (s *Service) SaveConversions(ctx context.Context, store uuid.UUID, in ConversionInput) error {
	if s.deps.Key == nil || s.deps.Meta == nil {
		return ErrConfig
	}
	if !metagraph.ValidID(in.PixelID) {
		return ErrCredential
	}
	old, err := conversionSettings(ctx, sqlc.New(s.deps.DB), store)
	if err != nil {
		return err
	}
	token := strings.TrimSpace(in.AccessToken)
	sealed := old.SealedToken
	if token == "" {
		if len(sealed) == 0 {
			return ErrCredential
		}
		raw, err := s.deps.Key.Open(sealed)
		if err != nil {
			return err
		}
		token = string(raw)
	} else {
		sealed, err = s.deps.Key.Public().Seal([]byte(token))
		if err != nil {
			return err
		}
	}
	state, reason := "active", ""
	if err = s.deps.Meta.CheckDataset(ctx, in.PixelID, token); err != nil {
		if errors.Is(err, metagraph.ErrDenied) || errors.Is(err, metagraph.ErrReauth) {
			if strings.TrimSpace(in.AccessToken) == "" && in.PixelID == old.PixelID {
				if err := sqlc.New(s.deps.DB).RejectSavedDatasetToken(ctx, old.Revision); err != nil {
					return err
				}
			}
			return ErrCredential
		}
		state, reason = "unverified", "dataset_unverified"
		if old.State == "needs_token" {
			state, reason = "needs_token", "invalid_token"
		}
	}
	return s.serialized(ctx, store, func(ctx context.Context, q *sqlc.Queries) error {
		current, err := conversionSettings(ctx, q, store)
		if err != nil {
			return err
		}
		if current.Revision != old.Revision || current.State != old.State {
			return ErrChanged
		}
		if err = q.SetConversionSettings(ctx, sqlc.SetConversionSettingsParams{PixelID: in.PixelID, Enabled: in.Enabled, SealedToken: sealed, TestEventCode: in.TestEventCode, State: state, LastError: reason}); err != nil {
			return err
		}
		if in.FunnelEvents != nil || in.ResetFunnelEvents {
			var events []string
			if in.FunnelEvents != nil {
				events = []string{}
				for _, name := range funnelNames {
					if slices.Contains(*in.FunnelEvents, name) {
						events = append(events, name)
					}
				}
			}
			if err = q.SetFunnelEvents(ctx, events); err != nil {
				return err
			}
		}
		if current.Enabled != in.Enabled {
			if err = q.ConversionCacheChanged(ctx); err != nil {
				return err
			}
		}
		next, why := "pending", ""
		switch {
		case current.PixelID != "" && current.PixelID != in.PixelID:
			next, why = "skipped", "dataset_changed"
		case !in.Enabled:
			next, why = "held", "disabled"
		case current.State == "needs_token" && state != "active":
			next, why = "held", "needs_token"
		}
		return q.SetConversionDeliveryState(ctx, sqlc.SetConversionDeliveryStateParams{NewState: next, Reason: why})
	})
}

func (s *Service) RemoveConversions(ctx context.Context, store uuid.UUID) error {
	return s.serialized(ctx, store, func(ctx context.Context, q *sqlc.Queries) error {
		row, err := conversionSettings(ctx, q, store)
		if err != nil {
			return err
		}
		if err = q.DeleteConversionSettings(ctx); err != nil {
			return err
		}
		if row.Enabled {
			if err = q.ConversionCacheChanged(ctx); err != nil {
				return err
			}
		}
		return q.SetConversionDeliveryState(ctx, sqlc.SetConversionDeliveryStateParams{NewState: "skipped", Reason: "settings_removed"})
	})
}
