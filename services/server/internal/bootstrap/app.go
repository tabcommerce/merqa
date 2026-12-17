// Package bootstrap composes one store's HTTP surface and background processes.
package bootstrap

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/sync/errgroup"

	api "tabcommerce.io/api/serverruntime"
	migrate "tabcommerce.io/db-migrator/serverruntime"
	jobs "tabcommerce.io/jobs/serverruntime"
	"tabcommerce.io/platform/config"
	platformdb "tabcommerce.io/platform/db"
	"tabcommerce.io/platform/email"
	"tabcommerce.io/platform/enginemetrics"
	"tabcommerce.io/platform/fence"
	platformhttp "tabcommerce.io/platform/http"
	"tabcommerce.io/platform/membudget"
	"tabcommerce.io/platform/membudget/exportgate"
	"tabcommerce.io/platform/renderworker"
	"tabcommerce.io/platform/riverqueue"
	"tabcommerce.io/platform/schemaversion"
	"tabcommerce.io/platform/sealedbox"
	"tabcommerce.io/platform/storeidentity"
	"tabcommerce.io/platform/wake"
	storefront "tabcommerce.io/storefront/serverruntime"
)

func Run(ctx context.Context, args []string, logger *slog.Logger) error {
	if len(args) > 0 {
		switch args[0] {
		case "payments":
			return api.RunPayments(ctx, logger)
		case "migrate":
			return migrate.Run(args[1:])
		case "serve":
			args = args[1:]
		}
	}
	if err := config.LoadDotEnv(); err != nil {
		return err
	}
	if len(args) > 0 && args[0] == "healthcheck" {
		return healthcheck(ctx, args[1:])
	}
	role, err := parseRole(args)
	if err != nil {
		return err
	}
	// Jobs reads the effective role when sizing concurrency. A CLI flag
	// takes precedence over the environment, including for the default all.
	if err := os.Setenv("MERQA_ROLE", role); err != nil {
		return err
	}
	drain, err := time.ParseDuration(config.String("DRAIN_WAIT", "2s"))
	if err != nil || drain < 0 {
		return errors.New("invalid DRAIN_WAIT")
	}
	return serve(ctx, role, drain, logger)
}

func parseRole(args []string) (string, error) {
	flags := flag.NewFlagSet("serve", flag.ContinueOnError)
	role := flags.String("role", config.String("MERQA_ROLE", "all"), "all, web or worker")
	if err := flags.Parse(args); err != nil {
		return "", err
	}
	if flags.NArg() != 0 || (*role != "all" && *role != "web" && *role != "worker") {
		return "", errors.New("expected serve --role all|web|worker")
	}
	return *role, nil
}

func applyConfiguredRoles(ctx context.Context) error {
	dsn, err := config.Required("POSTGRES_DSN")
	if err != nil {
		return err
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return errors.New("invalid migration DSN")
	}
	defer pool.Close()
	const startupMigrationLock int64 = 0x6d657271616462
	return platformdb.WithAdvisoryLock(ctx, pool, startupMigrationLock, func(*pgxpool.Conn) error {
		return migrate.Run([]string{"roles"})
	})
}

func serve(signalCtx context.Context, role string, drain time.Duration, logger *slog.Logger) (result error) {
	dsn, err := config.Required("POSTGRES_DSN")
	if err != nil {
		return err
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return errors.New("invalid runtime lease database")
	}
	signalCtx, closeMetrics, err := startMetrics(signalCtx, cfg, logger)
	if err != nil {
		return err
	}
	defer closeMetrics()
	cfg.MaxConns = 1
	cfg.MinConns = 0
	cfg.MinIdleConns = 0
	boot, err := pgxpool.NewWithConfig(signalCtx, cfg)
	if err != nil {
		return err
	}
	if _, err = storeidentity.Load(signalCtx, boot, os.Getenv("MERQA_STORE_ID")); err != nil {
		boot.Close()
		return err
	}
	if err := schemaversion.Check(signalCtx, boot); err != nil {
		boot.Close()
		return err
	}
	if err := storeidentity.RequireOpen(signalCtx, boot); err != nil {
		boot.Close()
		return err
	}
	auto, err := strconv.ParseBool(config.String("AUTO_MIGRATE", "false"))
	if err != nil {
		boot.Close()
		return errors.New("invalid AUTO_MIGRATE")
	}
	if auto {
		if err := applyConfiguredRoles(signalCtx); err != nil {
			boot.Close()
			return err
		}
	}
	lease := fence.ForRole(boot, 2*time.Minute, role)
	if dir := os.Getenv("MERQA_LEASE_DIR"); dir != "" {
		// Without it a successor still takes over, after the lease runs out.
		if err := lease.Witness(dir); err != nil {
			logger.Warn("runtime lease exit detection unavailable", "error", err)
		}
	}
	metrics := enginemetrics.FromContext(signalCtx)
	if metrics != nil {
		metrics.Lease(false)
	}
	err = acquireOrWait(signalCtx, boot, lease, role, logger)
	boot.Close()
	if errors.Is(err, context.Canceled) && signalCtx.Err() != nil {
		return nil
	}
	if err != nil {
		return err
	}
	if metrics != nil {
		metrics.Lease(true)
		defer metrics.Lease(false)
	}
	defer func() {
		end, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		db, err := pgxpool.NewWithConfig(end, cfg)
		if err == nil {
			defer db.Close()
			err = lease.Release(end, db)
		}
		result = errors.Join(result, err)
	}()
	// Dependencies live through the drain interval and in-flight requests.
	lifetime, stop := context.WithCancelCause(context.WithoutCancel(signalCtx))
	lifetime = fence.WithLease(lifetime, lease, stop)
	group, ctx := errgroup.WithContext(platformdb.ForRole(wake.WithScheduler(lifetime, wake.New(0)), role))
	var cleanup []func()
	defer func() {
		stop(nil)
		result = errors.Join(result, group.Wait())
		for i := len(cleanup) - 1; i >= 0; i-- {
			cleanup[i]()
		}
		if cause := context.Cause(lifetime); errors.Is(cause, fence.ErrLost) {
			result = errors.Join(cause, result)
		}
	}()
	duringStartup, cancelStartup := context.WithCancel(ctx)
	defer cancelStartup()
	stopStartupSignal := context.AfterFunc(signalCtx, cancelStartup)
	defer stopStartupSignal()
	machine := renderworker.ThisMachine()
	budget := membudget.New(machine.Memory, 64)
	pool, err := renderworker.Shared()
	if err != nil {
		return err
	}
	budget.DropIdle = pool.DropIdle
	if role != "worker" {
		closeSocket, err := exportgate.Listen(ctx, budget, os.Getenv("MERQA_LEASE_DIR"))
		if err != nil {
			return err
		}
		cleanup = append(cleanup, closeSocket)
	}
	membudget.Install(budget)
	cleanup = append(cleanup, func() { membudget.Install(nil) })
	if machine.Memory > 0 && machine.Memory <= 512<<20 {
		// Leave room for payment, render and maintenance processes. A live
		// raster can temporarily exceed the Go soft limit.
		limit := mainMemoryLimit(machine.Memory)
		if machine.GoLimit == 0 || limit < machine.GoLimit {
			previous := debug.SetMemoryLimit(limit)
			defer debug.SetMemoryLimit(previous)
		}
	}
	// site answers the main listener, adminSite the Admin's own listener when it has one.
	var site, adminSite, previewSite http.Handler
	importsRunner := api.WooImportRunner
	var hosts hostPolicy
	grace := 30 * time.Second
	if role != "worker" {
		environment, err := config.Environment()
		if err != nil {
			return err
		}
		if hosts, err = hostPolicyFromEnv(environment); err != nil {
			return err
		}
		a, err := api.NewApp(duringStartup, jobs.KlaviyoCustomerHook)
		if err != nil {
			return err
		}
		cleanup = append(cleanup, a.ServiceContext.Close)
		// Keep the instance writer credentials but charge imports to Jobs.
		// Copy the bindings so no request can observe a pool swap.
		importsRunner = func(pool *pgxpool.Pool, key *sealedbox.PrivateKey, private bool) func(context.Context, riverqueue.WooImportPage) error {
			writer, sc := *a, *a.ServiceContext
			sc.DB = pool
			writer.ServiceContext = &sc
			return api.AppWooImportRunner(&writer)(pool, key, private)
		}
		if hosts.ugc != "" && a.ServiceContext.Config.ReviewObjects.Bucket == "" {
			return errors.New("MERQA_UGC_HOST requires a private REVIEW_R2_* bucket")
		}
		// Each web replica serves the payment child's authenticated checkout relay privately.
		relay, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			return err
		}
		relayServer := platformhttp.NewServer(relay.Addr().String(), jobs.PrivateCheckout(a.ServiceContext.DB))
		group.Go(func() error { return drainServer(ctx, ctx, relayServer, relay, 0, relayServer.WriteTimeout) })
		id, err := storeidentity.Load(duringStartup, a.ServiceContext.DB, os.Getenv("MERQA_STORE_ID"))
		if err != nil {
			return err
		}
		group.Go(func() error {
			webSlot := lease.Slots()[0]
			var hint func()
			if role == "all" {
				hint = wake.FromContext(ctx).NotifyWork
			}
			return child(ctx, "payments", webSlot, hint, lease.WitnessFiles(), "PAYMENTS_LEASE_HOLDER="+webSlot.Holder, "PAYMENTS_LEASE_EPOCH="+strconv.FormatInt(webSlot.Epoch, 10), "MERQA_STORE_ID="+id.String(), "PAYMENTS_CHECKOUT_RELAY="+relay.Addr().String())
		})

		s, err := storefront.NewApp(duringStartup, hosts.ugc, storefront.Marketing{
			CustomerHook: jobs.KlaviyoCustomerHook,
			// The Admin already has access to the verified mail settings. Storefront receives only the send operation.
			ConfirmationSender: jobs.SubscriptionConfirmationSender(a.ServiceContext.DB, a.ServiceContext.SealingKey, &email.Client{HTTP: &http.Client{Timeout: 30 * time.Second}}),
		})
		if err != nil {
			return err
		}
		s.SetReviewIntake(api.ReviewIntake(a))
		cleanup = append(cleanup, s.Close)
		console, err := adminFiles(os.Getenv("ADMIN_DIST_DIR"))
		if err != nil {
			return err
		}
		admin := limitAdmin(adminHandler(console, a.Server))
		feeds := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { serveWith(a.Server, w, r) })
		if os.Getenv("MERQA_ACME_DIR") != "" || os.Getenv("MERQA_STORE_DOMAINS") == "1" {
			hosts.custom = func(ctx context.Context, name string) bool {
				ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
				defer cancel()
				return storefront.CustomDomain(ctx, s, name)
			}
		}
		store := prioritizeStore(storeHandler(s.Server, api.AdminCookieNames()))
		if hosts.previewListen != "" {
			previewSite = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hosts.servePreview(store, w, r) })
		}
		site = byHost(hosts, false, admin, store, feeds, s.ReviewMedia(a.ServiceContext.Config.ReviewObjects))
		if hosts.adminListen != "" {
			adminSite = byHost(hosts, true, admin, nil, nil, nil)
		}
		grace = max(a.Server.WriteTimeout, s.Server.WriteTimeout)
	}
	if role != "web" {
		ready := make(chan struct{})
		group.Go(func() error {
			err := jobs.RunWithRenewal(ctx, storefront.Renewal, func(func(context.Context) error) { close(ready) }, importsRunner)
			if err == nil && ctx.Err() == nil {
				return errors.New("jobs exited unexpectedly")
			}
			return err
		})
		select {
		case <-ready:
		case <-duringStartup.Done():
			return duringStartup.Err()
		}
	}
	stopStartupSignal()
	checkDB := platformdb.Readiness(ctx)
	ping := func(ctx context.Context) error {
		if role != "worker" {
			if err := probeChild(ctx, "PAYMENTS_LISTEN", "127.0.0.1:8094"); err != nil {
				return err
			}
		}
		return checkDB(ctx)
	}
	server := platformhttp.NewServer(mainAddress(), routes(signalCtx, ping, site))
	server.WriteTimeout = grace
	var automatic *tls.Config
	if dir := os.Getenv("MERQA_ACME_DIR"); dir != "" && role != "worker" {
		automatic = hosts.automaticTLS(dir)
		redirect := platformhttp.NewServer(":80", http.HandlerFunc(hosts.redirect))
		plain, err := net.Listen("tcp", redirect.Addr)
		if err != nil {
			return err
		}
		group.Go(func() error { return drainServer(signalCtx, ctx, redirect, plain, drain, grace) })
	}
	listener, err := listenSite(server.Addr, role != "worker" && adminSite == nil, automatic)
	if err != nil {
		return err
	}
	if previewSite != nil {
		previewServer := platformhttp.NewServer(hosts.previewListen, previewSite)
		previewServer.WriteTimeout = grace
		previewListener, err := listenSite(previewServer.Addr, false, automatic)
		if err != nil {
			_ = listener.Close()
			return err
		}
		group.Go(func() error { return drainServer(signalCtx, ctx, previewServer, previewListener, drain, grace) })
	}
	if adminSite != nil {
		adminServer := platformhttp.NewServer(hosts.adminListen, routes(signalCtx, ping, adminSite))
		adminServer.WriteTimeout = grace
		adminListener, err := listenSite(adminServer.Addr, true, automatic)
		if err != nil {
			_ = listener.Close()
			return err
		}
		logger.Info("admin http server listening", "address", adminListener.Addr())
		group.Go(func() error { return drainServer(signalCtx, ctx, adminServer, adminListener, drain, grace) })
	}
	logger.Info("http server listening", "address", listener.Addr())
	return drainServer(signalCtx, ctx, server, listener, drain, grace)
}

// A proxy that terminates external TLS can reconnect over TLS to this listener.
func webListener(address string, servesAdmin bool) (net.Listener, error) {
	certFile, keyFile := os.Getenv("MERQA_ADMIN_TLS_CERT_FILE"), os.Getenv("MERQA_ADMIN_TLS_KEY_FILE")
	if !servesAdmin || (certFile == "" && keyFile == "") {
		return net.Listen("tcp", address)
	}
	cert, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, fmt.Errorf("admin TLS key pair: %w", err)
	}
	return tls.Listen("tcp", address, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12})
}

func drainServer(signalCtx, dependencies context.Context, server *http.Server, listener net.Listener, drain, grace time.Duration) error {
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	select {
	case err := <-done:
		return err
	case <-dependencies.Done():
	case <-signalCtx.Done():
		timer := time.NewTimer(drain)
		select {
		case <-timer.C:
		case <-dependencies.Done():
		}
		timer.Stop()
	}
	ctx, cancel := context.WithTimeout(context.Background(), grace)
	defer cancel()
	err := server.Shutdown(ctx)
	if err != nil {
		_ = server.Close()
	}
	if serveErr := <-done; !errors.Is(serveErr, http.ErrServerClosed) {
		return errors.Join(err, serveErr)
	}
	return err
}

// Give admin work background priority. Multipart admission happens in the
// upload routes after authentication and permission checks.
func limitAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(membudget.WithBackground(r.Context())))
	})
}

func prioritizeStore(next http.Handler) http.Handler {
	preview := hostName(os.Getenv("PREVIEW_DOMAIN"))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Storefront shares API sessions, so apply its tighter budget here.
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		r = r.WithContext(ctx)
		if preview != "" && strings.HasSuffix(hostName(r.Host), "."+preview) {
			r = r.WithContext(membudget.WithBackground(r.Context()))
		}
		next.ServeHTTP(w, r)
	})
}

// A second render slot on 512 MiB needs headroom for cached sessions too.
// Leave the larger machine's extra capacity outside the main Go heap.
func mainMemoryLimit(memory int64) int64 {
	return min(80<<20, max(40<<20, memory*3/10))
}
