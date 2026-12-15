package editor

import (
	"cmp"
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/identity"
	themeroutes "tabcommerce.io/api/internal/http/routes/themes"
	"tabcommerce.io/api/internal/modules/editor"
	"tabcommerce.io/api/internal/modules/themes"
	platformhttp "tabcommerce.io/platform/http"
)

type Handler struct {
	editor *editor.Service
}

func NewHandler(svc *editor.Service) *Handler {
	return &Handler{editor: svc}
}

type Context struct {
	Theme themeroutes.Theme `json:"theme"`
	editor.Context
}

type contextOutput struct {
	Body platformhttp.Envelope[Context]
}

type themeIDPath struct {
	ThemeID uuid.UUID `path:"theme_id"`
}

type contextInput struct {
	ThemeID uuid.UUID `path:"theme_id"`
	Locale  string    `query:"locale" maxLength:"35" pattern:"^[A-Za-z]{2,3}([_-][A-Za-z0-9]{2,8})*$" doc:"The merchant's interface language (BCP 47, e.g. zh-CN): schema strings written as t: keys come back translated from the theme's locales/*.schema.json, else in its default schema language"`
}

type createSessionInput struct {
	ThemeID uuid.UUID `path:"theme_id"`
	Body    struct {
		Kind string `json:"kind" enum:"editor,link" doc:"editor: carries unsaved documents, 2 h; link: shareable preview of the saved theme, 7 days"`
	}
}

type sessionOutput struct {
	Status int
	Body   platformhttp.Envelope[editor.PreviewSession]
}

type overlayInput struct {
	SessionID uuid.UUID `path:"session_id"`
	Body      struct {
		Sequence int64             `json:"sequence" minimum:"1" doc:"Must increase with every update"`
		Files    map[string]string `json:"files" doc:"Unsaved documents by theme path: templates/*.json, sections/*.json, config/settings_data.json, config/checkout.json, config/accounts.json, config/markets.json and market context files (*.context.<market>.json)"`
	}
}

type OverlayResult struct {
	Sequence int64 `json:"sequence"`
}

type overlayOutput struct {
	Body platformhttp.Envelope[OverlayResult]
}

func (h *Handler) Register(api huma.API) {
	huma.Register(api, huma.Operation{OperationID: "createPreviewTestOrder", Method: http.MethodPost, Path: "/api/v1/preview-sessions/{session_id}/test-order", Summary: "Create a test order from a preview (unavailable: a preview places no order and answers 403 preview_test_order_unavailable)", Tags: []string{"editor"}, Errors: []int{400, 403, 502}}, h.testOrder)
	huma.Register(api, huma.Operation{
		OperationID: "getEditorContext", Method: http.MethodGet, Path: "/api/v1/themes/{theme_id}/editor",
		Summary: "Read everything the editor needs: documents with hashes, section/block/theme setting schemas",
		Tags:    []string{"editor"}, Errors: []int{http.StatusNotFound},
	}, h.context)
	huma.Register(api, huma.Operation{
		OperationID: "createPreviewSession", Method: http.MethodPost, Path: "/api/v1/themes/{theme_id}/preview-sessions",
		Summary:     "Open a preview of a theme on the preview origin",
		Description: "Returns a short-lived URL whose host carries the session token. The preview origin never sees Admin credentials (architecture §4.4).",
		Tags:        []string{"editor"}, DefaultStatus: http.StatusCreated, Errors: []int{http.StatusNotFound},
	}, h.createSession)
	huma.Register(api, themeroutes.WithWriteBudget(api, huma.Operation{
		OperationID: "updatePreviewOverlay", Method: http.MethodPut, Path: "/api/v1/preview-sessions/{session_id}/overlay",
		Summary:     "Replace the unsaved documents an editor preview renders",
		Description: "The preview origin renders the saved theme with these documents laid over it. A sequence not greater than the last applied one fails with 409 preview_sequence_stale. Market override files fail with 403 theme_market_overrides_unavailable in editions without them.",
		Tags:        []string{"editor"}, MaxBodyBytes: 3 << 20,
		Errors: []int{http.StatusForbidden, http.StatusNotFound, http.StatusConflict, http.StatusUnprocessableEntity},
	}), h.updateOverlay)
}

func (h *Handler) context(ctx context.Context, in *contextInput) (*contextOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	// The editor names sections and settings in the member's Admin language unless it asks for another.
	c, err := h.editor.Context(ctx, store, in.ThemeID, cmp.Or(in.Locale, identity.AdminLocale(ctx)))
	if err != nil {
		return nil, mapError(err)
	}
	return &contextOutput{Body: platformhttp.Data(Context{Theme: themeroutes.ToTheme(c.Theme), Context: c})}, nil
}

func (h *Handler) createSession(ctx context.Context, in *createSessionInput) (*sessionOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	var session editor.PreviewSession
	if a, ok := identity.Support(ctx); ok {
		if in.Body.Kind != "editor" || a.SupportPreviews == nil {
			return nil, platformhttp.NewHumaError(403, "support_forbidden", "Support cannot create shared preview links")
		}
		session, err = h.editor.CreateSupportPreview(ctx, store, in.ThemeID, a.SupportPreviews.ExpiresAt)
		if err == nil {
			a.SupportPreviews.Add(session.ID)
		}
	} else {
		session, err = h.editor.CreatePreviewSession(ctx, store, in.ThemeID, in.Body.Kind)
	}
	if err != nil {
		return nil, mapError(err)
	}
	return &sessionOutput{Status: http.StatusCreated, Body: platformhttp.Data(session)}, nil
}

func (h *Handler) updateOverlay(ctx context.Context, in *overlayInput) (*overlayOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	if a, ok := identity.Support(ctx); ok && (a.SupportPreviews == nil || !a.SupportPreviews.Owns(in.SessionID)) {
		return nil, platformhttp.NewHumaError(403, "support_forbidden", "Only this session’s preview is available")
	}
	sequence, err := h.editor.UpdateOverlay(ctx, store, in.SessionID, in.Body.Sequence, in.Body.Files)
	if errors.Is(err, editor.ErrStaleSequence) {
		return nil, platformhttp.NewHumaError(http.StatusConflict, "preview_sequence_stale", err.Error(),
			platformhttp.ErrorDetail{Field: "body.sequence", Message: "not newer than the applied update", Details: map[string]any{"current_sequence": sequence}})
	}
	if err != nil {
		return nil, mapError(err)
	}
	return &overlayOutput{Body: platformhttp.Data(OverlayResult{Sequence: sequence})}, nil
}

func mapError(err error) error {
	if response := themeroutes.BudgetResponse(err); response != nil {
		return response
	}
	var overlay *editor.OverlayError
	switch {
	case errors.Is(err, editor.ErrPreviewQuota):
		return platformhttp.NewHumaError(429, "preview_quota", err.Error())
	case errors.Is(err, themes.ErrStoreExited):
		return platformhttp.NewHumaError(409, "store_exited", err.Error())
	case errors.Is(err, themes.ErrMarketOverridesUnavailable):
		return platformhttp.NewHumaError(http.StatusForbidden, "theme_market_overrides_unavailable", err.Error())
	case errors.Is(err, editor.ErrNotFound):
		return platformhttp.NewHumaError(http.StatusNotFound, "not_found", "theme or preview session not found")
	case errors.As(err, &overlay):
		details := make([]platformhttp.ErrorDetail, 0, len(overlay.Issues))
		for _, issue := range overlay.Issues {
			details = append(details, platformhttp.ErrorDetail{Field: issue.Path, Message: issue.Message})
		}
		return platformhttp.NewHumaError(http.StatusUnprocessableEntity, "preview_invalid", err.Error(), details...)
	default:
		return huma.Error500InternalServerError("editor operation failed", err)
	}
}
