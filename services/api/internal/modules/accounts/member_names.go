package accounts

import (
	"context"

	"github.com/google/uuid"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

// MemberNames names the given users who belong to the store as owners or team members (suspended included), in
// one query: core screens say who handled something without the paid team roster (withdrawal.md).
func (s *Service) MemberNames(ctx context.Context, store uuid.UUID, ids []uuid.UUID) (map[uuid.UUID]string, error) {
	out := map[uuid.UUID]string{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := sqlc.New(s.deps.DB).StoreMemberNames(ctx, ids)
	for _, r := range rows {
		out[r.ID] = r.Name
	}
	return out, err
}
