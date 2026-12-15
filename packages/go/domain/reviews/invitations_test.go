package reviews

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"testing"
	"time"
)

func TestInvitationOperationsStable(t *testing.T) {
	store, binding := "8a1f3a3e-1111-4c2b-9b55-000000000001", "binding-1"
	// The invite identity is the one Jobs has always used, so an order invited before this release
	// is never invited again by a manual send.
	sum := sha256.Sum256([]byte(store + "\n" + binding + "\nreview-invite-v1"))
	if got := InviteOperation(store, binding); got != hex.EncodeToString(sum[:]) {
		t.Fatalf("invite operation changed: %s", got)
	}
	seen := map[string]bool{}
	for _, id := range []string{InviteOperation(store, binding), ResendOperation(store, binding, 1), ResendOperation(store, binding, 2), ReminderOperation(store, binding), InviteOperation(store, "binding-2"), InviteOperation("other-store", binding)} {
		if len(id) != 64 || seen[id] {
			t.Fatalf("operation %q is not a distinct 64-character ID", id)
		}
		seen[id] = true
	}
	if ops := Operations(store, binding); len(ops) != 4 || ops[0] != InviteOperation(store, binding) || ops[3] != ReminderOperation(store, binding) {
		t.Fatalf("operations %v", ops)
	}
}

func TestNextSendRules(t *testing.T) {
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	at := func(state string, ago time.Duration) Delivery { return Delivery{State: state, At: now.Add(-ago)} }
	cases := []struct {
		name string
		h    History
		kind string
		n    int
		err  error
	}{
		{"never invited", History{}, KindInvite, 0, nil},
		{"invite still retrying continues it", History{Invite: at("retry", time.Hour)}, KindInvite, 0, nil},
		{"invited a day ago resends", History{Invite: at("accepted", 25*time.Hour)}, KindResend, 1, nil},
		{"invited an hour ago is too soon", History{Invite: at("accepted", time.Hour)}, "", 0, ErrTooSoon},
		{"failed invite can be resent at once", History{Invite: at("failed", time.Minute)}, KindResend, 1, nil},
		{"second resend", History{Invite: at("accepted", 72*time.Hour), Resends: []Delivery{at("accepted", 30*time.Hour)}}, KindResend, 2, nil},
		{"reminder counts as the last send", History{Invite: at("accepted", 72*time.Hour), Reminder: at("accepted", time.Hour)}, "", 0, ErrTooSoon},
		{"third resend refused", History{Invite: at("accepted", 96*time.Hour), Resends: []Delivery{at("accepted", 72*time.Hour), at("accepted", 48*time.Hour)}}, "", 0, ErrLimit},
		{"unsubscribed refused", History{Invite: at("suppressed", 96*time.Hour)}, "", 0, ErrUnsubscribed},
	}
	for _, c := range cases {
		kind, n, err := NextSend(c.h, now)
		if kind != c.kind || n != c.n || !errors.Is(err, c.err) {
			t.Errorf("%s: got %q %d %v, want %q %d %v", c.name, kind, n, err, c.kind, c.n, c.err)
		}
	}
	var soon *TooSoonError
	if _, _, err := NextSend(History{Invite: at("accepted", time.Hour)}, now); !errors.As(err, &soon) || !soon.RetryAt.Equal(now.Add(23*time.Hour)) {
		t.Errorf("retry time: %v", err)
	}
}

func TestReminderDue(t *testing.T) {
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	invited := History{Invite: Delivery{State: "accepted", At: now.Add(-4 * 24 * time.Hour)}}
	cases := []struct {
		name string
		h    History
		days int32
		want bool
	}{
		{"due after the delay", invited, 3, true},
		{"not yet", invited, 5, false},
		{"reminders off", invited, 0, false},
		{"never invited", History{}, 3, false},
		{"invite failed", History{Invite: Delivery{State: "failed", At: now.Add(-10 * 24 * time.Hour)}}, 3, false},
		{"already reminded", History{Invite: invited.Invite, Reminder: Delivery{State: "accepted", At: now}}, 3, false},
		{"a reminder still retrying continues", History{Invite: invited.Invite, Reminder: Delivery{State: "retry", At: now}}, 3, true},
		{"a manual resend replaces the reminder", History{Invite: invited.Invite, Resends: []Delivery{{State: "accepted", At: now.Add(-time.Hour)}}}, 3, false},
		{"unsubscribed", History{Invite: Delivery{State: "suppressed", At: now.Add(-10 * 24 * time.Hour)}}, 3, false},
	}
	for _, c := range cases {
		if got := ReminderDue(c.h, c.days, now); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
	if s := (History{}).Status(); s != "not_sent" {
		t.Errorf("status %q", s)
	}
	if s := invited.Status(); s != "sent" {
		t.Errorf("status %q", s)
	}
	if s := (History{Invite: invited.Invite, Resends: []Delivery{{State: "suppressed", At: now}}}).Status(); s != "unsubscribed" {
		t.Errorf("status %q", s)
	}
}
