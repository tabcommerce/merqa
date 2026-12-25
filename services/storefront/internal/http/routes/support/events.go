package support

import (
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"
	model "tabcommerce.io/domain/support"
)

// One bounded, content-free SSE hint. Reconnect with the last sequence
// actually read, so a failed read or network interruption cannot lose a reply.
func events(s *model.Service) func(http.ResponseWriter, *http.Request, *http.Cookie) {
	return func(w http.ResponseWriter, r *http.Request, c *http.Cookie) {
		ctx := r.Context()
		var after int64
		if v := r.URL.Query().Get("after"); v != "" {
			n, err := strconv.ParseInt(v, 10, 64)
			if err != nil || n < 0 {
				fail(w, model.ErrInvalid)
				return
			}
			after = n
		}
		th, err := s.Visit(ctx, c.Value, after)
		if err != nil {
			fail(w, err)
			return
		}
		if th.Conversation.ID == uuid.Nil {
			w.WriteHeader(204)
			return
		}
		signal, stop, err := s.Watch(ctx, th.Conversation.ID)
		if err != nil {
			fail(w, err)
			return
		}
		defer stop()
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("X-Accel-Buffering", "no")
		_, _ = w.Write([]byte("retry: 1500\n\n"))
		_ = http.NewResponseController(w).Flush()
		timer := time.NewTimer(15 * time.Second)
		defer timer.Stop()
		for {
			// Subscribe before rechecking to close the read/listen race.
			if enabled, err := s.Enabled(ctx); err != nil || !enabled {
				return
			}
			page, err := s.Visit(ctx, c.Value, after)
			if err != nil || page.Conversation.ID != th.Conversation.ID {
				return
			}
			if len(page.Messages) > 0 {
				_, _ = w.Write([]byte("event: changed\ndata: {}\n\n"))
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				return
			case _, ok := <-signal:
				if !ok {
					return
				}
			}
		}
	}
}

// Only the public access flag crosses this stream. Never resolve a customer,
// issue a visitor secret, or open a conversation for a storefront page view.
func availability(w http.ResponseWriter, r *http.Request, s *model.Service) {
	ctx := r.Context()
	snapshot, stop, err := s.WatchAvailability(ctx)
	if err != nil {
		fail(w, err)
		return
	}
	defer stop()
	enabled, changed, err := snapshot()
	if err != nil {
		fail(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	w.Header().Set("Cache-Control", "private, no-store, no-transform")
	ctrl := http.NewResponseController(w)
	write := func(frame string) bool {
		_, err := w.Write([]byte(frame))
		return err == nil && ctrl.Flush() == nil
	}
	event := func(on bool) string {
		return "event: availability\ndata: {\"enabled\":" + strconv.FormatBool(on) + "}\n\n"
	}
	if !write(event(enabled)) {
		return
	}
	// End before the server's 30s write deadline, including the initial read.
	end := time.NewTimer(24 * time.Second)
	defer end.Stop()
	heartbeat := time.NewTicker(10 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-end.C:
			return
		case <-heartbeat.C:
			if !write(": keepalive\n\n") {
				return
			}
		case <-changed:
			previous := enabled
			enabled, changed, err = snapshot()
			if err != nil || previous != enabled && !write(event(enabled)) {
				return
			}
		}
	}
}
