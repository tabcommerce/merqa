package themes

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"tabcommerce.io/platform/pgtest"
)

func TestDeleteUnpublishedThemeAndCancelExactSchedule(t *testing.T) {
	ctx := context.Background()
	s, db := newService(t)
	store := pgtest.Store(t, db)
	peer, other := peerService(t, s)
	old, err := s.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	current, err := s.Copy(ctx, store, old.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := publishReviewed(t, s, ctx, store, current.ID, &old.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(ctx, store, current.ID); !errors.Is(err, ErrDeleteMain) {
		t.Fatalf("live deletion: %v", err)
	}
	publish, err := s.PublicationReview(ctx, store, old.ID, uuid.Nil)
	if err != nil {
		t.Fatal(err)
	}
	req := ScheduleRequest{PublishRequest: publish.Request(uuid.New(), true), RunAt: time.Now().UTC().Add(time.Hour).Truncate(time.Second)}
	if _, err := s.SchedulePublication(ctx, store, old.ID, req); err != nil {
		t.Fatal(err)
	}
	review, err := s.DeletionReview(ctx, store, old.ID)
	if err != nil || review.ScheduleID != req.OperationID || review.CurrentMainID != current.ID {
		t.Fatalf("deletion preview: %+v, %v", review, err)
	}
	for _, check := range []struct {
		store, schedule uuid.UUID
		version         int64
		want            error
	}{
		{store, uuid.New(), review.Version, ErrPublicationChanged},
		{store, review.ScheduleID, review.Version + 1, ErrPublicationChanged},
		{other, review.ScheduleID, review.Version, ErrNotFound},
	} {
		if err := map[uuid.UUID]*Service{other: peer, store: s}[check.store].DeleteReviewed(ctx, check.store, old.ID, check.version, check.schedule); !errors.Is(err, check.want) {
			t.Fatalf("stale or foreign delete: %v, want %v", err, check.want)
		}
	}
	if err := s.DeleteReviewed(ctx, store, old.ID, review.Version, review.ScheduleID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Get(ctx, store, old.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted theme: %v", err)
	}
	schedule, err := s.ScheduleStatus(ctx, store, req.OperationID)
	if err != nil || schedule.State != "cancelled" {
		t.Fatalf("deleted schedule: %+v, %v", schedule, err)
	}
	if _, _, err := s.Get(ctx, store, current.ID); err != nil {
		t.Fatalf("current theme disappeared: %v", err)
	}
}
