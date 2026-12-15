package bootstrap

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/platform/fence"
	platformhttp "tabcommerce.io/platform/http"
)

const standbyHeader = "Merqa-Lease-Standby"

const exitWatchInterval = time.Second

func earlier(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func acquireOrWait(ctx context.Context, boot *pgxpool.Pool, lease *fence.Lease, role string, logger *slog.Logger) error {
	var listener *pgx.Conn
	var servers []*http.Server
	defer func() {
		for _, s := range servers {
			_ = s.Close()
		}
	}()
	for {
		err := lease.Acquire(ctx)
		var held *fence.HeldError
		if !errors.As(err, &held) {
			return err
		}
		if lease.ProveExited(held.Holder) {
			// The previous instance on this machine is gone; its lease need not run out.
			logger.Info("runtime lease holder exited, taking over", "slot", held.Slot, "epoch", held.Epoch)
			continue
		}
		// Return idle acquisition connections while waiting for release.
		boot.Reset()
		if listener == nil {
			listener, err = lease.ListenForRelease(ctx)
			if err != nil {
				return err
			}
			defer listener.Close(context.Background())
			// Check ownership after LISTEN commits, closing the release-before-subscribe race.
			continue
		}
		if len(servers) == 0 {
			logger.Info("waiting for runtime lease", "slot", held.Slot, "epoch", held.Epoch)
			for _, ep := range runtimeEndpoints(role) {
				ln, err := webListener(ep.address, ep.admin)
				if err != nil {
					return err
				}
				s := platformhttp.NewServer(ep.address, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == "/healthz" {
						w.Header().Set(standbyHeader, "1")
					}
					w.WriteHeader(http.StatusServiceUnavailable)
				}))
				servers = append(servers, s)
				go s.Serve(ln)
				defer ln.Close()
			}
		}
		// The holder's exit is watched on the local file system, in slices of
		// the wait. The database is asked again only on release, expiry or exit.
		for expiry := time.Now().Add(max(time.Millisecond, held.RetryAfter)); ; {
			until := expiry
			if lease.Witnessed() {
				until = earlier(expiry, time.Now().Add(exitWatchInterval))
			}
			wait, cancel := context.WithDeadline(ctx, until)
			_, err = listener.WaitForNotification(wait)
			cancel()
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil && !errors.Is(err, context.DeadlineExceeded) {
				return err
			}
			if err == nil || !time.Now().Before(expiry) || lease.ProveExited(held.Holder) {
				break
			}
		}
	}
}
