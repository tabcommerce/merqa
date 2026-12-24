package support

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"tabcommerce.io/platform/pgtest"
)

func TestConcurrentSettings(t *testing.T) {
	s := New(pgtest.PristinePool(t), t.TempDir())
	ctx, owner := t.Context(), uuid.New()
	type result struct {
		settings Settings
		err      error
	}
	results := make(chan result, 2)
	write := func(c SettingsCommand) {
		settings, err := s.UpdateSettings(ctx, owner, c)
		results <- result{settings, err}
	}
	open := SettingsCommand{Enabled: true, IdempotencyKey: "open"}
	go write(open)
	go write(open)
	for range 2 {
		got := <-results
		if got.err != nil || got.settings != (Settings{Enabled: true, Version: 1}) {
			t.Fatal(got)
		}
	}
	go write(SettingsCommand{ExpectedVersion: 1, IdempotencyKey: "close-a"})
	go write(SettingsCommand{ExpectedVersion: 1, IdempotencyKey: "close-b"})
	a, b := <-results, <-results
	if a.err != nil {
		a, b = b, a
	}
	if a.err != nil || a.settings != (Settings{Version: 2}) || !errors.Is(b.err, ErrConflict) {
		t.Fatal(a, b)
	}
}
