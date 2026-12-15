package editor

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/editor"
	platformhttp "tabcommerce.io/platform/http"
)

type previewOrderInput struct {
	SessionID uuid.UUID `path:"session_id"`
	Body      struct {
		Confirmed bool      `json:"confirmed"`
		CommandID uuid.UUID `json:"command_id"`
	}
}
type PreviewOrderReceipt struct {
	OrderID int64 `json:"order_id"`
}
type previewOrderOutput struct {
	Body platformhttp.Envelope[PreviewOrderReceipt]
}

func (h *Handler) testOrder(ctx context.Context, in *previewOrderInput) (*previewOrderOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	id, err := h.editor.CreatePreviewTestOrder(ctx, store, in.SessionID, in.Body.CommandID, in.Body.Confirmed)
	switch {
	case errors.Is(err, editor.ErrTestOrderUnconfirmed):
		return nil, platformhttp.NewHumaError(400, "confirmation_required", err.Error())
	case errors.Is(err, editor.ErrTestOrderNotAdmitted):
		return nil, platformhttp.NewHumaError(403, "preview_test_order_unavailable", err.Error())
	case err != nil:
		return nil, platformhttp.NewHumaError(503, "checkout_unconfirmed", "The order was not confirmed. Reuse the original command ID to check it.")
	}
	return &previewOrderOutput{Body: platformhttp.Data(PreviewOrderReceipt{OrderID: id})}, nil
}
