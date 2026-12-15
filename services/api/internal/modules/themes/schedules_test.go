package themes

import (
	"context"
	"errors"
	"github.com/google/uuid"
	"tabcommerce.io/platform/pgtest"
	"testing"
	"time"
)

func TestThemeScheduleReviewReplayAndCancel(t *testing.T) {
	ctx := context.Background()
	s, db := newService(t)
	store := pgtest.Store(t, db)
	live, e := s.InstallStarter(ctx, store, "")
	if e != nil {
		t.Fatal(e)
	}
	draft, e := s.Copy(ctx, store, live.ID, "")
	if e != nil {
		t.Fatal(e)
	}
	review, e := s.PublicationReview(ctx, store, draft.ID, uuid.Nil)
	if e != nil {
		t.Fatal(e)
	}
	req := ScheduleRequest{PublishRequest: review.Request(uuid.New(), false), RunAt: time.Now().UTC().Add(time.Hour).Truncate(time.Second)}
	made, e := s.SchedulePublication(ctx, store, draft.ID, req)
	if e != nil {
		t.Fatal(e)
	}
	if made.State != "pending" || made.RevisionID != req.RevisionID.String() {
		t.Fatalf("wrong schedule %+v", made)
	}
	replay, e := s.SchedulePublication(ctx, store, draft.ID, req)
	if e != nil || replay.OperationID != made.OperationID {
		t.Fatalf("replay %+v %v", replay, e)
	}
	otherIntent := req
	otherIntent.OperationID = uuid.New()
	if _, e = s.SchedulePublication(ctx, store, draft.ID, otherIntent); !errors.Is(e, ErrSchedulePending) {
		t.Fatalf("second pending intent accepted: %v", e)
	}
	list, e := s.ScheduleList(ctx, store)
	if e != nil || len(list) != 1 || list[0].OperationID != made.OperationID {
		t.Fatalf("schedule list %+v %v", list, e)
	}
	changed := req
	changed.RunAt = changed.RunAt.Add(time.Hour)
	if _, e = s.SchedulePublication(ctx, store, draft.ID, changed); !errors.Is(e, ErrPublicationChanged) {
		t.Fatalf("changed replay %v", e)
	}
	if e = s.Delete(ctx, store, draft.ID); !errors.Is(e, ErrPublicationPinned) {
		t.Fatalf("scheduled theme deleted: %v", e)
	}
	peer, other := peerService(t, s)
	if _, e = peer.ScheduleStatus(ctx, other, req.OperationID); !errors.Is(e, ErrNotFound) {
		t.Fatalf("foreign schedule: %v", e)
	}
	cancelled, e := s.CancelSchedule(ctx, store, req.OperationID)
	if e != nil || cancelled.State != "cancelled" {
		t.Fatalf("cancel %+v %v", cancelled, e)
	}
	replay, e = s.SchedulePublication(ctx, store, draft.ID, req)
	if e != nil || replay.State != "cancelled" {
		t.Fatalf("cancel replay %+v %v", replay, e)
	}
	req.OperationID = uuid.New()
	req.RunAt = time.Now().Add(-time.Minute)
	if _, e = s.SchedulePublication(ctx, store, draft.ID, req); e == nil {
		t.Fatal("past schedule accepted")
	}
	req.RunAt = time.Now().Add(91 * 24 * time.Hour)
	if _, e = s.SchedulePublication(ctx, store, draft.ID, req); !errors.Is(e, ErrScheduleTime) {
		t.Fatalf("unbounded schedule accepted %v", e)
	}
	req.RunAt = time.Now().Add(time.Hour)
	if _, _, e = s.Save(ctx, store, live.ID, []Change{{Path: "snippets/schedule-newer.liquid", Content: []byte("newer")}}); e != nil {
		t.Fatal(e)
	}
	if _, e = s.SchedulePublication(ctx, store, draft.ID, req); !errors.Is(e, ErrPublicationChanged) {
		t.Fatalf("stale review accepted %v", e)
	}
}
