package orders

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/content/command"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/downloads"
	"tabcommerce.io/platform/eventbus"
)

type DownloadAction struct {
	Key      string `json:"key" format:"uuid"`
	Grant    string `json:"grant" format:"uuid"`
	Revision int64  `json:"revision" minimum:"1"`
	Action   string `json:"action" enum:"reset,revoke,extend,resend"`
}

func (s *Service) Downloads(ctx context.Context, id int64, before string) (downloads.DigitalReport, error) {
	var cursor uuid.UUID
	if before != "" {
		var err error
		if cursor, err = uuid.Parse(before); err != nil || cursor == uuid.Nil {
			return downloads.DigitalReport{}, refuse(400, "invalid_cursor", "Invalid history cursor.")
		}
	}
	return downloads.Inspect(ctx, s.deps.DB, id, cursor)
}

func (s *Service) ChangeDownload(ctx context.Context, a audit.Actor, id int64, in DownloadAction) error {
	receipt := command.Receipt{Store: a.StoreID, Operation: "order.download." + ref(id), Key: in.Key}
	err := pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		var done bool
		if replay, e := receipt.Claim(ctx, q, in, &done); replay || e != nil {
			return e
		}
		grant, e := uuid.Parse(in.Grant)
		if e != nil {
			return downloads.ErrInvalid
		}
		if in.Action == "resend" {
			if err := downloads.CanResend(ctx, tx, id, grant); err != nil {
				return err
			}
			event := uuid.New()
			body, err := json.Marshal(map[string]any{"version": 1, "id": event, "store_id": a.StoreID, "time": s.now(), "type": "email.requested", "origin": "platform", "resource": map[string]string{"kind": "order", "id": ref(id)}, "changes": map[string]string{"template": "customer_processing_order"}})
			if err != nil {
				return err
			}
			if err := eventbus.PublishMessagesTx(ctx, tx, eventbus.Topic, s.deps.Logger, eventbus.Entry{ID: event.String(), Body: body}); err != nil {
				return err
			}
		} else if err := downloads.Change(ctx, tx, id, grant, in.Revision, in.Action); err != nil {
			return err
		}
		return receipt.Finish(ctx, q, id, in.Revision, true)
	})
	s.audit(ctx, a, audit.Write{Action: "order.download_" + in.Action, ResourceType: "order", ResourceID: ref(id), Request: map[string]any{"grant": in.Grant}}, err)
	if errors.Is(err, downloads.ErrDenied) {
		return refuse(409, "grant_changed", "Refresh the order and check download access.")
	}
	return err
}
