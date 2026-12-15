package publicapi

import (
	"context"
	"strings"
)

type reviewSearch struct {
	ReviewID  int64  `json:"review_id,omitempty" minimum:"1"`
	ProductID int64  `json:"product_id,omitempty" minimum:"1"`
	Page      int    `json:"page,omitempty" minimum:"1" maximum:"10000"`
	PerPage   int    `json:"per_page,omitempty" minimum:"1" maximum:"100"`
	Status    string `json:"status,omitempty" enum:"all,approve,hold,spam,trash"`
	Rating    int    `json:"rating,omitempty" minimum:"1" maximum:"5"`
	MediaOnly bool   `json:"media_only,omitempty"`
}
type reviewChange struct {
	MCPDraftKey
	ReviewID int64  `json:"review_id" minimum:"1"`
	Expected string `json:"expected_version" minLength:"1" maxLength:"64"`
	Action   string `json:"action" enum:"approve,hold,spam,trash,reply,edit_reply"`
	Text     string `json:"text,omitempty" maxLength:"5000"`
	ReplyID  int64  `json:"reply_id,omitempty" minimum:"1"`
}
type invitationPolicy struct {
	Expected int64 `json:"expected_version" minimum:"1"`
	Enabled  bool  `json:"enabled"`
	Delay    int32 `json:"delay_days" minimum:"1" maximum:"90"`
	Reminder int32 `json:"reminder_days" minimum:"0" maximum:"30" doc:"Zero turns reminders off."`
}

func (h *Handler) mcpReviews(tools map[string]mcpTool) {
	bindTool(tools, "list_reviews", "integrationListReviews", "Read reviews, replies and versions. Use hold for pending reviews or review_id to check one.", queryTool, func(ctx context.Context, in reviewSearch) (any, error) {
		out, err := h.listReviews(ctx, &listReviewsInput{ReviewID: in.ReviewID, ProductID: in.ProductID, Status: in.Status, Rating: in.Rating, MediaOnly: in.MediaOnly, Page: max(1, in.Page), PerPage: pageSize(in.PerPage)})
		if err != nil {
			return nil, err
		}
		return out.Body, nil
	})
	bindTool(tools, "get_review_media", "integrationPreviewReviewMedia", "Read a protected moderation preview by media ID. Keep attachment data private.", queryTool, func(ctx context.Context, in struct {
		ID int64 `json:"media_id" minimum:"1"`
	}) (any, error) {
		out, err := h.previewReviewMedia(ctx, &reviewMediaInput{ID: in.ID})
		if err != nil {
			return nil, err
		}
		return out.Body, nil
	})
	bindTool(tools, "moderate_review", "integrationModerateReview", "Confirm changing review visibility or posting a public store reply. Supply text only for reply or edit_reply, reply_id only for edit_reply.", changeExisting, func(ctx context.Context, in reviewChange) (any, error) {
		if (in.Action == "reply" || in.Action == "edit_reply") != (strings.TrimSpace(in.Text) != "") {
			return nil, invalidEdit()
		}
		req := moderateReviewInput{ID: in.ReviewID}
		req.Body.Action, req.Body.Version, req.Body.Key, req.Body.Text, req.Body.ReplyID = in.Action, in.Expected, in.scoped(ctx), in.Text, in.ReplyID
		out, err := h.moderateReview(ctx, &req)
		if err != nil {
			return nil, err
		}
		return out.Body, nil
	})
	bindTool(tools, "get_review_settings", "integrationGetReviewSettings", "Read review invitation policy, version and delivery alerts.", queryTool, func(ctx context.Context, in struct{}) (any, error) {
		out, err := h.getReviewSettings(ctx, &in)
		if err != nil {
			return nil, err
		}
		return out.Body, nil
	})
	bindTool(tools, "update_review_settings", "integrationSaveReviewSettings", "Confirm a change to automatic customer email invitations and reminders.", changeExisting, func(ctx context.Context, in invitationPolicy) (any, error) {
		var req saveReviewSettingsInput
		req.Body.Version, req.Body.Enabled, req.Body.DelayDays, req.Body.ReminderDays = in.Expected, in.Enabled, in.Delay, in.Reminder
		out, err := h.saveReviewSettings(ctx, &req)
		if err != nil {
			return nil, err
		}
		return out.Body, nil
	})
	bindTool(tools, "list_review_invitations", "integrationListReviewInvitations", "Inspect recent orders and review invitation delivery status before sending.", queryTool, func(ctx context.Context, in struct {
		Page int `json:"page,omitempty" minimum:"1" maximum:"400"`
	}) (any, error) {
		out, err := h.listReviewInvitations(ctx, &listReviewInvitationsInput{Page: max(1, in.Page)})
		if err != nil {
			return nil, err
		}
		return out.Body, nil
	})
	bindTool(tools, "send_review_invitation", "integrationSendReviewInvitation", "Confirm sending or resending a real invitation email for one eligible order. Never retry automatically.", changeExisting, func(ctx context.Context, in orderArgs) (any, error) {
		out, err := h.sendReviewInvitation(ctx, &sendReviewInvitationInput{OrderID: in.OrderID})
		if err != nil {
			return nil, err
		}
		return out.Body, nil
	})
	tools["update_review_settings"].definition.Annotations.OpenWorldHint = new(true)
	tools["send_review_invitation"].definition.Annotations.OpenWorldHint = new(true)
}
