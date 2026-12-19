package bootstrap

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"net/http"
	"net/netip"
	"os"
	"time"

	"github.com/google/uuid"

	domain "tabcommerce.io/domain/commerce/replenishment"
	"tabcommerce.io/jobs/internal/modules/notifications"
	"tabcommerce.io/jobs/internal/modules/replenishment"
	"tabcommerce.io/jobs/internal/modules/schedule"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/jobs/internal/svc"
	"tabcommerce.io/platform/email"
)

func purchaseJob(sc *svc.ServiceContext, name string, run func(context.Context) error) schedule.Job {
	return schedule.Job{Name: name, Every: 5 * time.Second, Timeout: time.Minute, Run: func(ctx context.Context) {
		if err := run(ctx); err != nil {
			sc.Logger.Error("purchase sweep incomplete", "job", name)
		}
	}}
}

func purchaseWorker(sc *svc.ServiceContext, store uuid.UUID, renewal domain.Renewal) (*replenishment.Worker, error) {
	w := &replenishment.Worker{DB: sc.DB, Renewal: renewal}
	if raw := os.Getenv("JOBS_PAYMENTS_SIGNING_SEED"); raw != "" {
		seed, err := base64.StdEncoding.Strict().DecodeString(raw)
		if err != nil || len(seed) != ed25519.SeedSize {
			return nil, errors.New("invalid renewal signing seed")
		}
		w.Key = ed25519.NewKeyFromSeed(seed)
	}
	sender := &email.Client{HTTP: sc.HTTP}
	w.Send = func(ctx context.Context, n replenishment.Notice) (string, error) {
		cfg, err := notifications.Provider(ctx, sqlc.New(sc.DB), sc.SealingKey, store)
		if err != nil || !cfg.Configured() {
			if email.Managed() {
				return "", email.ErrTemporary
			}
			return "", errors.New("purchase mail unavailable")
		}
		msg, err := n.Message(cfg.From)
		if err != nil {
			return "", err
		}
		r, err := sender.Send(ctx, cfg, msg)
		if email.Managed() {
			if errors.Is(err, email.ErrTemporary) {
				return "", email.ErrTemporary
			}
			if r.Status == "unknown" {
				return "", email.ErrUncertain
			}
		}
		if err != nil || r.Status != "accepted" {
			return "", errors.New("purchase mail unaccepted")
		}
		return r.ID, nil
	}
	addr := os.Getenv("JOBS_PAYMENTS_ADDRESS")
	if addr == "" {
		addr = "127.0.0.1:8094"
	}
	a, err := netip.ParseAddrPort(addr)
	if err != nil || !a.Addr().IsLoopback() || a.Port() == 0 {
		return nil, errors.New("invalid payments wake address")
	}
	client := &http.Client{Transport: &http.Transport{}, Timeout: 2 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	w.Wake = func(ctx context.Context) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+a.String()+"/internal/admin/wake", nil)
		if err == nil {
			resp, err := client.Do(req)
			if err == nil {
				_ = resp.Body.Close()
			}
		}
	}
	return w, nil
}
