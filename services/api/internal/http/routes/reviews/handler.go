// Package reviews exposes the store's built-in product reviews to signed-in Admin members:
// moderation, CSV and Judge.me imports, the invitation policy and invitations.
package reviews

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/http/wooerr"
	module "tabcommerce.io/api/internal/modules/reviews"
	model "tabcommerce.io/domain/reviews"
	platformhttp "tabcommerce.io/platform/http"
)

type Handler struct{ service *module.Service }

func NewHandler(s *module.Service) *Handler { return &Handler{s} }

// Named after the feature: the Admin contract already has an Invitation (team) and other short names.
type ReviewMediaPreview module.Preview
type ReviewImportFile model.ImportFile
type ReviewImportRequest module.ImportRequest
type ReviewImportResult module.ImportResult
type ReviewDelivery module.Delivery
type ReviewInvitation module.Invitation

type ReviewInvitationPage struct {
	Items []ReviewInvitation `json:"items"`
	Page  int                `json:"page"`
	Pages int                `json:"pages"`
	Total int                `json:"total"`
}

type ReviewSettingsState struct {
	Enabled      bool             `json:"enabled"`
	DelayDays    int32            `json:"delay_days" minimum:"1" maximum:"90"`
	ReminderDays int32            `json:"reminder_days" minimum:"0" maximum:"30" doc:"One reminder this many days after the first invitation; 0: off"`
	Version      int64            `json:"version" minimum:"1"`
	Deliveries   []ReviewDelivery `json:"deliveries" doc:"Invitation deliveries whose outcome is uncertain and awaits acknowledgement"`
}

type output[T any] struct {
	CacheControl string `header:"Cache-Control"`
	Body         platformhttp.Envelope[T]
}

func answer[T any](data T) *output[T] {
	return &output[T]{"private, no-store", platformhttp.Data(data)}
}

type listInput struct {
	ReviewID  int64  `query:"review_id" minimum:"0"`
	ProductID int64  `query:"product_id" minimum:"0"`
	Page      int    `query:"page" default:"1" minimum:"1" maximum:"10000"`
	PerPage   int    `query:"per_page" default:"25" minimum:"1" maximum:"100"`
	Status    string `query:"status" default:"all" enum:"all,approve,hold,spam,trash" doc:"all includes published, held, spam and trashed reviews"`
	Rating    int    `query:"rating" minimum:"0" maximum:"5"`
	Search    string `query:"search" maxLength:"256" doc:"Literal case-insensitive substring of reviewer, title or body"`
	MediaOnly bool   `query:"media_only"`
}
type mediaInput struct {
	ID int64 `path:"media_id" minimum:"1"`
}
type moderateInput struct {
	ID   int64 `path:"review_id" minimum:"1"`
	Body struct {
		Action  string `json:"action" enum:"approve,hold,spam,trash,reply,edit_reply,delete_reply,remove_media"`
		Version string `json:"expected_version" minLength:"1" maxLength:"64"`
		Key     string `json:"idempotency_key" minLength:"16" maxLength:"100" pattern:"^[A-Za-z0-9_-]+$"`
		Text    string `json:"text,omitempty" maxLength:"5000" doc:"The reply text, for reply and edit_reply"`
		MediaID int64  `json:"media_id,omitempty" minimum:"0" doc:"The attachment remove_media removes"`
		ReplyID int64  `json:"reply_id,omitempty" minimum:"0" doc:"The store reply edit_reply and delete_reply act on"`
	}
}
type importFileForm struct {
	File huma.FormFile `form:"file" contentType:"text/csv,text/plain,application/csv,application/vnd.ms-excel,application/octet-stream" required:"true"`
}
type parseImportInput struct {
	RawBody huma.MultipartFormFiles[importFileForm]
}
type importInput struct {
	Body ReviewImportRequest
}
type saveSettingsInput struct {
	Body struct {
		Enabled      bool  `json:"enabled"`
		DelayDays    int32 `json:"delay_days" minimum:"1" maximum:"90"`
		ReminderDays int32 `json:"reminder_days,omitempty" minimum:"0" maximum:"30"`
		Version      int64 `json:"version" minimum:"1"`
	}
}
type acknowledgeInput struct {
	ID string `path:"operation_id" pattern:"^[0-9a-f]{64}$"`
}
type invitationsInput struct {
	Page int `query:"page" default:"1" minimum:"1" maximum:"400" doc:"Page of 25 invitation orders"`
}
type sendInvitationInput struct {
	OrderID int64 `path:"order_id" minimum:"1"`
}

func (h *Handler) Register(api huma.API) {
	op := func(id, method, path, summary string) huma.Operation {
		return huma.Operation{OperationID: id, Method: method, Path: "/api/v1/reviews" + path, Summary: summary, Tags: []string{"reviews"}, Errors: []int{401, 403, 404, 409, 413, 422, 429, 503, 504}}
	}
	huma.Register(api, op("listReviews", "GET", "", "List product reviews for moderation"), h.list)
	huma.Register(api, op("getReviewMedia", "GET", "/media/{media_id}", "Read a review attachment from private storage, approved or not"), h.media)
	huma.Register(api, op("moderateReview", "POST", "/{review_id}/moderate", "Publish, hold, mark as spam or trash a review, reply to it, edit or delete a store reply, or remove an attachment"), h.moderate)
	parse := op("parseReviewImport", "POST", "/import/parse", "Read a review CSV (Merqa columns or a Judge.me export) into normalized rows and per-line problems; nothing is stored")
	parse.MaxBodyBytes = model.MaxImportBytes + (1 << 20)
	huma.Register(api, parse, h.parseImport)
	batch := op("importReviews", "POST", "/import", "Import (or with dry_run check) up to 25 parsed reviews; rows already imported are skipped")
	batch.MaxBodyBytes = 512 << 10
	huma.Register(api, batch, h.importBatch)
	huma.Register(api, op("getReviewSettings", "GET", "/settings", "Read the review invitation policy and uncertain deliveries"), h.settings)
	huma.Register(api, op("saveReviewSettings", "PUT", "/settings", "Save the review invitation policy at its expected version"), h.saveSettings)
	huma.Register(api, op("acknowledgeReviewDelivery", "POST", "/deliveries/{operation_id}/acknowledge", "Acknowledge an uncertain review invitation delivery"), h.acknowledge)
	huma.Register(api, op("listReviewInvitations", "GET", "/invitations", "List recent completed orders with their review invitation status"), h.invitations)
	huma.Register(api, op("sendReviewInvitation", "POST", "/invitations/{order_id}/send", "Send an order's review invitation, or send it again within the limits"), h.sendInvitation)
}

func (h *Handler) list(ctx context.Context, in *listInput) (*output[model.List], error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.service.List(ctx, store, module.Filter{ReviewID: in.ReviewID, ProductID: in.ProductID, Page: in.Page, PerPage: in.PerPage, Status: in.Status, Rating: in.Rating, IncludeAllStatuses: true, Search: in.Search, MediaOnly: in.MediaOnly})
	if err != nil {
		return nil, mapError(err)
	}
	if out.Items == nil {
		out.Items = []model.Review{}
	}
	return answer(out), nil
}

func (h *Handler) media(ctx context.Context, in *mediaInput) (*output[ReviewMediaPreview], error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.service.Media(ctx, store, in.ID)
	if err != nil {
		return nil, mapError(err)
	}
	return answer(ReviewMediaPreview(out)), nil
}

func (h *Handler) moderate(ctx context.Context, in *moderateInput) (*output[model.Review], error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	if reply := in.Body.Action == "edit_reply" || in.Body.Action == "delete_reply"; reply != (in.Body.ReplyID > 0) {
		return nil, platformhttp.NewHumaError(422, "unprocessable_entity", "reply_id is required for edit_reply and delete_reply and not accepted otherwise",
			platformhttp.ErrorDetail{Field: "body.reply_id", Message: "reply_id goes with edit_reply and delete_reply only"})
	}
	out, err := h.service.Moderate(ctx, actor, module.Moderation{ID: in.ID, Action: in.Body.Action, Version: in.Body.Version, Key: in.Body.Key, Text: in.Body.Text, MediaID: in.Body.MediaID, ReplyID: in.Body.ReplyID})
	if err != nil {
		return nil, mapError(err)
	}
	return answer(out), nil
}

func (h *Handler) parseImport(ctx context.Context, in *parseImportInput) (*output[ReviewImportFile], error) {
	if _, err := identity.Store(ctx); err != nil {
		return nil, err
	}
	tooLarge := platformhttp.NewHumaError(http.StatusRequestEntityTooLarge, "upload_too_large", "Review files are limited to 5 MB; split the file")
	file := in.RawBody.Data().File
	if file.Size > model.MaxImportBytes {
		return nil, tooLarge
	}
	body, err := io.ReadAll(io.LimitReader(file, model.MaxImportBytes+1))
	if err != nil {
		return nil, huma.Error400BadRequest("Cannot read upload", err)
	}
	if len(body) > model.MaxImportBytes {
		return nil, tooLarge
	}
	out, err := model.ParseImport(bytes.NewReader(body))
	if err != nil {
		return nil, mapError(err)
	}
	return answer(ReviewImportFile(out)), nil
}

func (h *Handler) importBatch(ctx context.Context, in *importInput) (*output[[]ReviewImportResult], error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	photos := 0
	for _, r := range in.Body.Rows {
		photos += len(r.Photos)
	}
	if photos > model.MaxImportBatch {
		return nil, platformhttp.NewHumaError(422, "too_many_photos", "send at most 25 photo URLs per batch", platformhttp.ErrorDetail{Field: "body.rows", Message: "at most 25 photo URLs per batch"})
	}
	results, err := h.service.Import(ctx, actor, module.ImportRequest(in.Body))
	if err != nil {
		return nil, mapError(err)
	}
	out := make([]ReviewImportResult, len(results))
	for i, r := range results {
		out[i] = ReviewImportResult(r)
	}
	return answer(out), nil
}

func (h *Handler) settingsState(ctx context.Context, s module.Settings) (*output[ReviewSettingsState], error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := h.service.Deliveries(ctx, store)
	if err != nil {
		return nil, mapError(err)
	}
	deliveries := make([]ReviewDelivery, 0, len(rows))
	for _, d := range rows {
		deliveries = append(deliveries, ReviewDelivery(d))
	}
	return answer(ReviewSettingsState{Enabled: s.Enabled, DelayDays: s.DelayDays, ReminderDays: s.ReminderDays, Version: s.Version, Deliveries: deliveries}), nil
}

func (h *Handler) settings(ctx context.Context, _ *struct{}) (*output[ReviewSettingsState], error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	s, err := h.service.Settings(ctx, store)
	if err != nil {
		return nil, mapError(err)
	}
	return h.settingsState(ctx, s)
}

func (h *Handler) saveSettings(ctx context.Context, in *saveSettingsInput) (*output[ReviewSettingsState], error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	s, err := h.service.SavePolicy(ctx, actor, module.Settings{Enabled: in.Body.Enabled, DelayDays: in.Body.DelayDays, ReminderDays: in.Body.ReminderDays, Version: in.Body.Version})
	if err != nil {
		return nil, mapError(err)
	}
	return h.settingsState(ctx, s)
}

// acknowledge answers the settings with the deliveries still awaiting acknowledgement; acknowledging
// one that is already resolved changes nothing.
func (h *Handler) acknowledge(ctx context.Context, in *acknowledgeInput) (*output[ReviewSettingsState], error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	if err := h.service.ResolveDelivery(ctx, actor, in.ID); err != nil {
		return nil, mapError(err)
	}
	s, err := h.service.Settings(ctx, actor.StoreID)
	if err != nil {
		return nil, mapError(err)
	}
	return h.settingsState(ctx, s)
}

func (h *Handler) invitations(ctx context.Context, in *invitationsInput) (*output[ReviewInvitationPage], error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	page, err := h.service.Invitations(ctx, store, in.Page)
	if err != nil {
		return nil, mapError(err)
	}
	out := ReviewInvitationPage{Items: make([]ReviewInvitation, 0, len(page.Items)), Page: page.Page, Pages: page.Pages, Total: page.Total}
	for _, i := range page.Items {
		out.Items = append(out.Items, ReviewInvitation(i))
	}
	return answer(out), nil
}

func (h *Handler) sendInvitation(ctx context.Context, in *sendInvitationInput) (*output[ReviewInvitation], error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.service.SendInvitation(ctx, actor, in.OrderID)
	if err != nil {
		return nil, mapError(err)
	}
	return answer(ReviewInvitation(out)), nil
}

// mapError names the review outcomes; anything else is the shared mapping.
func mapError(err error) error {
	var soon *model.TooSoonError
	var upstream *adminerr.Error
	switch {
	case errors.Is(err, model.ErrImportFile):
		return platformhttp.NewHumaError(422, "invalid_review_file", err.Error(), platformhttp.ErrorDetail{Field: "file", Message: err.Error()})
	case errors.Is(err, module.ErrModeration), errors.Is(err, module.ErrInvalidIntake):
		return platformhttp.NewHumaError(422, "unprocessable_entity", err.Error())
	case errors.Is(err, module.ErrReviewNotFound):
		return platformhttp.NewHumaError(404, "not_found", err.Error())
	case errors.Is(err, module.ErrMediaAuthority):
		return platformhttp.NewHumaError(404, "not_found", "review attachment not available")
	case errors.Is(err, module.ErrConflict):
		return platformhttp.NewHumaError(409, "conflict", "This changed elsewhere; reload before saving.")
	case errors.As(err, &soon):
		return platformhttp.NewHumaError(429, "invitation_too_soon", err.Error(), platformhttp.ErrorDetail{Field: "retry_at", Message: soon.RetryAt.UTC().Format("2006-01-02T15:04:05Z")})
	case errors.Is(err, model.ErrLimit):
		return platformhttp.NewHumaError(429, "invitation_limit", err.Error())
	case errors.Is(err, model.ErrUnsubscribed):
		return platformhttp.NewHumaError(409, "customer_unsubscribed", err.Error())
	case errors.Is(err, module.ErrNotEligible):
		return platformhttp.NewHumaError(409, "not_eligible", err.Error())
	case errors.Is(err, module.ErrLinkExpired):
		return platformhttp.NewHumaError(409, "link_expired", err.Error())
	case errors.Is(err, module.ErrNoStorefront):
		return platformhttp.NewHumaError(409, "storefront_unavailable", err.Error())
	case errors.As(err, &upstream) && upstream.Code == "email_provider_required":
		return platformhttp.NewHumaError(409, upstream.Code, upstream.Message)
	case errors.As(err, &upstream) && upstream.Status == 404:
		return platformhttp.NewHumaError(404, "order_not_found", "order not found")
	}
	return wooerr.Map(err)
}
