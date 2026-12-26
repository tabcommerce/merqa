package publicapi

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"time"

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
	activityOp      = "integrationSupportActivity"
	metricsOp       = "integrationSupportMetrics"
	supportRead     = "support.read"
	supportReply    = "support.reply"
	searchSupportOp = "integrationSearchSupportConversations"
	listPendingOp   = "integrationListPendingSupport"
	getThreadOp     = "integrationGetSupportConversation"
	manageThreadOp  = "integrationManageSupportConversation"
)

func (h *Handler) registerSupport(api huma.API) {
	h.registerSupportOperations(api)
	const item = "/support/conversations/{conversation_id}"
	stream := h.operation("integrationSupportEvents", "GET", "/support/events", supportRead, "Receive a bounded server-sent hint to read activity after since")
	stream.Responses = map[string]*huma.Response{"200": {Description: "Inbox change hint", Content: map[string]*huma.MediaType{"text/event-stream": {Schema: &huma.Schema{Type: "string"}}}}}
	huma.Register(api, stream, h.events)
	huma.Register(api, h.operation(activityOp, "GET", "/support/activity", supportRead, "List retained threads changed after an activity cursor"), h.activity)
	huma.Register(api, h.operation(metricsOp, "GET", "/support/metrics", supportRead, "Summarize retained support activity over a trailing period"), h.metrics)
	huma.Register(api, h.operation(listPendingOp, "GET", "/support/pending", supportRead, "List pending conversations eligible for automated replies"), h.pendingSupport)
	// Keep the search text out of the request URL and access logs.
	huma.Register(api, h.operation(searchSupportOp, "POST", "/support/conversations/search", supportRead, "Find conversations by literal message text, including staff and resolved conversations"), h.searchSupport)
	huma.Register(api, h.operation(getThreadOp, "GET", item, supportRead, "Read private support messages after a sequence number"), h.supportThread)
	action := h.operation(manageThreadOp, "POST", item+"/actions", supportReply, "Reply or resolve, hand off as a bot, or take over and release as a signed-in member")
	action.MaxBodyBytes = 7 << 20
	huma.Register(api, action, h.supportAction)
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
	case errors.Is(err, support.ErrDailyQuota):
		return platformhttp.NewHumaError(429, "support_daily_quota", "Daily file limit reached. Text replies are still available.")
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
	if err == nil && in.Pending {
		if a := admission(ctx); !a.Online {
			err = h.support.RecordSync(ctx, a.ID)
		}
	}
	if page.Items == nil {
		page.Items = []support.Conversation{}
	}
	return supportResult(SupportPage(page), err)
}

type supportThreadInput struct {
	ID    uuid.UUID `path:"conversation_id"`
	After int64     `query:"after" minimum:"0"`
}

type Thread struct {
	support.Thread
	BotAvailable *bool `json:"bot_available,omitempty"`
}

func (h *Handler) supportThread(ctx context.Context, in *supportThreadInput) (*supportOutput[Thread], error) {
	if h.support == nil {
		return nil, supportError(nil)
	}
	thread, err := h.support.Read(ctx, in.ID, in.After)
	if thread.Messages == nil {
		thread.Messages = []support.Message{}
	}
	out := Thread{Thread: thread}
	if err == nil && admission(ctx).Online {
		available, e := h.support.BotAvailable(ctx)
		if e != nil {
			return nil, supportError(e)
		}
		out.BotAvailable = &available
	}
	return supportResult(out, err)
}

type SupportAction struct {
	Filename        string `json:"filename,omitempty" maxLength:"255"`
	Attachment      string `json:"attachment,omitempty" maxLength:"6990508" writeOnly:"true"`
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
	if (cmd.Action == "reply") != (cmd.Text != "" || cmd.Attachment != "") || (cmd.Attachment == "") != (cmd.Filename == "") {
		return nil, supportError(support.ErrInvalid)
	}
	data, decodeErr := base64.StdEncoding.Strict().DecodeString(cmd.Attachment)
	if decodeErr != nil || cmd.Attachment != "" && len(data) == 0 {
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
		Name: cmd.Filename, Data: data, Action: cmd.Action, Text: cmd.Text, ExpectedVersion: cmd.ExpectedVersion, IdempotencyKey: cmd.IdempotencyKey,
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

type SupportActivity struct {
	Since string `query:"since" json:"since,omitempty" maxLength:"128"`
	Limit int32  `query:"limit" json:"limit,omitempty" minimum:"1" maximum:"50"`
}
type SupportPeriod struct {
	Days int `query:"days" json:"days,omitempty" minimum:"1" maximum:"90"`
}

func (h *Handler) activity(ctx context.Context, in *SupportActivity) (*supportOutput[SupportPage], error) {
	return h.supportPage(ctx, support.ListInput{Activity: true, Since: in.Since, Limit: in.Limit})
}
func (h *Handler) metrics(ctx context.Context, in *SupportPeriod) (*supportOutput[support.Metrics], error) {
	if h.support == nil {
		return nil, supportError(nil)
	}
	if in.Days == 0 {
		in.Days = 7
	}
	return supportResult(h.support.Metrics(ctx, in.Days))
}

type supportEventInput struct {
	Since string `query:"since" maxLength:"128"`
}

// A bounded stream carries no transcript or IDs. Each reconnect repeats
// admission. Subscribe before checking the cursor to catch concurrent writes.
func (h *Handler) events(ctx context.Context, in *supportEventInput) (*huma.StreamResponse, error) {
	if h.support == nil {
		return nil, supportError(nil)
	}
	changes, stop, err := h.support.Watch(ctx, uuid.Nil)
	if err != nil {
		return nil, supportError(err)
	}
	page, err := h.support.List(ctx, support.ListInput{Activity: true, Since: in.Since, Limit: 1})
	if err != nil {
		stop()
		return nil, supportError(err)
	}
	return &huma.StreamResponse{Body: func(c huma.Context) {
		defer stop()
		c.SetHeader("Content-Type", "text/event-stream")
		c.SetHeader("X-Accel-Buffering", "no")
		out := c.BodyWriter()
		if _, err := io.WriteString(out, "retry: 1500\n\n"); err != nil {
			return
		}
		if f, ok := out.(http.Flusher); ok {
			f.Flush()
		}
		if len(page.Items) == 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(7 * time.Second):
				return
			case _, ok := <-changes:
				if !ok {
					return
				}
			}
		}
		_, _ = io.WriteString(out, "event: changed\ndata: {}\n\n")
	}}, nil
}
