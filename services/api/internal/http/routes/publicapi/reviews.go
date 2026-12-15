package publicapi

import (
	"context"
	"errors"

	"github.com/danielgtaylor/huma/v2"
	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/modules/reviews"
	model "tabcommerce.io/domain/reviews"
	platformhttp "tabcommerce.io/platform/http"
)

// WithReviews wires the store's review moderation and invitation policy service
// for the public review scopes.
func (h *Handler) WithReviews(r *reviews.Service) *Handler {
	h.reviews = r
	return h
}

func (h *Handler) registerReviews(api huma.API) {
	huma.Register(api, h.operation("integrationListReviews", "GET", "/reviews", "reviews.read", "List product reviews for moderation"), h.listReviews)
	huma.Register(api, h.operation("integrationPreviewReviewMedia", "GET", "/reviews/media/{media_id}", "reviews.read", "Read a protected review attachment preview"), h.previewReviewMedia)
	huma.Register(api, h.operation("integrationModerateReview", "POST", "/reviews/{review_id}/moderate", "reviews.write", "Moderate a product review, reply to it, edit or delete a store reply, or remove its media"), h.moderateReview)
	huma.Register(api, h.operation("integrationGetReviewSettings", "GET", "/reviews/settings", "reviews.settings", "Read review invitation policy and pending delivery alerts"), h.getReviewSettings)
	huma.Register(api, h.operation("integrationSaveReviewSettings", "PUT", "/reviews/settings", "reviews.settings", "Save review invitation policy at expected version"), h.saveReviewSettings)
	op := h.operation("integrationImportReviews", "POST", "/reviews/import", "reviews.write", "Import (or with dry_run check) up to 25 reviews into the store; rows already imported are skipped")
	op.MaxBodyBytes = 512 << 10
	huma.Register(api, op, h.importReviews)
	huma.Register(api, h.operation("integrationListReviewInvitations", "GET", "/reviews/invitations", "reviews.settings", "List recent completed orders with their review invitation status"), h.listReviewInvitations)
	huma.Register(api, h.operation("integrationSendReviewInvitation", "POST", "/reviews/invitations/{order_id}/send", "reviews.settings", "Send an order's review invitation, or send it again within the limits"), h.sendReviewInvitation)
	huma.Register(api, h.operation("integrationAcknowledgeReviewDelivery", "POST", "/reviews/deliveries/{operation_id}/acknowledge", "reviews.settings", "Acknowledge an uncertain review invitation delivery"), h.acknowledgeReviewDelivery)
}

type listReviewsInput struct {
	ReviewID  int64  `query:"review_id" minimum:"0"`
	ProductID int64  `query:"product_id" minimum:"0"`
	Page      int    `query:"page" default:"1" minimum:"1" maximum:"10000"`
	PerPage   int    `query:"per_page" default:"25" minimum:"1" maximum:"100"`
	Status    string `query:"status" default:"all" enum:"all,approve,hold,spam,trash"`
	Rating    int    `query:"rating" minimum:"0" maximum:"5"`
	MediaOnly bool   `query:"media_only"`
}

type listReviewsOutput struct {
	Body platformhttp.Envelope[model.List]
}

type reviewMediaInput struct {
	ID int64 `path:"media_id" minimum:"1"`
}

type ReviewMediaPreview struct {
	MIME  string `json:"mime_type"`
	Bytes string `json:"bytes"`
}

type reviewMediaOutput struct {
	Body platformhttp.Envelope[ReviewMediaPreview]
}

type moderateReviewInput struct {
	ID   int64 `path:"review_id" minimum:"1"`
	Body struct {
		Action  string `json:"action" enum:"approve,hold,spam,trash,reply,edit_reply,delete_reply,remove_media"`
		Version string `json:"expected_version" minLength:"1" maxLength:"64"`
		Key     string `json:"idempotency_key" minLength:"16" maxLength:"100" pattern:"^[A-Za-z0-9_-]+$"`
		Text    string `json:"text,omitempty" maxLength:"5000"`
		MediaID int64  `json:"media_id,omitempty" minimum:"0"`
		// ReplyID is the store reply edit_reply and delete_reply act on; no other action takes one.
		ReplyID int64 `json:"reply_id,omitempty" minimum:"0"`
	}
}

type reviewOutput struct {
	Body platformhttp.Envelope[model.Review]
}

type ReviewDelivery struct {
	ID        string `json:"id"`
	State     string `json:"state"`
	UpdatedAt string `json:"updated_at"`
}

type ReviewSettingsState struct {
	Enabled      bool             `json:"enabled"`
	DelayDays    int32            `json:"delay_days" minimum:"1" maximum:"90"`
	ReminderDays int32            `json:"reminder_days" minimum:"0" maximum:"30" doc:"One reminder this many days after the first invitation; 0: off"`
	Version      int64            `json:"version" minimum:"1"`
	Deliveries   []ReviewDelivery `json:"deliveries"`
}

type reviewSettingsOutput struct {
	Body platformhttp.Envelope[ReviewSettingsState]
}

type saveReviewSettingsInput struct {
	Body struct {
		Enabled      bool  `json:"enabled"`
		DelayDays    int32 `json:"delay_days" minimum:"1" maximum:"90"`
		ReminderDays int32 `json:"reminder_days,omitempty" minimum:"0" maximum:"30"`
		Version      int64 `json:"version" minimum:"1"`
	}
}

type acknowledgeDeliveryInput struct {
	ID string `path:"operation_id" minLength:"64" maxLength:"64"`
}

type emptyReviewOutput struct {
	Body platformhttp.Envelope[struct{}]
}

func (h *Handler) listReviews(ctx context.Context, in *listReviewsInput) (*listReviewsOutput, error) {
	if h.reviews == nil {
		return nil, platformhttp.NewHumaError(503, "reviews_unavailable", "product reviews are not available on this platform")
	}
	out, err := h.reviews.List(ctx, admission(ctx).StoreID, reviews.Filter{
		ReviewID:  in.ReviewID,
		ProductID: in.ProductID,
		Page:      in.Page,
		PerPage:   in.PerPage,
		Status:    in.Status,
		Rating:    in.Rating,
		MediaOnly: in.MediaOnly,
	})
	if err != nil {
		return nil, reviewRecordError(err)
	}
	if out.Items == nil {
		out.Items = []model.Review{}
	}
	return &listReviewsOutput{Body: platformhttp.Data(out)}, nil
}

func (h *Handler) previewReviewMedia(ctx context.Context, in *reviewMediaInput) (*reviewMediaOutput, error) {
	if h.reviews == nil {
		return nil, platformhttp.NewHumaError(503, "reviews_unavailable", "product reviews are not available on this platform")
	}
	out, err := h.reviews.Media(ctx, admission(ctx).StoreID, in.ID)
	if errors.Is(err, reviews.ErrMediaAuthority) {
		return nil, platformhttp.NewHumaError(404, "not_found", "review attachment not available")
	}
	if err != nil {
		return nil, mapError(err)
	}
	return &reviewMediaOutput{Body: platformhttp.Data(ReviewMediaPreview(out))}, nil
}

func (h *Handler) moderateReview(ctx context.Context, in *moderateReviewInput) (*reviewOutput, error) {
	if h.reviews == nil {
		return nil, platformhttp.NewHumaError(503, "reviews_unavailable", "product reviews are not available on this platform")
	}
	replyAction := in.Body.Action == "edit_reply" || in.Body.Action == "delete_reply"
	if replyAction != (in.Body.ReplyID > 0) {
		return nil, platformhttp.NewHumaError(422, "unprocessable_entity", "reply_id is required for edit_reply and delete_reply and not accepted otherwise",
			platformhttp.ErrorDetail{Field: "body.reply_id", Message: "reply_id goes with edit_reply and delete_reply only"})
	}
	out, err := h.reviews.Moderate(ctx, actor(ctx), reviews.Moderation{
		ID:      in.ID,
		Action:  in.Body.Action,
		Version: in.Body.Version,
		Key:     in.Body.Key,
		Text:    in.Body.Text,
		MediaID: in.Body.MediaID,
		ReplyID: in.Body.ReplyID,
	})
	if err != nil {
		var upstream *adminerr.Error
		var conflict *adminerr.ConflictError
		if (errors.As(err, &upstream) && upstream.Status == 409) || errors.As(err, &conflict) {
			return nil, platformhttp.NewHumaError(409, "conflict", err.Error())
		}
		return nil, reviewRecordError(err)
	}
	return &reviewOutput{Body: platformhttp.Data(out)}, nil
}

func reviewRecordError(err error) error {
	switch {
	case errors.Is(err, reviews.ErrModeration):
		return platformhttp.NewHumaError(422, "unprocessable_entity", err.Error())
	case errors.Is(err, reviews.ErrReviewNotFound):
		return platformhttp.NewHumaError(404, "not_found", err.Error())
	case errors.Is(err, reviews.ErrConflict):
		return platformhttp.NewHumaError(409, "conflict", "Review or operation changed; reload before moderating.")
	}
	return mapError(err)
}

func (h *Handler) getReviewSettings(ctx context.Context, _ *struct{}) (*reviewSettingsOutput, error) {
	if h.reviews == nil {
		return nil, platformhttp.NewHumaError(503, "reviews_unavailable", "product reviews are not available on this platform")
	}
	storeID := admission(ctx).StoreID
	settings, err := h.reviews.Settings(ctx, storeID)
	if err != nil {
		return nil, mapError(err)
	}
	deliveries, err := h.reviews.Deliveries(ctx, storeID)
	if err != nil {
		return nil, mapError(err)
	}
	return &reviewSettingsOutput{Body: platformhttp.Data(reviewSettingsState(settings, deliveries))}, nil
}

func (h *Handler) saveReviewSettings(ctx context.Context, in *saveReviewSettingsInput) (*reviewSettingsOutput, error) {
	if h.reviews == nil {
		return nil, platformhttp.NewHumaError(503, "reviews_unavailable", "product reviews are not available on this platform")
	}
	// Below the app's plan only switching everything off is accepted (billing.md "Plan features").
	a := actor(ctx)
	settings, err := h.reviews.SavePolicy(ctx, a, reviews.Settings{
		Enabled:      in.Body.Enabled,
		DelayDays:    in.Body.DelayDays,
		ReminderDays: in.Body.ReminderDays,
		Version:      in.Body.Version,
	})
	if err != nil {
		var upstream *adminerr.Error
		var conflict *adminerr.ConflictError
		if errors.Is(err, reviews.ErrConflict) || (errors.As(err, &upstream) && upstream.Status == 409) || errors.As(err, &conflict) {
			return nil, platformhttp.NewHumaError(409, "conflict", err.Error())
		}
		return nil, mapError(err)
	}
	deliveries, err := h.reviews.Deliveries(ctx, a.StoreID)
	if err != nil {
		return nil, mapError(err)
	}
	return &reviewSettingsOutput{Body: platformhttp.Data(reviewSettingsState(settings, deliveries))}, nil
}

func (h *Handler) acknowledgeReviewDelivery(ctx context.Context, in *acknowledgeDeliveryInput) (*emptyReviewOutput, error) {
	if h.reviews == nil {
		return nil, platformhttp.NewHumaError(503, "reviews_unavailable", "product reviews are not available on this platform")
	}
	if err := h.reviews.ResolveDelivery(ctx, actor(ctx), in.ID); err != nil {
		return nil, mapError(err)
	}
	return &emptyReviewOutput{Body: platformhttp.Data(struct{}{})}, nil
}

func reviewSettingsState(s reviews.Settings, in []reviews.Delivery) ReviewSettingsState {
	deliveries := make([]ReviewDelivery, 0, len(in))
	for _, d := range in {
		deliveries = append(deliveries, ReviewDelivery{ID: d.ID, State: d.State, UpdatedAt: d.UpdatedAt})
	}
	return ReviewSettingsState{
		Enabled:      s.Enabled,
		DelayDays:    s.DelayDays,
		ReminderDays: s.ReminderDays,
		Version:      s.Version,
		Deliveries:   deliveries,
	}
}

type importReviewsInput struct {
	Body reviews.ImportRequest
}

type importReviewsOutput struct {
	Body platformhttp.Envelope[[]reviews.ImportResult]
}

func (h *Handler) importReviews(ctx context.Context, in *importReviewsInput) (*importReviewsOutput, error) {
	if h.reviews == nil {
		return nil, platformhttp.NewHumaError(503, "reviews_unavailable", "product reviews are not available on this platform")
	}
	photos := 0
	for _, r := range in.Body.Rows {
		photos += len(r.Photos)
	}
	if photos > 25 {
		return nil, platformhttp.NewHumaError(422, "too_many_photos", "send at most 25 photo URLs per batch", platformhttp.ErrorDetail{Field: "body.rows", Message: "at most 25 photo URLs per batch"})
	}
	out, err := h.reviews.Import(ctx, actor(ctx), in.Body)
	if err != nil {
		return nil, reviewError(err)
	}
	return &importReviewsOutput{Body: platformhttp.Data(out)}, nil
}

type listReviewInvitationsInput struct {
	Page int `query:"page" default:"1" minimum:"1" maximum:"400"`
}

type reviewInvitationsOutput struct {
	Body platformhttp.Envelope[reviews.InvitationPage]
}

func (h *Handler) listReviewInvitations(ctx context.Context, in *listReviewInvitationsInput) (*reviewInvitationsOutput, error) {
	if h.reviews == nil {
		return nil, platformhttp.NewHumaError(503, "reviews_unavailable", "product reviews are not available on this platform")
	}
	out, err := h.reviews.Invitations(ctx, admission(ctx).StoreID, in.Page)
	if err != nil {
		return nil, reviewError(err)
	}
	return &reviewInvitationsOutput{Body: platformhttp.Data(out)}, nil
}

type sendReviewInvitationInput struct {
	OrderID int64 `path:"order_id" minimum:"1"`
}

type reviewInvitationOutput struct {
	Body platformhttp.Envelope[reviews.Invitation]
}

func (h *Handler) sendReviewInvitation(ctx context.Context, in *sendReviewInvitationInput) (*reviewInvitationOutput, error) {
	if h.reviews == nil {
		return nil, platformhttp.NewHumaError(503, "reviews_unavailable", "product reviews are not available on this platform")
	}
	out, err := h.reviews.SendInvitation(ctx, actor(ctx), in.OrderID)
	if err != nil {
		return nil, reviewError(err)
	}
	return &reviewInvitationOutput{Body: platformhttp.Data(out)}, nil
}

// reviewError maps the review import and invitation outcomes; anything else is the shared mapping.
func reviewError(err error) error {
	var soon *model.TooSoonError
	var upstream *adminerr.Error
	switch {
	case errors.Is(err, reviews.ErrInvalidIntake):
		return platformhttp.NewHumaError(422, "unprocessable_entity", err.Error())
	case errors.As(err, &soon):
		return platformhttp.NewHumaError(429, "invitation_too_soon", err.Error(), platformhttp.ErrorDetail{Field: "retry_at", Message: soon.RetryAt.UTC().Format("2006-01-02T15:04:05Z")})
	case errors.Is(err, model.ErrLimit):
		return platformhttp.NewHumaError(429, "invitation_limit", err.Error())
	case errors.Is(err, model.ErrUnsubscribed):
		return platformhttp.NewHumaError(409, "customer_unsubscribed", err.Error())
	case errors.Is(err, reviews.ErrNotEligible):
		return platformhttp.NewHumaError(409, "not_eligible", err.Error())
	case errors.Is(err, reviews.ErrLinkExpired):
		return platformhttp.NewHumaError(409, "link_expired", err.Error())
	case errors.Is(err, reviews.ErrNoStorefront):
		return platformhttp.NewHumaError(409, "storefront_unavailable", err.Error())
	case errors.As(err, &upstream) && upstream.Code == "email_provider_required":
		return platformhttp.NewHumaError(409, upstream.Code, upstream.Message)
	case errors.As(err, &upstream) && upstream.Status == 404:
		return platformhttp.NewHumaError(404, "order_not_found", "order not found")
	case errors.As(err, &upstream) && upstream.Status >= 400 && upstream.Status < 500:
		return platformhttp.NewHumaError(422, "store_refused", upstream.Message)
	}
	return mapError(err)
}
