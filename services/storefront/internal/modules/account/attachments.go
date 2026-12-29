package account

import (
	"context"
	"errors"
	"io"
	"strconv"
	"time"

	"github.com/google/uuid"

	"tabcommerce.io/domain/downloads"
	"tabcommerce.io/storefront/internal/modules/orders"
	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
)

type AttachmentAccess struct {
	Order string `json:"order,omitempty" maxLength:"19"`
	Key   string `json:"key,omitempty" maxLength:"64"`
	Email string `json:"email,omitempty" maxLength:"254"`
}

type AttachmentFile struct {
	AttachmentAccess
	ID       uuid.UUID `json:"id" format:"uuid"`
	Revision int64     `json:"revision" minimum:"1"`
}

// An account order ID alone never grants receipt access. The email fallback
// and the fresh guest window both require the unguessable receipt key.
func (c call) fileOrder(ctx context.Context, v Visit, in AttachmentAccess) (int64, error) {
	b := c.native
	var id int64
	if in.Key == "" {
		var err error
		id, err = strconv.ParseInt(in.Order, 10, 64)
		if err != nil || id <= 0 || v.Session == "" {
			return 0, ErrNoOrder
		}
	} else if in.Order != "" {
		return 0, ErrNoOrder
	}
	o, err := orders.Read(ctx, sqlc.New(b.DB), c.store, id, in.Key)
	if errors.Is(err, orders.ErrNotFound) {
		return 0, ErrNoOrder
	}
	if err != nil {
		return 0, err
	}
	if v.Session != "" {
		who, e := b.Resolve(ctx, b.scope, v.Session)
		if e != nil && !errors.Is(e, ErrSignedOut) {
			return 0, e
		}
		if e == nil && who.ID > 0 && who.ID == o.CustomerID {
			return o.ID, nil
		}
	}
	if in.Key != "" && ((o.CustomerID == 0 || o.GuestCheckout) && b.now().Sub(o.CreatedAt) < 24*time.Hour || emailKey(in.Email) != "" && emailKey(in.Email) == emailKey(o.Email())) {
		return o.ID, nil
	}
	return 0, ErrNoOrder
}

func (s *Service) Attachments(ctx context.Context, v Visit, in AttachmentAccess) ([]downloads.Attachment, error) {
	c, err := s.resolve(ctx, v)
	if err != nil {
		return nil, err
	}
	id, err := c.fileOrder(ctx, v, in)
	if err != nil {
		return nil, err
	}
	return downloads.Attachments(ctx, c.native.DB, id, true)
}

func (s *Service) Attachment(ctx context.Context, v Visit, in AttachmentFile) (downloads.Attachment, io.ReadCloser, error) {
	c, err := s.resolve(ctx, v)
	if err != nil {
		return downloads.Attachment{}, nil, err
	}
	id, err := c.fileOrder(ctx, v, in.AttachmentAccess)
	if err != nil {
		return downloads.Attachment{}, nil, err
	}
	return downloads.ReadAttachment(ctx, c.native.DB, id, in.ID, in.Revision, true)
}
