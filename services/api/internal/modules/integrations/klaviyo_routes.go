package integrations

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	platformhttp "tabcommerce.io/platform/http"
	provider "tabcommerce.io/platform/klaviyo"
)

type klaviyoResponse[T any] struct {
	Cache string `header:"Cache-Control"`
	Body  platformhttp.Envelope[T]
}

func klaviyoResult[T any](v T, err error) (*klaviyoResponse[T], error) {
	if err != nil {
		return nil, klaviyoError(err)
	}
	return &klaviyoResponse[T]{Cache: "private, no-store", Body: platformhttp.Data(v)}, nil
}
func klaviyoError(err error) error {
	var status huma.StatusError
	if errors.As(err, &status) {
		return err
	}
	var failure *provider.Failure
	switch {
	case errors.Is(err, provider.ErrList):
		return platformhttp.NewHumaError(422, "klaviyo_list_not_found", "The Klaviyo list does not exist", platformhttp.ErrorDetail{Field: "body.list_id", Message: "Choose another list"})
	case errors.Is(err, provider.ErrUnavailable), errors.Is(err, provider.ErrTimeout):
		return platformhttp.NewHumaError(502, "klaviyo_unavailable", "Klaviyo could not complete the request")
	case errors.Is(err, ErrForbidden):
		return huma.Error403Forbidden("Only the store owner can manage Klaviyo")
	case errors.Is(err, ErrInvalid):
		return huma.Error422UnprocessableEntity("Invalid Klaviyo settings or filter")
	case errors.Is(err, ErrConflict):
		return huma.Error409Conflict("The Klaviyo connection changed")
	case errors.As(err, &failure):
		switch failure.Status {
		case 400, 401:
			return platformhttp.NewHumaError(422, "klaviyo_key_invalid", "Klaviyo rejected this key")
		case 403:
			return platformhttp.NewHumaError(422, "klaviyo_key_scope", "The key lacks a required Klaviyo scope")
		case 404:
			return klaviyoError(provider.ErrList)
		}
		return platformhttp.NewHumaError(502, "klaviyo_unavailable", "Klaviyo could not complete the request")
	}
	return huma.Error503ServiceUnavailable("Could not complete the Klaviyo request")
}

type klaviyoLists struct {
	Items []provider.KlaviyoList `json:"items"`
}

func (s *Service) RegisterKlaviyo(api huma.API) {
	const base = "/api/v1/integrations/klaviyo"
	op := func(method, path, id, summary string) huma.Operation {
		return huma.Operation{Method: method, Path: base + path, OperationID: id, Summary: summary, Tags: []string{"integrations"}, Errors: []int{401, 403, 409, 422, 502, 503}}
	}
	huma.Register(api, op("GET", "", "getKlaviyoSettings", "Read the store's Klaviyo connection"), func(ctx context.Context, _ *struct{}) (*klaviyoResponse[KlaviyoSettings], error) {
		a, err := identity.Actor(ctx)
		if err != nil {
			return nil, err
		}
		return klaviyoResult(s.klaviyoSettings(ctx, a.UserID, a.StoreID))
	})
	huma.Register(api, op("PUT", "", "saveKlaviyoSettings", "Validate and save the Klaviyo connection"), func(ctx context.Context, in *struct{ Body KlaviyoInput }) (*klaviyoResponse[KlaviyoSettings], error) {
		a, err := identity.Actor(ctx)
		if err != nil {
			return nil, err
		}
		return klaviyoResult(s.saveKlaviyo(ctx, a.UserID, a.StoreID, in.Body, provider.Client{}))
	})
	remove := op("DELETE", "", "disconnectKlaviyo", "Disconnect Klaviyo and cancel outstanding deliveries")
	remove.DefaultStatus = http.StatusNoContent
	huma.Register(api, remove, func(ctx context.Context, _ *struct{}) (*struct{}, error) {
		a, err := identity.Actor(ctx)
		if err != nil {
			return nil, err
		}
		err = pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
			q := sqlc.New(tx)
			if err := owner(ctx, q, a.UserID, a.StoreID, false); err != nil {
				return err
			}
			if err := q.LockKlaviyoSettings(ctx); err != nil {
				return err
			}
			return q.DisconnectKlaviyo(ctx)
		})
		if err != nil {
			return nil, klaviyoError(err)
		}
		return nil, nil
	})
	huma.Register(api, op("GET", "/lists", "listKlaviyoLists", "Read the connected account's Klaviyo lists"), func(ctx context.Context, _ *struct{}) (*klaviyoResponse[klaviyoLists], error) {
		a, err := identity.Actor(ctx)
		if err != nil {
			return nil, err
		}
		q := sqlc.New(s.deps.DB)
		if err = owner(ctx, q, a.UserID, a.StoreID, true); err != nil {
			return nil, klaviyoError(err)
		}
		row, err := q.ReadKlaviyoSettings(ctx)
		if errors.Is(err, pgx.ErrNoRows) {
			return klaviyoResult(klaviyoLists{[]provider.KlaviyoList{}}, nil)
		}
		if err != nil {
			return nil, klaviyoError(err)
		}
		key, err := s.deps.Sealing.Open(row.SealedApiKey)
		if err != nil {
			return nil, klaviyoError(err)
		}
		defer clear(key)
		lists, err := (provider.Client{}).Lists(ctx, string(key))
		return klaviyoResult(klaviyoLists{lists}, err)
	})
	huma.Register(api, op("GET", "/deliveries", "listKlaviyoDeliveries", "Read recent Klaviyo activity"), func(ctx context.Context, in *struct {
		Status string `query:"status"`
		Cursor string `query:"cursor" maxLength:"200"`
	}) (*klaviyoResponse[KlaviyoPage], error) {
		a, err := identity.Actor(ctx)
		if err != nil {
			return nil, err
		}
		return klaviyoResult(s.klaviyoActivity(ctx, a.UserID, a.StoreID, in.Status, in.Cursor))
	})
}
