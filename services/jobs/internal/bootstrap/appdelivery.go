package bootstrap

import (
	"context"
	"net/http"
	"time"

	"tabcommerce.io/domain/platformevents"
	"tabcommerce.io/jobs/internal/modules/appdelivery"
	"tabcommerce.io/jobs/internal/modules/schedule"
	"tabcommerce.io/jobs/internal/svc"
	"tabcommerce.io/platform/publichttp"
)

// appDelivery is the apps consumer and custom applications' delivery (application-events.md); nil
// without the sealing key (the process always has it). Installed apps join its fan-out.
func appDelivery(sc *svc.ServiceContext) *appdelivery.Service {
	if sc.SealingKey == nil {
		return nil
	}
	// The apps consumer is a registered group: intake keeps events for it and cleanup waits for it.
	platformevents.Register(platformevents.Apps)
	development := sc.Config.Environment == "development"
	// Public HTTPS endpoints only, without following redirects; development also allows loopback HTTP.
	client := publichttp.NewProbe(publichttp.ProbeOptions{})
	if development {
		client.Transport = devWebhookTransport{client.Transport}
	}
	return &appdelivery.Service{DB: sc.DB, Sealing: sc.SealingKey, HTTP: client, AllowLoopback: development, Now: sc.Now, Logger: sc.Logger,
		Concurrency: max(1, sc.Config.StoreConcurrency/2)}
}

// applicationEventsJob sends custom applications' deliveries in bounded rounds.
func applicationEventsJob(sc *svc.ServiceContext, delivery *appdelivery.Service) schedule.Job {
	return schedule.Job{Name: "application_events", Every: 15 * time.Second, Timeout: 4 * time.Minute, Run: func(ctx context.Context) {
		if err := delivery.Deliver(ctx); err != nil {
			sc.Logger.Error("custom application delivery round failed", "error", err)
		}
	}}
}

// Only explicit development HTTP loopback uses the local transport. Every
// HTTPS endpoint, even during development, uses the pinned public client.
type devWebhookTransport struct{ public http.RoundTripper }

func (d devWebhookTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Scheme != "http" || !appdelivery.Allowed(r.URL.String(), true) {
		return d.public.RoundTrip(r)
	}
	local := r.Clone(r.Context())
	local.URL.Host = "127.0.0.1"
	if port := r.URL.Port(); port != "" {
		local.URL.Host += ":" + port
	}
	return (&http.Transport{DisableKeepAlives: true}).RoundTrip(local)
}
