package storefronturls

import (
	"context"
	"errors"
	"strconv"

	"github.com/danielgtaylor/huma/v2"
	"tabcommerce.io/api/internal/http/identity"
	module "tabcommerce.io/api/internal/modules/storefronturls"
	platformhttp "tabcommerce.io/platform/http"
)

type Handler struct{ service *module.Service }

func NewHandler(s *module.Service) *Handler { return &Handler{s} }

type URLRedirect struct {
	ID         string `json:"id"`
	Source     string `json:"source"`
	Target     string `json:"target"`
	Kind       string `json:"kind"`
	ResourceID string `json:"resource_id"`
}
type URLPageInfo struct {
	HasNextPage bool    `json:"has_next_page"`
	EndCursor   *string `json:"end_cursor"`
}
type URLImportFailure struct {
	Row    int    `json:"row"`
	Source string `json:"source"`
	Error  string `json:"error"`
}
type URLImportReport struct {
	Created  int                `json:"created"`
	Replaced int                `json:"replaced"`
	Failed   []URLImportFailure `json:"failed"`
}
type URLSettings struct {
	Mode      string           `json:"mode"`
	Version   string           `json:"version"`
	Redirects []URLRedirect    `json:"redirects"`
	PageInfo  URLPageInfo      `json:"page_info"`
	Import    *URLImportReport `json:"import,omitempty" doc:"What an import did; only on import."`
}
type URLImportRow struct {
	Source string `json:"source" maxLength:"1024"`
	Target string `json:"target" maxLength:"1024"`
}

// URLMutation is one write (storefront-urls.md "URL redirects"): redirect and update take source and target
// (update also id), delete takes ids, import takes rows and overwrite; save is the legacy URL mode.
type URLMutation struct {
	Mode      string         `json:"mode,omitempty" enum:"shopify"`
	Source    string         `json:"source,omitempty" maxLength:"1024"`
	Target    string         `json:"target,omitempty" maxLength:"1024"`
	ID        string         `json:"id,omitempty" pattern:"^[1-9][0-9]{0,19}$"`
	IDs       []string       `json:"ids,omitempty" maxItems:"250"`
	Rows      []URLImportRow `json:"rows,omitempty" maxItems:"500"`
	Overwrite bool           `json:"overwrite,omitempty"`
	Version   string         `json:"expected_version" minLength:"64" maxLength:"64"`
	Key       string         `json:"idempotency_key" minLength:"16" maxLength:"100"`
}
type output struct {
	CacheControl string `header:"Cache-Control"`
	Body         platformhttp.Envelope[URLSettings]
}

func result(v module.Snapshot, err error) (*output, error) {
	if err != nil {
		switch {
		case errors.Is(err, module.ErrRedirectVersion), errors.Is(err, module.ErrRedirectIntent):
			return nil, platformhttp.NewHumaError(409, "edit_conflict", "Reload redirects before applying this change.")
		case errors.Is(err, module.ErrRedirectInvalid), errors.Is(err, module.ErrRedirectChain), errors.Is(err, module.ErrRedirectOccupied):
			return nil, platformhttp.NewHumaError(422, "invalid_redirect", err.Error())
		case errors.Is(err, module.ErrRedirectMissing):
			return nil, platformhttp.NewHumaError(404, "not_found", "Redirect not found.")
		case errors.Is(err, module.ErrRedirectUnavailable):
			return nil, platformhttp.NewHumaError(503, "redirect_routing_unavailable", "Route information is unavailable.")
		}
		return nil, err
	}
	rows := []URLRedirect{}
	for _, r := range v.Redirects {
		rows = append(rows, URLRedirect(r))
	}
	var report *URLImportReport
	if v.Import != nil {
		report = &URLImportReport{Created: v.Import.Created, Replaced: v.Import.Replaced, Failed: []URLImportFailure{}}
		for _, f := range v.Import.Failed {
			report.Failed = append(report.Failed, URLImportFailure(f))
		}
	}
	return &output{CacheControl: "private, no-store", Body: platformhttp.Data(URLSettings{v.Mode, v.Version, rows, URLPageInfo(v.PageInfo), report})}, nil
}
func (h *Handler) Register(api huma.API) {
	huma.Register(api, huma.Operation{OperationID: "getStorefrontURLs", Method: "GET", Path: "/api/v1/storefront-urls", Tags: []string{"settings"}}, func(ctx context.Context, in *struct {
		After string `query:"after" default:"0" pattern:"^[0-9]{1,20}$"`
		First int    `query:"first" default:"50" minimum:"1" maximum:"250"`
		Query string `query:"query" maxLength:"255" doc:"Part of a redirect's from path, or of a manual redirect's target."`
		ID    string `query:"id" pattern:"^([1-9][0-9]{0,19})?$" doc:"One redirect."`
	}) (*output, error) {
		id, e := identity.Store(ctx)
		if e != nil {
			return nil, e
		}
		return result(h.service.Get(ctx, id, module.List{After: in.After, First: strconv.Itoa(in.First), Query: in.Query, ID: in.ID}))
	})
	huma.Register(api, huma.Operation{OperationID: "changeStorefrontURLs", Method: "POST", Path: "/api/v1/storefront-urls/{action}", Tags: []string{"settings"}}, func(ctx context.Context, in *struct {
		Action string `path:"action" enum:"save,redirect,update,delete,import"`
		Body   URLMutation
	}) (*output, error) {
		a, e := identity.Actor(ctx)
		if e != nil {
			return nil, e
		}
		b := in.Body
		rows := make([]module.ImportRow, 0, len(b.Rows))
		for _, r := range b.Rows {
			rows = append(rows, module.ImportRow(r))
		}
		return result(h.service.Change(ctx, a, in.Action, module.Mutation{Mode: b.Mode, Source: b.Source, Target: b.Target, ID: b.ID, IDs: b.IDs, Rows: rows, Overwrite: b.Overwrite, Version: b.Version, Key: b.Key}))
	})
}
