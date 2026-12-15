package themes

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

var ErrUploadWorkTimeout = errors.New("Theme processing timed out. Retry the operation.")

type uploadSlotKey struct{}

// Preserve the explicit processing deadline across driver and storage errors.
func reportUploadTimeout(ctx context.Context, err *error) {
	if *err != nil && errors.Is(context.Cause(ctx), ErrUploadWorkTimeout) {
		*err = ErrUploadWorkTimeout
	}
}

// AdmitUpload reserves capacity before the ZIP decoder reads the request.
// Nested calls within that request reuse its slot. Both the caller's waiting
// time and the admitted work end before their database tickets expire.
func (s *Service) AdmitUpload(ctx context.Context, store uuid.UUID) (context.Context, func(), error) {
	if owner, ok := ctx.Value(uploadSlotKey{}).(uuid.UUID); ok && owner == store {
		return ctx, func() {}, nil
	}
	q := sqlc.New(s.deps.DB)
	ticket := catalogUUID(uuid.New())
	wait, cancelWait := context.WithTimeoutCause(ctx, 3*time.Second, ErrUploadBusy)
	defer cancelWait()
	n, err := q.AcquireThemeUpload(wait, ticket)
	if err != nil {
		if cause := context.Cause(wait); cause != nil {
			return ctx, nil, cause
		}
		return ctx, nil, err
	}
	if n == 0 {
		return ctx, nil, ErrUploadQuota
	}
	release := func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 500*time.Millisecond)
		defer cancel()
		// A crash or a failed release is recovered by the database expiry.
		_ = q.ReleaseThemeUploadAdmission(cleanup, ticket)
	}
	work, cancel := context.WithTimeoutCause(context.WithValue(ctx, uploadSlotKey{}, store), 100*time.Second, ErrUploadWorkTimeout)
	return work, func() { cancel(); release() }, nil
}
