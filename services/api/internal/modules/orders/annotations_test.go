package orders

import (
	"slices"
	"testing"
)

func TestArchiveAndBulkRestore(t *testing.T) {
	s := newShop(t)
	ctx := t.Context()
	id := s.place(ManualLine{ProductID: s.ebook, Quantity: 1})
	a, err := s.svc.Annotations(ctx, s.actor.StoreID, id)
	if err != nil {
		t.Fatal(err)
	}
	in := AnnotationInput{ExpectedVersion: a.Version, Archived: true, Tags: []string{" Test ", "Test"}}
	saved, err := s.svc.AnnotateOrder(ctx, s.actor, id, in)
	if err != nil || !saved.Archived || saved.Version == a.Version {
		t.Fatalf("archive: %+v %v", saved, err)
	}
	if replay, err := s.svc.AnnotateOrder(ctx, s.actor, id, in); err != nil || replay.Version != saved.Version {
		t.Fatalf("replay: %+v %v", replay, err)
	}
	in.Archived = false
	_, err = s.svc.AnnotateOrder(ctx, s.actor, id, in)
	refused(t, err, 409, "edit_conflict")
	check := func(filter string, count int, tags ...string) {
		t.Helper()
		got, err := s.svc.Workspace(ctx, s.actor.StoreID, WorkspaceQuery{Page: 1, PerPage: 10, Archived: filter, Tag: "Test"})
		if err != nil || got.Total != count || len(got.Items) != count || count > 0 && (got.Items[0].Archived != (filter == "archived") || !slices.Equal(got.Items[0].Tags, tags)) {
			t.Fatalf("%s: %+v %v", filter, got, err)
		}
	}
	check("open", 0)
	check("archived", 1, "Test")
	restore := false
	out, err := s.svc.BulkAnnotate(ctx, s.actor, BulkAnnotationInput{Orders: []BulkAnnotationSelection{{id, saved.Version}, {id + 100, a.Version}}, Add: []string{"Other"}, Archived: &restore})
	if err != nil || len(out.Items) != 2 || out.Items[0].Status != "applied" || out.Items[1].Status != "not_found" {
		t.Fatalf("restore: %+v %v", out, err)
	}
	check("open", 1, "Test", "Other")
	check("archived", 0)
}
