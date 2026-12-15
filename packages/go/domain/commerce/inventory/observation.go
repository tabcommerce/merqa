package inventory

import (
	"context"

	"github.com/google/uuid"
)

// SessionObserver is a private pilot capability. The trusted driver binds the
// store, Woo origin and session at creation; there is no order exclusion.
type SessionObserver func(ctx context.Context, store uuid.UUID, source [32]byte, session uuid.UUID, owner, generation int64) (Observation, error)

// Observation carries the signed native quantity and reservation total from a
// single sample. The internal observer fences the source and owner version and
// latches a shortage before handing this to a shadow reader. No shopper input.
type Observation struct {
	Store, Version     uuid.UUID       `json:"-"`
	Source             [32]byte        `json:"-"`
	Generation, Owner  int64           `json:"-"`
	Quantity, Reserved *int64          `json:"-"`
	Held               map[int64]int64 `json:"-"` // attribution of native holds, never independent reservations
}
