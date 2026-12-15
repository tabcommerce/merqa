package bootstrap

import (
	"context"
	"log/slog"
	"net/http"
	"time"
)

// Buffer the handler response until its result is known. A pgx cancellation can
// close the connection after PostgreSQL has committed locally, before the
// synchronous replica acknowledges COMMIT.
func writeDeadline(next http.Handler, budget time.Duration) http.Handler {
	const uploadBudget = 3 * time.Minute
	upload := http.TimeoutHandler(next, uploadBudget, "upload deadline exceeded")
	bounded := http.TimeoutHandler(next, budget, "write deadline exceeded")
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		default:
			next.ServeHTTP(w, r)
			return
		}
		duration, handler := budget, bounded
		if r.Method == http.MethodPost {
			switch r.URL.Path {
			case "/api/v1/files", "/api/v1/media", "/api/v1/developer/media":
				// Multipart body transfer is part of the handler deadline.
				duration, handler = uploadBudget, upload
				controller := http.NewResponseController(w)
				_ = controller.SetReadDeadline(time.Now().Add(uploadBudget - 30*time.Second))
				_ = controller.SetWriteDeadline(time.Now().Add(uploadBudget + time.Second))
			}
		}
		ctx, cancel := context.WithTimeout(r.Context(), duration)
		defer cancel()
		out := &deadlineResponse{ResponseWriter: w, ctx: ctx}
		handler.ServeHTTP(out, r.WithContext(ctx))
	})
}

type deadlineResponse struct {
	http.ResponseWriter
	ctx     context.Context
	expired bool
}

func (w *deadlineResponse) WriteHeader(code int) {
	if w.ctx.Err() == context.DeadlineExceeded {
		w.expired = true
		// Discard any late handler response headers, including Content-Length.
		clear(w.Header())
		w.Header().Set("Retry-After", "1")
		w.Header().Set("Cache-Control", "no-store")
		http.Error(w.ResponseWriter, "Write result unknown. Reuse the original key for an idempotent retry. Otherwise verify the result before resubmitting.", http.StatusServiceUnavailable)
		slog.WarnContext(w.ctx, "write deadline exceeded: commit outcome unknown")
		return
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *deadlineResponse) Write(p []byte) (int, error) {
	if w.expired {
		return len(p), nil
	}
	return w.ResponseWriter.Write(p)
}
