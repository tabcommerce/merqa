package publicapi

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"
	"strconv"
	"tabcommerce.io/api/internal/modules/customdata"
	platformhttp "tabcommerce.io/platform/http"
)

func (h *Handler) WithAppFields(s *customdata.Service) *Handler { h.fields = s; return h }

type appFieldWrite struct {
	Kind string `path:"owner_type"`
	Key  string `path:"key"`
	Body customdata.AppFieldInput
}
type appFieldDelete struct {
	Kind     string `path:"owner_type"`
	Key      string `path:"key"`
	Revision int64  `query:"expected_revision" minimum:"1" required:"true"`
}
type appFieldOwner struct {
	Kind string `path:"owner_type"`
	ID   int64  `path:"owner_id" minimum:"0"`
}
type appFieldOperation struct {
	Op    string          `json:"op" enum:"set,unset"`
	Key   string          `json:"key" pattern:"^[a-z][a-z0-9_]{0,63}$"`
	Value json.RawMessage `json:"value,omitempty" required:"false"`
}
type appFieldPatch struct {
	Kind string `path:"owner_type"`
	ID   int64  `path:"owner_id" minimum:"0"`
	Body struct {
		Revision   int64               `json:"expected_revision" minimum:"0"`
		Operations []appFieldOperation `json:"operations" minItems:"1" maxItems:"100"`
	}
}

type fieldOutput[T any] struct{ Body platformhttp.Envelope[T] }

func fieldResult[T any](v T, err error) (*fieldOutput[T], error) {
	switch {
	case err == nil:
		return &fieldOutput[T]{Body: platformhttp.Data(v)}, nil
	case errors.Is(err, pgx.ErrNoRows):
		return nil, platformhttp.NewHumaError(404, "metafield_owner_not_found", "Resource not found.")
	case errors.Is(err, customdata.ErrEditConflict):
		return nil, platformhttp.NewHumaError(409, "metafield_conflict", "Read the current revision before editing.")
	case errors.Is(err, customdata.ErrInvalidEntry), errors.Is(err, customdata.ErrQuota):
		return nil, platformhttp.NewHumaError(422, "metafield_invalid", "Invalid field or limit exceeded.")
	}
	return nil, mapError(err)
}

func (h *Handler) registerAppFields(api huma.API) {
	op := func(id, m, path, summary string) huma.Operation {
		o := h.operation(id, m, "/app-metafields"+path, "", summary)
		o.Middlewares = huma.Middlewares{requireApp}
		return o
	}
	const def = "/definitions/{owner_type}/{key}"
	const owner = "/{owner_type}/{owner_id}"
	huma.Register(api, op("listAppFields", "GET", "/definitions", "List this application's fields"), func(ctx context.Context, _ *struct{}) (*fieldOutput[[]customdata.AppField], error) {
		return fieldResult(h.fields.AppFields(ctx, admission(ctx)))
	})
	huma.Register(api, op("putAppField", "PUT", def, "Create or update an application field"), func(ctx context.Context, in *appFieldWrite) (*fieldOutput[customdata.AppField], error) {
		return fieldResult(h.fields.SetAppField(ctx, admission(ctx), in.Kind, in.Key, in.Body, false))
	})
	huma.Register(api, op("deleteAppField", "DELETE", def, "Remove an application field and its values"), func(ctx context.Context, in *appFieldDelete) (*fieldOutput[bool], error) {
		_, err := h.fields.SetAppField(ctx, admission(ctx), in.Kind, in.Key, customdata.AppFieldInput{ExpectedRevision: in.Revision}, true)
		return fieldResult(true, err)
	})
	huma.Register(api, op("getAppMetafields", "GET", owner, "Read this application's values"), func(ctx context.Context, in *appFieldOwner) (*fieldOutput[customdata.AppValues], error) {
		return fieldResult(h.fields.AppDocument(ctx, admission(ctx), in.Kind, in.ID, nil))
	})
	huma.Register(api, op("patchAppMetafields", "PATCH", owner, "Set or unset this application's values"), func(ctx context.Context, in *appFieldPatch) (*fieldOutput[customdata.AppValues], error) {
		ops := make([]customdata.CDOperation, len(in.Body.Operations))
		for i, v := range in.Body.Operations {
			ops[i] = customdata.CDOperation{Key: v.Key, Op: v.Op, Value: v.Value}
		}
		return fieldResult(h.fields.AppDocument(ctx, admission(ctx), in.Kind, in.ID, &customdata.CDMetafieldsPatchRequest{ExpectedRevision: strconv.FormatInt(in.Body.Revision, 10), Operations: ops}))
	})
}
