package bootstrap

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	ledgerhttp "tabcommerce.io/api/internal/http/routes/paymentledger"
	"tabcommerce.io/api/internal/modules/paymentledger"
	"tabcommerce.io/api/internal/modules/paymentledger/reconcile"
	domain "tabcommerce.io/domain/payments"
	platformdb "tabcommerce.io/platform/db"
	"tabcommerce.io/platform/enginemetrics"
	"tabcommerce.io/platform/fence"
	platformhttp "tabcommerce.io/platform/http"
	"tabcommerce.io/platform/payments"
	"tabcommerce.io/platform/sealedbox"
	"tabcommerce.io/platform/storeidentity"
	"tabcommerce.io/platform/wake"
)

// RunPayments deliberately does not load the API .env or construct the Admin API or Jobs.
func RunPayments(ctx context.Context, logger *slog.Logger) (result error) {
	dsn := strings.TrimSpace(os.Getenv("PAYMENTS_POSTGRES_DSN"))
	if dsn == "" {
		return errors.New("PAYMENTS_POSTGRES_DSN is required")
	}
	role := strings.TrimSpace(os.Getenv("PAYMENTS_DB_ROLE"))
	if role == "" {
		return errors.New("PAYMENTS_DB_ROLE is required")
	}
	// Do not run this process with a copy of the Admin API/Jobs decryption keyring.
	if os.Getenv("SEALING_KEY") != "" || os.Getenv("SEALING_KEY_PREVIOUS") != "" {
		return errors.New("SEALING_KEY must not be present, including SEALING_KEY_PREVIOUS")
	}
	if os.Getenv("ADMIN_PAYMENTS_SIGNING_SEED") != "" {
		return errors.New("Admin signing seed must not be present in payments")
	}
	var storefrontKey ed25519.PublicKey
	if os.Getenv("STOREFRONT_PAYMENTS_SIGNING_SEED") != "" {
		return errors.New("Storefront signing seed must not be present in payments")
	}
	if spec := os.Getenv("PAYMENTS_STOREFRONT_VERIFY_KEY"); spec != "" {
		key, err := base64.StdEncoding.Strict().DecodeString(spec)
		if err != nil || len(key) != ed25519.PublicKeySize {
			return errors.New("invalid PAYMENTS_STOREFRONT_VERIFY_KEY")
		}
		storefrontKey = key
	}
	var adminKey ed25519.PublicKey
	if spec := os.Getenv("PAYMENTS_ADMIN_VERIFY_KEY"); spec != "" {
		key, err := base64.StdEncoding.Strict().DecodeString(spec)
		if err != nil || len(key) != ed25519.PublicKeySize {
			return errors.New("invalid PAYMENTS_ADMIN_VERIFY_KEY")
		}
		adminKey = key
	}
	if os.Getenv("JOBS_PAYMENTS_SIGNING_SEED") != "" {
		return errors.New("Jobs signing seed must not be present in payments")
	}
	var jobsKey ed25519.PublicKey
	if spec := os.Getenv("PAYMENTS_JOBS_VERIFY_KEY"); spec != "" {
		key, err := base64.StdEncoding.Strict().DecodeString(spec)
		if err != nil || len(key) != ed25519.PublicKeySize || ed25519.PublicKey(key).Equal(storefrontKey) || ed25519.PublicKey(key).Equal(adminKey) {
			return errors.New("invalid or reused PAYMENTS_JOBS_VERIFY_KEY")
		}
		jobsKey = key
	}
	key := strings.TrimSpace(os.Getenv("PAYMENTS_SEALING_KEY"))
	if key == "" {
		return errors.New("PAYMENTS_SEALING_KEY is required")
	}
	privateKey, err := sealedbox.ParsePrivateKey(key)
	if err != nil {
		return errors.New("invalid PAYMENTS_SEALING_KEY: expected a sealedbox private key")
	}
	listen := os.Getenv("PAYMENTS_LISTEN")
	if listen == "" {
		listen = "127.0.0.1:8094"
	}
	address, err := netip.ParseAddrPort(listen)
	if err != nil || !address.Addr().IsLoopback() {
		return errors.New("PAYMENTS_LISTEN must be a loopback address with port")
	}
	testAdapter := os.Getenv("PAYMENTS_TEST_ADAPTER")
	if testAdapter != "" && testAdapter != "false" && testAdapter != "true" {
		return errors.New("PAYMENTS_TEST_ADAPTER must be true or false")
	}
	config, err := pgxpool.ParseConfig(dsn)
	if err != nil || config.ConnConfig.Database == "" {
		// pgx errors can include the DSN and server-supplied text. Never log them here.
		return errors.New("invalid PAYMENTS_POSTGRES_DSN: expected a PostgreSQL database")
	}
	if config.ConnConfig.User != role {
		return errors.New("PAYMENTS_POSTGRES_DSN login does not match PAYMENTS_DB_ROLE")
	}
	config.MaxConns = 2
	if raw := os.Getenv("PAYMENTS_POSTGRES_MAX_CONNS"); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 32)
		if err != nil || n < 1 {
			return errors.New("PAYMENTS_POSTGRES_MAX_CONNS must be a positive integer")
		}
		config.MaxConns = int32(n)
	}
	if err := platformdb.ConfigurePayments(config, config.MaxConns); err != nil {
		return err
	}
	config.AfterConnect = checkPaymentDatabaseRole
	ctx, cancelLease := context.WithCancelCause(ctx)
	defer func() {
		if cause := context.Cause(ctx); errors.Is(cause, fence.ErrLost) {
			result = errors.Join(cause, result)
		}
		cancelLease(nil)
	}()
	if holder := os.Getenv("PAYMENTS_LEASE_HOLDER"); holder != "" {
		epoch, err := strconv.ParseInt(os.Getenv("PAYMENTS_LEASE_EPOCH"), 10, 64)
		if err != nil || epoch < 1 {
			return errors.New("invalid payments lease epoch")
		}
		fence.Attach(config, []fence.Ownership{{Slot: "web", Holder: holder, Epoch: epoch}}, cancelLease)
	}
	if os.Getenv("PAYMENTS_WORK_HINT_PIPE") == "1" {
		pipe := os.NewFile(3, "store-work")
		if pipe == nil {
			return errors.New("invalid inherited payments work pipe")
		}
		defer pipe.Close()
		if info, err := pipe.Stat(); err != nil || info.Mode()&os.ModeNamedPipe == 0 {
			return errors.New("expected payments work pipe on inherited descriptor 3")
		}
		config.BeforeConnect = func(_ context.Context, c *pgx.ConnConfig) error {
			wake.TraceWork(c, wake.NewCommitTracer(nil), func() { _, _ = pipe.Write([]byte{1}) })
			return nil
		}
	}
	db, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		return errors.New("invalid payment database pool")
	}
	defer db.Close()
	probe, cancel := context.WithTimeout(ctx, 5*time.Second)
	err = db.Ping(probe)
	cancel()
	if errors.Is(err, errPaymentRole) {
		return errPaymentRole
	}
	if err != nil {
		return errors.New("cannot connect with PAYMENTS_POSTGRES_DSN")
	}
	store, err := storeidentity.Load(ctx, db, os.Getenv("MERQA_STORE_ID"))
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	if err := storeidentity.RequireOpen(ctx, db); err != nil {
		return err
	}
	scheduler := wake.New(0)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	grants := paymentledger.Grants{DB: db, Key: privateKey, Renew: renewOriginalGrant}
	registerEnrollment(mux, grants, adminKey, testAdapter == "true")
	resolve := func(ctx context.Context, merchant payments.Merchant) (paymentledger.RefundProvider, error) {
		if testAdapter == "true" {
			return nil, payments.ErrUnauthorized
		}
		grant, err := grants.Load(ctx, merchant)
		if err != nil {
			return nil, err
		}
		return originalRefundProvider(ctx, grant, func(ctx context.Context, rejected string) (string, error) {
			next, err := grants.Renewed(ctx, merchant, rejected)
			return next.Credential, err
		})
	}
	runner := reconcile.Runner{DB: db, Store: store.String(), Logger: logger, Resolve: func(ctx context.Context, m payments.Merchant) (payments.StatementReader, error) {
		p, err := resolve(ctx, m)
		if err != nil {
			return nil, err
		}
		reader, ok := p.(payments.StatementReader)
		if !ok {
			return nil, payments.ErrInvalid
		}
		return reader, nil
	}}
	if os.Getenv("PAYMENTS_METRICS_PIPE") == "1" {
		fd := uintptr(3)
		if os.Getenv("PAYMENTS_WORK_HINT_PIPE") == "1" {
			fd++
		}
		pipe := os.NewFile(fd, "payment-metrics")
		if pipe == nil {
			return errors.New("invalid inherited payments metrics pipe")
		}
		defer pipe.Close()
		if info, err := pipe.Stat(); err != nil || info.Mode()&os.ModeNamedPipe == 0 {
			return errors.New("expected payments metrics pipe")
		}
		runner.Observe = func(p enginemetrics.Payment) {
			if err := binary.Write(pipe, binary.LittleEndian, p); err != nil {
				logger.Warn("cannot report payment metrics", "error", err)
			}
		}
	}
	if err := scheduler.Register("payment-reconciliation", runner.Turn); err != nil {
		return err
	}
	// "Run now" in the Admin queues a run in PostgreSQL, then calls this.
	mux.Handle("POST "+paymentledger.AdminWakePath, paymentledger.WakeHandler(scheduler.Notify))
	mux.Handle("POST /internal/jobs/refund-recheck", ledgerhttp.RefundRecheck(db, resolve))
	relayAddress := netip.MustParseAddrPort("127.0.0.1:8082")
	if raw := os.Getenv("PAYMENTS_CHECKOUT_RELAY"); raw != "" {
		relayAddress, err = netip.ParseAddrPort(raw)
		if err != nil || !relayAddress.Addr().IsLoopback() || relayAddress.Port() == 0 {
			return errors.New("PAYMENTS_CHECKOUT_RELAY requires a loopback address and port")
		}
	}
	native := paymentledger.NativeCheckoutRelay(db, relayAddress)
	if adminKey != nil {
		mux.Handle("POST "+paymentledger.AdminResolutionPath, ledgerhttp.ResolutionIntent(db, adminKey))
		if err := paymentledger.RegisterResolutionSweep(scheduler, db, native); err != nil {
			return err
		}
		mux.Handle("POST "+paymentledger.AdminRefundPath, ledgerhttp.RefundIntent(db, adminKey))
	}
	if testAdapter == "true" {
		mux.HandleFunc("GET /_test/observation", serveTestPaymentObservation)
	} else if err := registerPaymentCallbacks(mux, func(ctx context.Context, n paymentledger.ProviderNotice) error {
		if n.Deauthorized {
			issuer, confirm := deauthorizationCheck(n)
			return grants.EndDeauthorized(ctx, n, issuer, confirm)
		}
		if n.Dispute != "" {
			return paymentledger.RequeryNotifiedDisputes(ctx, db, n, func(ctx context.Context, a payments.Attempt, payment string) (map[string]payments.DisputeState, error) {
				provider, err := resolve(ctx, a.Merchant)
				if err != nil {
					return nil, err
				}
				stripe, ok := provider.(*payments.Stripe)
				if !ok {
					return nil, payments.ErrInvalid
				}
				return stripe.LookupDisputes(ctx, a, payment)
			})
		}
		return paymentledger.RequeryNotifiedRefund(ctx, db, n, resolve)
	}); err != nil {
		return err
	} else {
		if err := paymentledger.RegisterDisputeSweep(scheduler, db, resolve, logger); err != nil {
			return err
		}
	}
	// Bind the dedicated Storefront verification key after the live P3/P4 gate.
	resolveCheckout := func(ctx context.Context, m payments.Merchant) (paymentledger.CheckoutProvider, error) {
		p, err := resolve(ctx, m)
		if err != nil {
			return nil, err
		}
		gateway, ok := p.(paymentledger.CheckoutProvider)
		if !ok {
			return nil, payments.ErrInvalid
		}
		return gateway, nil
	}
	providerForMethod := func(method string) paymentledger.CheckoutAuthority {
		return paymentledger.PurchaseProviderAuthority(db, resolveCheckout, method)
	}
	mux.Handle("GET "+paymentledger.PurchaseCapabilityPath, paymentledger.PurchaseCapabilityHandler(db, store, adminKey, jobsKey != nil, resolveCheckout))
	mux.Handle("POST "+domain.ReplaceCardPath, ledgerhttp.ReplaceCardHandler{Storefront: storefrontKey, Replace: func(ctx context.Context, in domain.ReplaceCardRequest) error {
		return paymentledger.ReplaceCard(ctx, db, store, in, resolveCheckout)
	}})
	driver := paymentledger.CheckoutDriver{DB: db, JobsVerifyKey: jobsKey, Native: native, Provider: providerForMethod("")}
	if err := driver.RegisterServicing(scheduler); err != nil {
		return err
	}
	if jobsKey != nil && testAdapter != "true" {
		if err := driver.RegisterRenewals(scheduler, jobsKey); err != nil {
			return err
		}
	}
	run, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); _ = scheduler.Run(run) }()
	defer func() { cancel(); <-done }()
	mux.Handle("POST "+domain.CheckoutPath, ledgerhttp.CheckoutHandler{Storefront: storefrontKey, Driver: driver, ProviderWithMethod: providerForMethod})
	logger.InfoContext(ctx, "payments starting", "test_adapter", testAdapter == "true")
	return platformhttp.Serve(ctx, platformhttp.NewServer(address.String(), scheduler.AfterWrite(mux)), logger)
}

// serveTestPaymentObservation is a synthetic, read-only adapter. It has no caller-supplied
// payment data, provider transport or ledger writes, and is not a checkout entry point.
func serveTestPaymentObservation(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(struct {
		Mode string `json:"mode"`
		payments.Observation
	}{
		Mode: "test",
		Observation: payments.Observation{
			Reference: "test_fixture",
			State:     payments.Captured,
			Amount:    payments.Money{Minor: 125, Currency: "USD"},
		},
	})
}
