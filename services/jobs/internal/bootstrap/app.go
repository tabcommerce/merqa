package bootstrap

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"golang.org/x/sync/errgroup"

	checkoutwire "tabcommerce.io/domain/commerce/pricing/checkout"
	domain "tabcommerce.io/domain/commerce/replenishment"
	"tabcommerce.io/domain/platformevents"
	"tabcommerce.io/jobs/internal/modules/cdnpurge"
	"tabcommerce.io/jobs/internal/modules/discountcodes"
	"tabcommerce.io/jobs/internal/modules/eventquarantine"
	"tabcommerce.io/jobs/internal/modules/formmail"
	"tabcommerce.io/jobs/internal/modules/imports"
	"tabcommerce.io/jobs/internal/modules/klaviyo"
	"tabcommerce.io/jobs/internal/modules/mediacopy"
	"tabcommerce.io/jobs/internal/modules/metaconversions"
	"tabcommerce.io/jobs/internal/modules/notifications"
	"tabcommerce.io/jobs/internal/modules/paymentoutbox"
	"tabcommerce.io/jobs/internal/modules/schedule"
	"tabcommerce.io/jobs/internal/modules/shippinglabels"
	"tabcommerce.io/jobs/internal/modules/unsubscribe"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/jobs/internal/svc"
	"tabcommerce.io/platform/assetstore"
	platformdb "tabcommerce.io/platform/db"
	"tabcommerce.io/platform/email"
	"tabcommerce.io/platform/enginemetrics"
	"tabcommerce.io/platform/eventbus"
	"tabcommerce.io/platform/hostsignal"
	platformhttp "tabcommerce.io/platform/http"
	"tabcommerce.io/platform/metagraph"
	"tabcommerce.io/platform/riverqueue"
	"tabcommerce.io/platform/storeidentity"
	"tabcommerce.io/platform/wake"
)

// newConversions is Meta Conversions API delivery (packages/contracts/customer-events.md): the purchase
// worker Run adds to the queue, and its funnel and retention jobs.
func newConversions(sc *svc.ServiceContext) (*metaconversions.Service, []schedule.Job) {
	conversions := &metaconversions.Service{DB: sc.DB, Key: sc.SealingKey, Now: sc.Now, Graph: &metagraph.Client{Version: sc.Config.MetaGraphVersion, HTTP: sc.HTTP}}
	return conversions, []schedule.Job{
		{Name: "meta_funnel", Every: 5 * time.Second, Timeout: 90 * time.Second, Run: func(ctx context.Context) {
			if err := conversions.SweepFunnel(ctx); err != nil {
				sc.Logger.Error("Meta funnel sweep failed", "error", err)
			}
		}},
		{Name: "meta_purchase_retention", Every: time.Hour, Timeout: time.Minute, Run: func(ctx context.Context) {
			if err := (&klaviyo.Service{DB: sc.DB}).Prune(ctx); err != nil {
				sc.Logger.Error("Klaviyo retention failed", "error", err)
			}
			if err := conversions.Prune(ctx); err != nil {
				sc.Logger.Error("purchase retention failed", "error", err)
			}
		}},
	}
}

// Run starts the jobs process: the periodic jobs (scheduler) and /healthz.
func Run(ctx context.Context) error {
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	return RunWorker(ctx, nil)
}

// RunWorker publishes its database probe after River starts. A standalone Jobs process also serves its private relay.
func RunWorker(ctx context.Context, ready func(func(context.Context) error), importsRunner ...riverqueue.WooImportRunner) error {
	return RunWithRenewal(ctx, nil, ready, importsRunner...)
}

func RunWithRenewal(ctx context.Context, renewal domain.Renewal, ready func(func(context.Context) error), importsRunner ...riverqueue.WooImportRunner) error {
	timer := wake.FromContext(ctx)
	if timer == nil {
		timer = wake.New(0)
		ctx = wake.WithScheduler(ctx, timer)
	}
	ctx = wake.WorkerContext(ctx)
	config, err := NewConfig()
	if err != nil {
		return err
	}
	serviceContext, err := svc.NewServiceContext(ctx, config)
	if err != nil {
		return err
	}
	defer serviceContext.Close()

	scheduler, jobs, _ := NewJobs(serviceContext)
	conversions, conversionJobs := newConversions(serviceContext)
	storeID, err := storeidentity.Load(ctx, serviceContext.DB, os.Getenv("MERQA_STORE_ID"))
	if err != nil {
		return err
	}
	marketing := &klaviyo.Service{DB: serviceContext.DB, Key: serviceContext.SealingKey, StoreID: storeID}
	platformevents.Register(platformevents.Klaviyo)
	platformevents.Register(platformevents.Channels)
	jobs = append(jobs, conversionJobs...)
	mail := notifications.New(notifications.Deps{AdminOrigin: serviceContext.Config.AdminOrigin, DB: serviceContext.DB, Key: serviceContext.SealingKey, Sender: &email.Client{HTTP: serviceContext.HTTP}, Logger: serviceContext.Logger})
	// notifications.md "One-click unsubscribe": the review opt-outs the central Storefront recorded, at most five per
	// store a tick, until the Bridge answers definitively; every sweep publishes Jobs' sealing public keys.
	oneClick := &unsubscribe.Service{DB: serviceContext.DB, Key: serviceContext.SealingKey, Logger: serviceContext.Logger, Now: serviceContext.Now}
	jobs = append(jobs, schedule.Job{Name: "oneclick_unsubscribes", Every: unsubscribe.Every, Timeout: time.Minute, Run: oneClick.Run})
	jobs = append(jobs, schedule.Job{Name: "event_cleanup", Every: time.Minute, Timeout: 30 * time.Second, Run: func(ctx context.Context) {
		if _, err := eventbus.Cleanup(ctx, serviceContext.DB, eventbus.Topic, platformevents.Names(), serviceContext.Now().Add(-7*24*time.Hour)); err != nil {
			serviceContext.Logger.Error("event cleanup failed", "error", err)
		}
	}})
	defer func() {
		for _, job := range jobs {
			if job.Close != nil {
				job.Close()
			}
		}
	}()
	// The consumer groups this process runs; the same list answers operators' replays of quarantined
	// events (event_replay jobs queued by the Ops API).
	consumers := []*eventquarantine.Consumer{mail.Consumer()}
	consumers = append(consumers, &eventquarantine.Consumer{DB: serviceContext.DB, Group: platformevents.Channels.Name, Logger: serviceContext.Logger, Now: serviceContext.Now, Consume: conversions.Consume})
	consumers = append(consumers, &eventquarantine.Consumer{DB: serviceContext.DB, Group: platformevents.Klaviyo.Name, Logger: serviceContext.Logger, Now: serviceContext.Now, Consume: marketing.Consume})
	delivery := appDelivery(serviceContext)
	if delivery != nil {
		consumers = append(consumers, delivery.Consumer())
		jobs = append(jobs, purchaseJob(serviceContext, "purchase_events", delivery.Sweep))
	}
	recheck, err := paymentoutbox.RecheckClient(os.Getenv("JOBS_PAYMENTS_ADDRESS"), serviceContext.DB)
	if err != nil {
		return err
	}
	if renewal != nil {
		purchasing, err := purchaseWorker(serviceContext, storeID, renewal)
		if err != nil {
			return err
		}
		jobs = append(jobs, purchaseJob(serviceContext, "purchase_renewal", purchasing.Sweep), purchaseJob(serviceContext, "purchase_mail", purchasing.Updates))
	}
	facts := &paymentoutbox.Service{DB: serviceContext.DB, Logger: serviceContext.Logger, Recheck: recheck}
	jobs = append(jobs, schedule.Job{Name: "payment_outbox", Every: 5 * time.Second, Timeout: 20 * time.Second, Run: facts.Sweep})
	workers := river.NewWorkers()
	purgeHost, err := hostsignal.FromEnv(os.Getenv)
	if err != nil {
		return err
	}
	if purgeHost != nil {
		q := sqlc.New(serviceContext.DB)
		river.AddWorker(workers, &cdnpurge.Worker{Service: &cdnpurge.Service{Queries: q, Host: purgeHost, Open: q.CDNPurgeStoreOpen}})
	}
	shippingWorker := shippinglabels.New(serviceContext.DB, serviceContext.SealingKey)
	river.AddWorker(workers, shippingWorker)
	copyWorker := &mediacopy.Worker{DB: serviceContext.DB, Key: serviceContext.SealingKey, Root: filepath.Join(config.AssetsDir, "media")}
	if source := mediaObjects("MEDIA_R2_PUBLIC_"); source.Bucket != "" {
		copyWorker.R2 = &source
	}
	river.AddWorker(workers, copyWorker)
	addedQueues := []string{river.QueueDefault}
	river.AddWorker(workers, discountcodes.New(serviceContext.DB))
	river.AddWorker(workers, marketing)
	if len(importsRunner) > 0 {
		addedQueues = append(addedQueues, "woo_import")
		river.AddWorker(workers, &imports.Worker{Apply: importsRunner[0](serviceContext.DB, serviceContext.SealingKey, config.Environment == "development")})
	}
	river.AddWorker(workers, facts)
	river.AddWorker(workers, conversions)
	river.AddWorker(workers, mail)
	river.AddWorker(workers, &formmail.Worker{DB: serviceContext.DB, Key: serviceContext.SealingKey, Sender: &email.Client{HTTP: serviceContext.HTTP}})
	river.AddWorker(workers, &eventquarantine.Replayer{DB: serviceContext.DB, Consumers: consumers, Logger: serviceContext.Logger, Now: serviceContext.Now})
	queue, err := scheduler.RuntimeClient(jobs, workers, addedQueues...)
	if err != nil {
		return err
	}
	// An offline store restore preserves the checkpoint and omits the operational River queue.
	revision, err := sqlc.New(serviceContext.DB).PendingMediaCopy(ctx)
	if err == nil {
		_, err = queue.Insert(ctx, assetstore.MediaCopyArgs{Revision: revision}, nil)
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if err := shippingWorker.Resume(ctx, queue); err != nil {
		return err
	}
	if purgeHost != nil {
		if err := cdnpurge.Wake(ctx, queue); err != nil {
			return err
		}
	}
	marketing.Queue = queue
	conversions.Queue = queue
	facts.Queue = queue
	mail.SetQueue(queue)
	if metrics := enginemetrics.FromContext(ctx); metrics != nil {
		if err := timer.Register("media-usage", mediaInspection(serviceContext.DB, metrics, serviceContext.Now)); err != nil {
			return err
		}
	}
	if err := timer.RegisterWork("payment-reconciliation-mail", mail.QueueReconciliationMail); err != nil {
		return err
	}
	group, runCtx := errgroup.WithContext(ctx)
	if err = scheduler.RegisterRuntime(timer, jobs, queue); err != nil {
		return err
	}
	defer func() {
		stop, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := queue.Stop(stop); err != nil {
			serviceContext.Logger.Error("stopping River failed", "error", err)
		}
	}()
	group.Go(func() error {
		err := timer.Run(runCtx)
		if errors.Is(err, context.Canceled) {
			return nil
		}
		return err
	})
	for _, consumer := range consumers {
		group.Go(func() error { return consumer.Run(runCtx) })
	}
	for _, job := range jobs {
		if job.Watch != nil {
			group.Go(func() error { return job.Watch(runCtx) })
		}
	}

	if platformdb.SplitWorker(ctx) {
		listening := make(chan struct{})
		group.Go(func() error {
			return wake.ListenWork(runCtx, serviceContext.DB, timer.NotifyWork, func() { close(listening) })
		})
		select {
		case <-listening:
		case <-runCtx.Done():
			return group.Wait()
		}
	}

	if ready != nil {
		ready(serviceContext.DB.Ping)
		return group.Wait()
	}
	router := chi.NewRouter()
	router.Post(checkoutwire.CheckoutRelayPath, paymentoutbox.NativeCheckoutHandler(serviceContext.DB))
	router.Get("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if err := serviceContext.DB.Ping(r.Context()); err != nil {
			http.Error(w, "database unreachable", http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte("ok"))
	})
	group.Go(func() error {
		return platformhttp.Serve(runCtx, platformhttp.NewServer(config.Address, router), serviceContext.Logger)
	})
	return group.Wait()
}
