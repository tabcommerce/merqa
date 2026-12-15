package stores

import (
	"context"
	"testing"

	"github.com/google/uuid"
)

func TestListIncludesMemberStores(t *testing.T) {
	f := newFixture(t)
	first, second := uuid.New(), uuid.New()
	f.svc.deps.MemberStores = func(context.Context, uuid.UUID) ([]Summary, error) { return []Summary{{ID: first}, {ID: second}}, nil }
	list, err := f.svc.List(t.Context(), f.user)
	if err != nil || len(list) != 2 || list[0].ID != first || list[1].ID != second {
		t.Fatalf("member stores: %+v %v", list, err)
	}
}
