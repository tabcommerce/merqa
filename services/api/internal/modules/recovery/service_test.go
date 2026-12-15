package recovery

import (
	"context"
	"errors"
	"regexp"
	"testing"

	"github.com/google/uuid"
	"tabcommerce.io/api/internal/modules/audit"
)

// auditAction is the audit_events action rule (db/migrations, audit_events_action_check): a write whose
// action breaks it is never recorded.
var auditAction = regexp.MustCompile(`^[a-z_]+\.[a-z_]+$`)

func TestRecoveryWritesRecordStorableAuditActions(t *testing.T) {
	var actions []string
	unreachable := errors.New("store unreachable")
	svc := New(Deps{
		StorefrontURL: func(context.Context, uuid.UUID) (string, error) { return "", unreachable },
		Record:        func(_ context.Context, _ audit.Actor, w audit.Write, _ error) { actions = append(actions, w.Action) },
	})
	actor := audit.Actor{StoreID: uuid.New()}
	in := Mutation{ID: 15, ExpectedVersion: "v1"}
	_, _ = svc.Issue(context.Background(), actor, in)
	for _, action := range []string{"revoke-link", "dismiss"} {
		_, _ = svc.Change(context.Background(), actor, action, in)
	}
	want := []string{"checkout_recovery.issue_link", "checkout_recovery.revoke_link", "checkout_recovery.dismiss"}
	if len(actions) != len(want) {
		t.Fatalf("recorded %v, want %v", actions, want)
	}
	for i, action := range actions {
		if action != want[i] || !auditAction.MatchString(action) {
			t.Errorf("audit action %q, want %q (storable under audit_events_action_check)", action, want[i])
		}
	}
}
