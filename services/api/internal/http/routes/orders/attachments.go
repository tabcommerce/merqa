package orders

import (
	"context"
	"errors"
	"io"
	"mime"
	"strconv"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/http/upload"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/orders"
	"tabcommerce.io/domain/downloads"
	platformhttp "tabcommerce.io/platform/http"
	"tabcommerce.io/platform/membudget"
)

type attachmentPath struct {
	Order int64 `path:"order_id" minimum:"1"`
}
type attachmentListOutput struct {
	Body platformhttp.Envelope[[]downloads.Attachment]
}
type attachmentOutput struct {
	Body platformhttp.Envelope[downloads.Attachment]
}
type attachmentForm struct {
	File huma.FormFile `form:"file" contentType:"image/png,image/jpeg,application/pdf,application/octet-stream" required:"true"`
}
type attachmentUpload struct {
	Order    int64     `path:"order_id" minimum:"1"`
	Key      uuid.UUID `header:"X-Merqa-Idempotency-Key" required:"true" format:"uuid"`
	Line     int64     `query:"line_id" minimum:"0"`
	ID       string    `query:"replace" format:"uuid"`
	Expected int64     `query:"revision" minimum:"0"`
	RawBody  huma.MultipartFormFiles[attachmentForm]
}

func attachmentError(err error) error {
	switch {
	case errors.Is(err, downloads.ErrConflict):
		return platformhttp.NewHumaError(409, "attachment_conflict", "Reload attachments before making another change.")
	case errors.Is(err, downloads.ErrDenied):
		return huma.Error404NotFound("Order or attachment not found.")
	case errors.Is(err, downloads.ErrInvalid):
		return platformhttp.NewHumaError(422, "invalid_attachment", "Use a PDF, PNG or JPEG up to 10 MiB and a valid name.")
	default:
		return mapError(err)
	}
}

// AttachmentRoutes shares the file and concurrency rules across session and
// owner-key transports, each with its own explicit authorization boundary.
type AttachmentRoutes struct {
	Orders    *orders.Service
	Authorize func(context.Context, string) (audit.Actor, error)
	Operation func(id, method, suffix, summary string) huma.Operation
}

func (h *Handler) registerAttachments(api huma.API) {
	routes := AttachmentRoutes{Orders: h.orders,
		Authorize: func(ctx context.Context, scope string) (audit.Actor, error) {
			if err := identity.Permit(ctx, scope); err != nil {
				return audit.Actor{}, err
			}
			return identity.Actor(ctx)
		},
		Operation: func(id, method, suffix, summary string) huma.Operation {
			return huma.Operation{OperationID: id, Method: method, Path: "/api/v1/orders/{order_id}/attachments" + suffix, Summary: summary, Tags: []string{"orders"}}
		}}
	routes.Register(api)
	huma.Register(api, huma.Operation{OperationID: "downloadOrderArtwork", Method: "GET", Path: "/api/v1/orders/{order_id}/lines/{line_id}/artwork/{index}", Tags: []string{"orders"}, Summary: "Download a buyer's original artwork"}, func(ctx context.Context, in *struct {
		Order int64 `path:"order_id" minimum:"1"`
		Line  int64 `path:"line_id" minimum:"1"`
		Index int32 `path:"index" minimum:"0" maximum:"19"`
	}) (*huma.StreamResponse, error) {
		if _, err := routes.Authorize(ctx, "orders.read"); err != nil {
			return nil, err
		}
		name, raw, err := h.orders.Artwork(ctx, in.Order, in.Line, in.Index)
		if err != nil {
			return nil, attachmentError(err)
		}
		return &huma.StreamResponse{Body: func(c huma.Context) {
			c.SetHeader("Cache-Control", "private, no-store")
			c.SetHeader("Content-Type", "application/octet-stream")
			c.SetHeader("X-Content-Type-Options", "nosniff")
			c.SetHeader("Content-Security-Policy", "default-src 'none'; sandbox")
			c.SetHeader("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
			c.SetHeader("Content-Length", strconv.Itoa(len(raw)))
			_, _ = c.BodyWriter().Write(raw)
		}}, nil
	})
}
func (h AttachmentRoutes) saveAttachment(ctx context.Context, order int64, m downloads.AttachmentChange) (*attachmentOutput, error) {
	actor, err := h.Authorize(ctx, "orders.write")
	if err != nil {
		return nil, err
	}
	f, err := h.Orders.SaveAttachment(ctx, actor, order, m)
	if err != nil {
		return nil, attachmentError(err)
	}
	return &attachmentOutput{Body: platformhttp.Data(f)}, nil
}
func (h AttachmentRoutes) Register(api huma.API) {
	op := h.Operation
	huma.Register(api, op("listOrderAttachments", "GET", "", "Order attachment history, including withdrawn revisions"), func(ctx context.Context, in *attachmentPath) (*attachmentListOutput, error) {
		if _, err := h.Authorize(ctx, "orders.read"); err != nil {
			return nil, err
		}
		list, err := h.Orders.Attachments(ctx, in.Order)
		if err != nil {
			return nil, attachmentError(err)
		}
		return &attachmentListOutput{Body: platformhttp.Data(list)}, nil
	})
	add := op("uploadOrderAttachment", "POST", "", "Upload an internal order file or append a private version to an existing attachment")
	add.MaxBodyBytes = downloads.MaxAttachmentBytes + (1 << 20)
	add.Middlewares = huma.Middlewares{func(c huma.Context, next func(huma.Context)) {
		if _, err := h.Authorize(c.Context(), "orders.write"); err != nil {
			if !platformhttp.WriteEnvelope(c, err) {
				_ = huma.WriteErr(api, c, 403, "Order write access required")
			}
			return
		}
		upload.Receive(c, next)
	}}
	huma.Register(api, add, func(ctx context.Context, in *attachmentUpload) (*attachmentOutput, error) {
		f := in.RawBody.Data().File
		defer f.Close()
		if f.Size > downloads.MaxAttachmentBytes {
			return nil, huma.Error413RequestEntityTooLarge("Maximum attachment size is 10 MiB.")
		}
		m := downloads.AttachmentChange{Key: in.Key, Line: in.Line, Expected: in.Expected, Action: "upload", Filename: f.Filename}
		if in.ID != "" {
			id, err := uuid.Parse(in.ID)
			if err != nil || id == uuid.Nil {
				return nil, attachmentError(downloads.ErrInvalid)
			}
			m.ID = id
		}
		budget := membudget.Store()
		release, err := budget.Acquire(ctx, budget.RasterCost(80<<20), membudget.Background, 5*time.Second)
		if err != nil {
			return nil, huma.Error429TooManyRequests("Retry the upload shortly.")
		}
		defer release()
		m.Body, err = io.ReadAll(io.LimitReader(f, downloads.MaxAttachmentBytes+1))
		if err != nil || int64(len(m.Body)) != f.Size {
			return nil, attachmentError(downloads.ErrInvalid)
		}
		return h.saveAttachment(ctx, in.Order, m)
	})
	huma.Register(api, op("changeOrderAttachment", "POST", "/{attachment_id}", "Rename, change visibility or withdraw the current revision"), func(ctx context.Context, in *struct {
		Order int64     `path:"order_id" minimum:"1"`
		ID    uuid.UUID `path:"attachment_id" format:"uuid"`
		Body  struct {
			Key      uuid.UUID `json:"key" format:"uuid"`
			Revision int64     `json:"revision" minimum:"1"`
			Action   string    `json:"action" enum:"edit,remove"`
			Name     string    `json:"name,omitempty" maxLength:"180"`
			Visible  bool      `json:"visible"`
		}
	}) (*attachmentOutput, error) {
		b := in.Body
		return h.saveAttachment(ctx, in.Order, downloads.AttachmentChange{ID: in.ID, Key: b.Key, Expected: b.Revision, Action: b.Action, Name: b.Name, Visible: b.Visible})
	})
	huma.Register(api, op("getOrderAttachmentFile", "GET", "/{attachment_id}/{revision}", "Download a specific archived attachment revision"), func(ctx context.Context, in *struct {
		Order    int64     `path:"order_id" minimum:"1"`
		ID       uuid.UUID `path:"attachment_id" format:"uuid"`
		Revision int64     `path:"revision" minimum:"1"`
	}) (*huma.StreamResponse, error) {
		if _, err := h.Authorize(ctx, "orders.read"); err != nil {
			return nil, err
		}
		f, data, err := h.Orders.AttachmentFile(ctx, in.Order, in.ID, in.Revision)
		if err != nil {
			return nil, attachmentError(err)
		}
		return &huma.StreamResponse{Body: func(c huma.Context) {
			c.SetHeader("Cache-Control", "private, no-store")
			c.SetHeader("Content-Type", "application/octet-stream")
			c.SetHeader("X-Content-Type-Options", "nosniff")
			c.SetHeader("Content-Security-Policy", "default-src 'none'; sandbox")
			c.SetHeader("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": f.DownloadName()}))
			defer data.Close()
			c.SetHeader("Content-Length", strconv.Itoa(int(f.Bytes)))
			_, _ = io.CopyN(c.BodyWriter(), data, int64(f.Bytes))
		}}, nil
	})
}
