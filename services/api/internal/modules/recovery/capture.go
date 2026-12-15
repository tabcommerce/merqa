package recovery

import (
	"context"
	"encoding/json"
	"errors"
	"net/mail"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

// Independent of the v1 Service. No bootstrap, route or event consumer may
// supply speculative mutations or request-controlled scopes to this lifecycle.
type lifecycle struct {
	db  *pgxpool.Pool
	now func() time.Time
}

const retention = 30 * 24 * time.Hour

var (
	errInvalidCapture = errors.New("invalid recovery capture")
	errInFlight       = errors.New("reconcile restoration before updating recovery")
)

type cartLine struct {
	ProductID   int64 `json:"product_id"`
	VariationID int64 `json:"variation_id,omitempty"`
	Quantity    int   `json:"quantity"`
}

// A committed mutation's revision and timestamp come from the cart authority,
// never from the browser or the time an out-of-order notification arrived.
type cartMutation struct {
	Committed     bool
	Store, Source uuid.UUID
	SessionHash   [32]byte
	Revision      int64
	At            time.Time
	Email         string
	Lines         []cartLine
}

func (l lifecycle) capture(ctx context.Context, m cartMutation) error {
	if !m.Committed {
		return nil
	}
	now := l.now()
	if m.Store == uuid.Nil || m.Source == uuid.Nil || m.SessionHash == [32]byte{} || m.Revision < 1 || m.At.IsZero() || m.At.After(now) {
		return errInvalidCapture
	}
	// May already have purged the replay fence.
	if !m.At.After(now.Add(-retention)) {
		return nil
	}
	email := strings.ToLower(strings.TrimSpace(m.Email))
	addr, err := mail.ParseAddress(email)
	eligible := len(m.Lines) != 0 && len(email) <= 254 && err == nil && addr.Address == email
	for _, line := range m.Lines {
		if line.ProductID <= 0 || line.VariationID < 0 || line.Quantity <= 0 {
			return errInvalidCapture
		}
	}
	lines, err := json.Marshal(m.Lines)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, l.db, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		advanced, err := q.AdvanceRecoverySession(ctx, sqlc.AdvanceRecoverySessionParams{SourceID: m.Source, SessionHash: m.SessionHash[:], Revision: m.Revision, MutatedAt: m.At})
		if err != nil || advanced == 0 {
			return err
		}
		open, err := q.LockOpenRecovery(ctx, sqlc.LockOpenRecoveryParams{SourceID: m.Source, SessionHash: m.SessionHash[:]})
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if err == nil {
			switch {
			case !now.Before(open.ExpiresAt):
				err = q.CloseRecoveryCapture(ctx, sqlc.CloseRecoveryCaptureParams{SourceID: m.Source, ID: open.ID, State: "expired"})
				if err != nil {
					return err
				}
			case open.State == "restoring" || open.State == "interrupted":
				return errInFlight // Roll back the watermark so this mutation can be retried.
			case !eligible:
				return q.CloseRecoveryCapture(ctx, sqlc.CloseRecoveryCaptureParams{SourceID: m.Source, ID: open.ID, State: "dismissed"})
			default:
				return q.RefreshRecoveryGeneration(ctx, sqlc.RefreshRecoveryGenerationParams{SourceID: m.Source, ID: open.ID, Email: email, Lines: lines, MutatedAt: m.At})
			}
		}
		if !eligible {
			return nil
		}
		return q.InsertRecoveryGeneration(ctx, sqlc.InsertRecoveryGenerationParams{SourceID: m.Source, SessionHash: m.SessionHash[:], Email: email, Lines: lines, MutatedAt: m.At, ExpiresAt: m.At.Add(retention)})
	})
}
