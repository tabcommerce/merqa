package activity

import (
	"context"
	"net/http"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/audit"
	platformhttp "tabcommerce.io/platform/http"
)

// Handler serves the audit log of Admin writes (PRD FR-10).
type Handler struct {
	audit *audit.Log
}

func NewHandler(log *audit.Log) *Handler {
	return &Handler{audit: log}
}

type listInput struct {
	ResourceType string `query:"resource_type" enum:"product,order,customer,discount"`
	ResourceID   string `query:"resource_id" maxLength:"400"`
	After        string `query:"after" doc:"end_cursor of the previous page"`
	PerPage      int    `query:"per_page" minimum:"1" maximum:"100" default:"50"`
}

type listOutput struct {
	Body platformhttp.Envelope[platformhttp.Connection[audit.ActivityEvent]]
}

func (h *Handler) Register(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "listActivity", Method: http.MethodGet, Path: "/api/v1/activity",
		Summary: "Writes made through the Admin, newest first", Tags: []string{"activity"},
	}, h.list)
}

func (h *Handler) list(ctx context.Context, in *listInput) (*listOutput, error) {
	storeID, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	before, _ := strconv.ParseInt(in.After, 10, 64)
	rows, err := h.audit.List(ctx, storeID, in.ResourceType, in.ResourceID, before, in.PerPage+1)
	if err != nil {
		return nil, err
	}
	info := platformhttp.PageInfo{HasPreviousPage: before > 0, StartCursor: in.After}
	if len(rows) > in.PerPage {
		rows = rows[:in.PerPage]
		info.HasNextPage = true
		info.EndCursor = strconv.FormatInt(rows[len(rows)-1].ID, 10)
	}
	if _, ok := identity.Support(ctx); ok {
		for i := range rows {
			rows[i].Changes = []byte(`{"v":2}`)
			rows[i].Error = ""
			rows[i].UserEmail = ""
		}
	}
	return &listOutput{Body: platformhttp.List(rows, info)}, nil
}

// SupportChanges covers writes without their own audit events, including
// native discount rules and theme edits. Product events commit with the write.
func (h *Handler) SupportChanges(ctx huma.Context, next func(huma.Context)) {
	a, support := identity.Support(ctx.Context())
	if !support || ctx.Method() == http.MethodGet {
		next(ctx)
		return
	}
	op := ctx.Operation().OperationID
	switch op {
	case "signOut", "createProduct", "updateProduct", "queryProducts", "readProductBatch", "lookupFonts", "lookupResources", "simulateDiscountRules", "validateDiscountExpression", "previewDiscountPriorPriceImpact", "previewNotificationTemplate":
		next(ctx)
		return
	}
	c, finish := h.audit.TrackSupport(ctx.Context(), audit.Actor{StoreID: a.StoreID, SupportName: a.SupportName}, op)
	next(huma.WithContext(ctx, c))
	if ctx.Status() < 400 {
		finish()
	}
}
