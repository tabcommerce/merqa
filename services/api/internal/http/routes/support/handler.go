// Package support exposes the private merchant inbox.
package support

import (
	"context"
	"errors"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/domain/support"
	platformhttp "tabcommerce.io/platform/http"
)

type Handler struct{ s *support.Service }

func NewHandler(s *support.Service) *Handler { return &Handler{s} }

type output[T any] struct {
	CacheControl string `header:"Cache-Control"`
	Body         platformhttp.Envelope[T]
}

func answer[T any](v T, err error) (*output[T], error) {
	if err != nil {
		return nil, problem(err)
	}
	return &output[T]{"private, no-store", platformhttp.Data(v)}, nil
}
func problem(err error) error {
	switch {
	case errors.Is(err, support.ErrDailyQuota):
		return huma.Error429TooManyRequests("Daily file limit reached. Text replies are still available.")
	case errors.Is(err, support.ErrNotFound):
		return huma.Error404NotFound("Support item not found")
	case errors.Is(err, support.ErrConflict):
		return huma.Error409Conflict("Refresh the support data and check the request key")
	case errors.Is(err, support.ErrInvalid):
		return huma.Error422UnprocessableEntity("Invalid support request")
	case errors.Is(err, support.ErrForbidden):
		return huma.Error403Forbidden("Action not allowed")
	default:
		return huma.Error503ServiceUnavailable("Support unavailable")
	}
}

type Inbox struct {
	Before string `query:"before" maxLength:"128"`
	Limit  int32  `query:"limit" minimum:"1" maximum:"100" default:"25"`
	Search string `query:"q" maxLength:"128"`
}
type SupportInboxPage support.Page
type ThreadID struct {
	ID uuid.UUID `path:"conversation_id"`
}
type SupportStaffAction struct {
	Action          string `json:"action" enum:"reply,takeover,release,resolve"`
	Text            string `json:"text,omitempty" maxLength:"8192"`
	ExpectedVersion int64  `json:"expected_version" minimum:"1"`
	IdempotencyKey  string `json:"idempotency_key" minLength:"1" maxLength:"96"`
	Filename        string `json:"filename,omitempty" maxLength:"255"`
	Attachment      []byte `json:"attachment,omitempty"`
}
type download struct {
	Cache       string `header:"Cache-Control"`
	Type        string `header:"Content-Type"`
	Disposition string `header:"Content-Disposition"`
	Nosniff     string `header:"X-Content-Type-Options"`
	Body        []byte
}

func (h *Handler) Register(api huma.API) {
	h.registerVisitorAccess(api)
	h.registerCapacity(api)
	h.registerDuty(api)
	op := func(id, method, path, summary string) huma.Operation {
		return huma.Operation{OperationID: id, Method: method, Path: "/api/v1/support/conversations" + path, Summary: summary, Tags: []string{"support"}, MaxBodyBytes: 7 << 20}
	}
	huma.Register(api, op("listSupportConversations", "GET", "", "Search the store inbox"), func(ctx context.Context, in *Inbox) (*output[SupportInboxPage], error) {
		if err := identity.Permit(ctx, "support.read"); err != nil {
			return nil, err
		}
		page, err := h.s.List(ctx, support.ListInput{Before: in.Before, Limit: in.Limit, Search: in.Search})
		return answer(SupportInboxPage(page), err)
	})
	huma.Register(api, op("readSupportConversation", "GET", "/{conversation_id}", "Read a conversation after a sequence number"), func(ctx context.Context, in *struct {
		ThreadID
		After int64 `query:"after" minimum:"0"`
	}) (*output[support.Thread], error) {
		if err := identity.Permit(ctx, "support.read"); err != nil {
			return nil, err
		}
		return answer(h.s.Read(ctx, in.ID, in.After))
	})
	huma.Register(api, op("manageSupportConversation", "POST", "/{conversation_id}/actions", "Reply or change control of a conversation"), func(ctx context.Context, in *struct {
		ThreadID
		Body SupportStaffAction
	}) (*output[support.Thread], error) {
		if err := identity.Permit(ctx, "support.reply"); err != nil {
			return nil, err
		}
		user, err := identity.User(ctx)
		if err != nil {
			return nil, err
		}
		b := in.Body
		return answer(h.s.Act(ctx, in.ID, support.Actor{Kind: "staff", ID: user}, support.Command{Action: b.Action, Text: b.Text, ExpectedVersion: b.ExpectedVersion, IdempotencyKey: b.IdempotencyKey, Name: b.Filename, Data: b.Attachment}))
	})
	file := op("downloadSupportAttachment", "GET", "/{conversation_id}/files/{file_id}", "Download one private attachment")
	file.Responses = map[string]*huma.Response{"200": {Description: "Private file", Content: map[string]*huma.MediaType{"application/octet-stream": {Schema: &huma.Schema{Type: "string", Format: "binary"}}}}}
	huma.Register(api, file, func(ctx context.Context, in *struct {
		ThreadID
		File uuid.UUID `path:"file_id"`
	}) (*download, error) {
		if err := identity.Permit(ctx, "support.read"); err != nil {
			return nil, err
		}
		f, err := h.s.File(ctx, in.ID, in.File)
		if err != nil {
			return nil, problem(err)
		}
		return &download{"private, no-store", "application/octet-stream", "attachment", "nosniff", f.Data}, nil
	})
}
