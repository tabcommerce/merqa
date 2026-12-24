package publicapi

import (
	"context"
	"errors"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"tabcommerce.io/domain/support"
	"tabcommerce.io/domain/supportwake"
	platformhttp "tabcommerce.io/platform/http"
)

func (h *Handler) WithSupport(s *support.Service) *Handler {
	h.support = s
	return h
}

func (h *Handler) WithSupportWake(s *supportwake.Service) *Handler {
	h.wake = s
	return h
}

const (
	supportRead     = "support.read"
	supportReply    = "support.reply"
	searchSupportOp = "integrationSearchSupportConversations"
	listPendingOp   = "integrationListPendingSupport"
	getThreadOp     = "integrationGetSupportConversation"
	manageThreadOp  = "integrationManageSupportConversation"
)

func (h *Handler) registerSupport(api huma.API) {
	const item = "/support/conversations/{conversation_id}"
	huma.Register(api, h.operation(listPendingOp, "GET", "/support/pending", supportRead, "List pending conversations eligible for automated replies"), h.pendingSupport)
	// Keep the search text out of the request URL and access logs.
	huma.Register(api, h.operation(searchSupportOp, "POST", "/support/conversations/search", supportRead, "Find conversations by literal message text, including staff and resolved conversations"), h.searchSupport)
	huma.Register(api, h.operation(getThreadOp, "GET", item, supportRead, "Read private support messages after a sequence number"), h.supportThread)
	huma.Register(api, h.operation(manageThreadOp, "POST", item+"/actions", supportReply, "Reply or resolve, hand off as a bot, or take over and release as a signed-in member"), h.supportAction)
	file := h.operation("integrationGetSupportFile", "GET", item+"/files/{file_id}", supportRead, "Download one private support attachment")
	file.Responses = map[string]*huma.Response{"200": {Description: "Private attachment", Content: map[string]*huma.MediaType{"application/octet-stream": {Schema: &huma.Schema{Type: "string", Format: "binary"}}}}}
	huma.Register(api, file, h.supportFile)
	op := h.operation("integrationSubscribeSupport", "POST", "/support/wakeups", supportRead, "Connect this credential to a Grok Routine")
	op.MaxBodyBytes = 16 << 10
	huma.Register(api, op, h.subscribeSupport)
	huma.Register(api, h.operation("integrationUnsubscribeSupport", "DELETE", "/support/wakeups/{subscription_id}", supportRead, "Stop a support wakeup for this credential"), h.unsubscribeSupport)
}

type SupportQueue struct {
	Before string `query:"before" json:"before,omitempty" maxLength:"128"`
	Limit  int32  `query:"limit" json:"limit,omitempty" minimum:"1" maximum:"50"`
}

type SupportPage support.Page
type supportOutput[T any] struct{ Body platformhttp.Envelope[T] }

func supportResult[T any](out T, err error) (*supportOutput[T], error) {
	if err != nil {
		return nil, supportError(err)
	}
	return &supportOutput[T]{Body: platformhttp.Data(out)}, nil
}

func supportError(err error) error {
	switch {
	case errors.Is(err, support.ErrNotFound):
		return platformhttp.NewHumaError(404, "support_not_found", "Support item not found.")
	case errors.Is(err, support.ErrConflict):
		return platformhttp.NewHumaError(409, "support_conflict", "Check current conversation state and request key before retrying.")
	case errors.Is(err, support.ErrInvalid), errors.Is(err, supportwake.ErrInvalid):
		return platformhttp.NewHumaError(422, "invalid_support_request", "Invalid support request.")
	case errors.Is(err, support.ErrForbidden), errors.Is(err, supportwake.ErrForbidden):
		return platformhttp.NewHumaError(403, "support_forbidden", "Support operation not allowed.")
	default:
		return platformhttp.NewHumaError(503, "support_unavailable", "Support operation unavailable.")
	}
}

func (h *Handler) pendingSupport(ctx context.Context, in *SupportQueue) (*supportOutput[SupportPage], error) {
	return h.supportPage(ctx, support.ListInput{Pending: true, Before: in.Before, Limit: in.Limit})
}

type SupportSearch struct {
	SupportQueue
	Q string `json:"q,omitempty" maxLength:"128"`
}

type supportSearchInput struct{ Body SupportSearch }

func (h *Handler) searchSupport(ctx context.Context, in *supportSearchInput) (*supportOutput[SupportPage], error) {
	return h.supportPage(ctx, support.ListInput{Search: in.Body.Q, Before: in.Body.Before, Limit: in.Body.Limit})
}

func (h *Handler) supportPage(ctx context.Context, in support.ListInput) (*supportOutput[SupportPage], error) {
	if h.support == nil {
		return nil, supportError(nil)
	}
	page, err := h.support.List(ctx, in)
	if page.Items == nil {
		page.Items = []support.Conversation{}
	}
	return supportResult(SupportPage(page), err)
}

type supportThreadInput struct {
	ID    uuid.UUID `path:"conversation_id"`
	After int64     `query:"after" minimum:"0"`
}

func (h *Handler) supportThread(ctx context.Context, in *supportThreadInput) (*supportOutput[support.Thread], error) {
	if h.support == nil {
		return nil, supportError(nil)
	}
	thread, err := h.support.Read(ctx, in.ID, in.After)
	if thread.Messages == nil {
		thread.Messages = []support.Message{}
	}
	return supportResult(thread, err)
}

type SupportAction struct {
	Action          string `json:"action" enum:"reply,handoff,resolve,takeover,release"`
	Text            string `json:"text,omitempty" maxLength:"8192"`
	ExpectedVersion int64  `json:"expected_version" minimum:"1"`
	IdempotencyKey  string `json:"idempotency_key" minLength:"1" maxLength:"96" pattern:"^[!-~]+$"`
}

type supportActionInput struct {
	ID   uuid.UUID `path:"conversation_id"`
	Body SupportAction
}

type SupportAck struct {
	OK bool `json:"ok"`
}

func (h *Handler) supportAction(ctx context.Context, in *supportActionInput) (*supportOutput[SupportAck], error) {
	if h.support == nil {
		return nil, supportError(nil)
	}
	cmd := in.Body
	if (cmd.Action == "reply") != (cmd.Text != "") {
		return nil, supportError(support.ErrInvalid)
	}
	// The credential determines the sender. Only online grants carry a live member.
	ad := admission(ctx)
	actor := support.Actor{Kind: "bot", ID: ad.ID}
	if ad.Online {
		actor = support.Actor{Kind: "staff", ID: ad.UserID}
	} else if cmd.Action == "takeover" || cmd.Action == "release" {
		return nil, supportError(support.ErrInvalid)
	}
	_, err := h.support.Act(ctx, in.ID, actor, support.Command{
		Action: cmd.Action, Text: cmd.Text, ExpectedVersion: cmd.ExpectedVersion, IdempotencyKey: cmd.IdempotencyKey,
	})
	return supportResult(SupportAck{OK: true}, err)
}

type supportFileInput struct {
	ID   uuid.UUID `path:"conversation_id"`
	File uuid.UUID `path:"file_id"`
}

type supportDownload struct {
	ContentType string `header:"Content-Type"`
	Disposition string `header:"Content-Disposition"`
	Nosniff     string `header:"X-Content-Type-Options"`
	Body        []byte
}

func (h *Handler) supportFile(ctx context.Context, in *supportFileInput) (*supportDownload, error) {
	if h.support == nil {
		return nil, supportError(nil)
	}
	file, err := h.support.File(ctx, in.ID, in.File)
	if err != nil {
		return nil, supportError(err)
	}
	return &supportDownload{ContentType: "application/octet-stream", Disposition: "attachment", Nosniff: "nosniff", Body: file.Data}, nil
}

type supportSubscribeInput struct {
	Body struct {
		URL    string `json:"url" writeOnly:"true"`
		Secret string `json:"secret" writeOnly:"true"`
	}
}
type SupportSubscription struct {
	ID uuid.UUID `json:"id"`
}

func (h *Handler) subscribeSupport(ctx context.Context, in *supportSubscribeInput) (*supportOutput[SupportSubscription], error) {
	if h.wake == nil {
		return nil, supportError(nil)
	}
	id, _, err := h.wake.Subscribe(ctx, admission(ctx).ID, supportwake.Grok, in.Body.URL, in.Body.Secret, 0)
	return supportResult(SupportSubscription{ID: id}, err)
}

type supportUnsubscribeInput struct {
	ID uuid.UUID `path:"subscription_id"`
}

func (h *Handler) unsubscribeSupport(ctx context.Context, in *supportUnsubscribeInput) (*supportOutput[SupportAck], error) {
	if h.wake == nil {
		return nil, supportError(nil)
	}
	return supportResult(SupportAck{OK: true}, h.wake.Unsubscribe(ctx, admission(ctx).ID, in.ID))
}
