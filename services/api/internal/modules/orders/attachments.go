package orders

import (
	"context"
	"io"

	"github.com/google/uuid"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/domain/downloads"
)

func (s *Service) Attachments(ctx context.Context, id int64) ([]downloads.Attachment, error) {
	return downloads.Attachments(ctx, s.deps.DB, id, false)
}
func (s *Service) SaveAttachment(ctx context.Context, actor audit.Actor, id int64, in downloads.AttachmentChange) (downloads.Attachment, error) {
	who := actor.UserID.String()
	if actor.SupportName != "" {
		who = "support:" + actor.SupportName
	}
	if actor.IntegrationID != uuid.Nil {
		who = "integration:" + actor.IntegrationID.String()
	}
	file, err := downloads.SaveAttachment(ctx, s.deps.DB, id, who, in)
	s.audit(ctx, actor, audit.Write{Action: "order.attachment_" + in.Action, ResourceType: "order", ResourceID: ref(id), Request: map[string]any{"attachment": file.ID, "revision": file.Revision, "visible": file.Visible}}, err)
	return file, err
}
func (s *Service) AttachmentFile(ctx context.Context, id int64, file uuid.UUID, rev int64) (downloads.Attachment, io.ReadCloser, error) {
	return downloads.ReadAttachment(ctx, s.deps.DB, id, file, rev, false)
}
