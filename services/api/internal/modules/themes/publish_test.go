package themes

import (
	"context"
	"errors"
	"github.com/google/uuid"
	"tabcommerce.io/platform/pgtest"
	"testing"
)

func TestThemePublishRevisionCAS(t *testing.T) {
	ctx := context.Background()
	s, db := newService(t)
	store := pgtest.Store(t, db)
	live, err := s.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	draft, err := s.Copy(ctx, store, live.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	review, err := s.PublicationReview(ctx, store, draft.ID, uuid.Nil)
	if err != nil {
		t.Fatal(err)
	}
	request := review.Request(uuid.New(), false)
	if _, _, err = s.Save(ctx, store, draft.ID, []Change{{Path: "snippets/post-preview.liquid", Content: []byte("after preview")}}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.PublishRevision(ctx, store, draft.ID, request); !errors.Is(err, ErrPublicationChanged) {
		t.Fatalf("unreviewed candidate published: %v", err)
	}
	review, err = s.PublicationReview(ctx, store, draft.ID, uuid.Nil)
	if err != nil {
		t.Fatal(err)
	}
	request = review.Request(uuid.New(), false)
	if _, _, err = s.Save(ctx, store, live.ID, []Change{{Path: "snippets/admin-live.liquid", Content: []byte("live change")}}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.PublishRevision(ctx, store, draft.ID, request); !errors.Is(err, ErrPublicationChanged) {
		t.Fatalf("stale main published: %v", err)
	}
	review, err = s.PublicationReview(ctx, store, draft.ID, uuid.Nil)
	if err != nil {
		t.Fatal(err)
	}
	if !review.SourceDrift {
		t.Fatal("copy source drift invisible")
	}
	if _, err = s.PublishRevision(ctx, store, draft.ID, review.Request(uuid.New(), false)); !errors.Is(err, ErrPublicationChanged) {
		t.Fatalf("source drift unacknowledged: %v", err)
	}
	request = review.Request(uuid.New(), true)
	receipt, err := s.PublishRevision(ctx, store, draft.ID, request)
	if err != nil {
		t.Fatal(err)
	}
	again, err := s.PublishRevision(ctx, store, draft.ID, request)
	if err != nil || again.RevisionID != receipt.RevisionID {
		t.Fatalf("receipt replay: %+v %v", again, err)
	}
	request.AcknowledgeSourceDrift = false
	if _, err = s.PublishRevision(ctx, store, draft.ID, request); !errors.Is(err, ErrPublicationChanged) {
		t.Fatalf("operation reused: %v", err)
	}
	status, err := s.PublicationStatus(ctx, store, request.OperationID)
	if err != nil || !status.ObservedCurrent {
		t.Fatalf("status: %+v %v", status, err)
	}
	if err = s.Delete(ctx, store, live.ID); err != nil {
		t.Fatalf("delete previous unpublished theme: %v", err)
	}
	peer, other := peerService(t, s)
	if _, err = peer.PublicationStatus(ctx, other, request.OperationID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign receipt: %v", err)
	}
}

func TestPublishRevisionWithNewScript(t *testing.T) {
	s, db := newService(t)
	s.deps.DevelopmentEnabled = true
	ctx := context.Background()
	store := pgtest.Store(t, db)
	live, err := s.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	view, err := s.CodeContext(ctx, store, live.ID)
	if err != nil {
		t.Fatal(err)
	}
	js := "document.documentElement.dataset.ready = 'yes'"
	saved, err := s.SaveCode(ctx, store, live.ID, CodeSaveRequest{OperationID: uuid.New(), BaseRevisionID: uuid.MustParse(view.Manifest.Revision.ID), Path: "assets/fit.js", Content: &js})
	if err != nil {
		t.Fatal(err)
	}
	draft := uuid.MustParse(saved.TargetThemeID)
	rev := uuid.MustParse(saved.RevisionID)
	review, err := s.PublicationReview(ctx, store, draft, rev)
	if err != nil {
		t.Fatal(err)
	}
	if isolated, err := s.NeedsPreviewSandbox(ctx, store, rev); err != nil || !isolated {
		t.Fatalf("draft script isolation %v, err %v", isolated, err)
	}
	req := review.Request(uuid.New(), false)
	if _, err = s.PublishRevision(ctx, store, draft, req); err != nil {
		t.Fatal(err)
	}
	if isolated, err := s.NeedsPreviewSandbox(ctx, store, rev); err != nil || isolated {
		t.Fatalf("live script isolation %v, err %v", isolated, err)
	}
}
