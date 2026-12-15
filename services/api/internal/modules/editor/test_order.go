package editor

import (
	"context"
	"errors"

	"github.com/google/uuid"
)

var ErrTestOrderNotAdmitted = errors.New("a preview cannot place a test order")
var ErrTestOrderUnconfirmed = errors.New("real preview order requires confirmation and a command UUID")

// CreatePreviewTestOrder used to place a marked, unpaid order on the connected shop. A store's orders are now
// its own rows, written only by checkout and the order workspace, so a preview places none: a confirmed
// request is refused, and no session advertises the capability (PreviewSession.CanCreateTestOrder).
func (s *Service) CreatePreviewTestOrder(_ context.Context, _, _, command uuid.UUID, confirmed bool) (int64, error) {
	if !confirmed || command == uuid.Nil {
		return 0, ErrTestOrderUnconfirmed
	}
	return 0, ErrTestOrderNotAdmitted
}
