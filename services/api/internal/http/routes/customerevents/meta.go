package customerevents

import (
	"context"
	"slices"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/identity"
	module "tabcommerce.io/api/internal/modules/customerevents"
	platformhttp "tabcommerce.io/platform/http"
)

type conversionOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         platformhttp.Envelope[ConversionStatus]
}

func conversionStore(ctx context.Context) (uuid.UUID, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return uuid.Nil, err
	}
	access, err := identity.Access(ctx)
	if err != nil {
		return uuid.Nil, err
	}
	if !access.Can("settings.manage") {
		return uuid.Nil, huma.Error403Forbidden("Settings permission required")
	}
	return store, nil
}

func (h *Handler) registerMeta(api huma.API) {
	op := func(id, method, summary string) huma.Operation {
		return huma.Operation{OperationID: id, Method: method, Path: "/api/v1/customer-events/meta", Summary: summary, Tags: tags, Errors: []int{400, 401, 403, 409, 422, 503}}
	}
	huma.Register(api, op("getMetaConversions", "GET", "Read conversion settings and recent delivery counts"), func(ctx context.Context, _ *struct{}) (*conversionOutput, error) {
		store, err := conversionStore(ctx)
		if err != nil {
			return nil, err
		}
		out, err := h.events.Conversions(ctx, store)
		if err != nil {
			return nil, mapError(err)
		}
		return &conversionOutput{"private, no-store", platformhttp.Data(ConversionStatus(out))}, nil
	})
	put := op("saveMetaConversions", "PUT", "Verify and save conversion settings")
	put.DefaultStatus = 204
	huma.Register(api, put, func(ctx context.Context, in *struct{ Body ConversionInput }) (*emptyOutput, error) {
		store, err := conversionStore(ctx)
		if err != nil {
			return nil, err
		}
		if events := in.Body.FunnelEvents; events != nil {
			if in.Body.ResetFunnelEvents {
				return nil, huma.Error422UnprocessableEntity("Choose events or reset the selection")
			}
			for _, name := range *events {
				if !slices.Contains([]string{"PageView", "ViewContent", "AddToCart", "InitiateCheckout"}, name) {
					return nil, huma.Error422UnprocessableEntity("Unknown funnel event")
				}
			}
		}
		if err = h.events.SaveConversions(ctx, store, module.ConversionInput(in.Body)); err != nil {
			return nil, mapError(err)
		}
		return &emptyOutput{"private, no-store"}, nil
	})
	del := op("removeMetaConversions", "DELETE", "Remove the conversion credential and skip undelivered purchases")
	del.DefaultStatus = 204
	huma.Register(api, del, func(ctx context.Context, _ *struct{}) (*emptyOutput, error) {
		store, err := conversionStore(ctx)
		if err != nil {
			return nil, err
		}
		if err = h.events.RemoveConversions(ctx, store); err != nil {
			return nil, mapError(err)
		}
		return &emptyOutput{"private, no-store"}, nil
	})
}

type ConversionInput struct {
	FunnelEvents      *[]string `json:"funnel_events,omitempty" maxItems:"4" uniqueItems:"true"`
	ResetFunnelEvents bool      `json:"reset_funnel_events,omitempty"`
	PixelID           string    `json:"pixel_id" pattern:"^[1-9][0-9]{0,24}$"`
	Enabled           bool      `json:"enabled"`
	AccessToken       string    `json:"access_token,omitempty" maxLength:"4096" writeOnly:"true"`
	TestEventCode     string    `json:"test_event_code,omitempty" pattern:"^[a-zA-Z0-9_-]{0,128}$"`
}
type ConversionStatus struct {
	FunnelEvents          *[]string        `json:"funnel_events,omitempty"`
	EffectiveFunnelEvents []string         `json:"effective_funnel_events"`
	FunnelSent            int64            `json:"funnel_sent"`
	Configured            bool             `json:"configured"`
	PixelID               string           `json:"pixel_id"`
	Enabled               bool             `json:"enabled"`
	TestEventCode         string           `json:"test_event_code"`
	State                 string           `json:"state"`
	LastError             string           `json:"last_error"`
	Counts                map[string]int64 `json:"counts"`
}
