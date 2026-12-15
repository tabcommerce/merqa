package customdata

import (
	"context"
	"github.com/danielgtaylor/huma/v2"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/customdata"
)

type ContextGetInput struct {
	OwnerType string `path:"owner_type" enum:"product,variant,collection,page,article,file,customer,order,shop,metaobject"`
	OwnerID   string `path:"owner_id" pattern:"^(0|[1-9][0-9]{0,18})$"`
	Market    string `query:"market" maxLength:"64"`
	Locale    string `query:"locale" maxLength:"32"`
}

func (h *Handler) ContextGet(ctx context.Context, in *ContextGetInput) (*output[customdata.CDContextResult], error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	var result customdata.CDContextResult
	err = h.service.Read(ctx, store, "contexts/get", map[string]string{"owner_type": in.OwnerType, "owner_id": in.OwnerID, "market": in.Market, "locale": in.Locale}, &result)
	return reply(result, err)
}

type ContextPatchInput struct {
	OwnerType string `path:"owner_type" enum:"product,variant,collection,page,article,file,customer,order,shop,metaobject"`
	OwnerID   string `path:"owner_id" pattern:"^(0|[1-9][0-9]{0,18})$"`
	Body      customdata.CDContextPatchRequest
	RawBody   []byte
}

func (h *Handler) ContextPatch(ctx context.Context, in *ContextPatchInput) (*output[customdata.CDContextResult], error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	var result customdata.CDContextResult
	err = h.service.Write(ctx, actor, "contexts/patch", appendIdentity(in.RawBody, map[string]string{"owner_type": in.OwnerType, "owner_id": in.OwnerID}), &result)
	return reply(result, err)
}
func (h *Handler) registerContexts(api huma.API) {
	huma.Register(api, huma.Operation{OperationID: "customDataContextsGet", Method: "GET", Path: "/api/v1/custom-data/contexts/{owner_type}/{owner_id}", Tags: []string{"Custom data"}, Summary: "Read a translation or market override"}, h.ContextGet)
	huma.Register(api, huma.Operation{OperationID: "customDataContextsPatch", Method: "PATCH", Path: "/api/v1/custom-data/contexts/{owner_type}/{owner_id}", Tags: []string{"Custom data"}, Summary: "Patch a translation or market override", MaxBodyBytes: 524288}, h.ContextPatch)
}
