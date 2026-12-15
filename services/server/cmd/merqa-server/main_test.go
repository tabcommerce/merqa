package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/platform/fence"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/renderworker"
	"tabcommerce.io/platform/sealedbox"
)

// The subprocess runs the same entry point, including its self-executed payment child.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && (os.Args[1] == "serve" || os.Args[1] == "payments" || os.Args[1] == "store" || os.Args[1] == "migrate") {
		main()
		return
	}
	os.Exit(m.Run())
}

func rendererEnv(t *testing.T) string {
	t.Helper()
	path, err := renderworker.Program()
	if err != nil {
		t.Fatal(err)
	}
	return "MERQA_RENDER_BIN=" + path
}

func TestRolesAndSignalDrain(t *testing.T) {
	owner := pgtest.Pool(t)
	id := strings.ReplaceAll(uuid.NewString(), "-", "")
	database := "merqa_server_" + id
	role := "merqa_payment_" + id
	execSQL := func(q string) {
		t.Helper()
		if _, err := owner.Exec(context.Background(), q); err != nil {
			t.Fatal(err)
		}
	}
	execSQL("CREATE ROLE " + role + " LOGIN PASSWORD '" + id + "'")
	t.Cleanup(func() { execSQL("DROP ROLE " + role) })
	execSQL("CREATE DATABASE " + database + " TEMPLATE template0")
	t.Cleanup(func() { execSQL("DROP DATABASE " + database) })

	root, err := url.Parse(owner.Config().ConnString())
	if err != nil {
		t.Fatal(err)
	}
	root.Path = "/" + database
	payment := *root
	payment.User = url.UserPassword(role, id)
	query := payment.Query()
	query.Del("user")
	query.Del("password")
	payment.RawQuery = query.Encode()
	migrations, err := filepath.Abs("../../../../db/migrations")
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"migrate", "up"}, {"store", "init", "--id", uuid.NewString()}} {
		cmd := exec.Command(os.Args[0], args...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "POSTGRES_DSN=" + root.String(), "MIGRATIONS_DIR=" + migrations}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("prepare database: %s %v", out, err)
		}
	}
	private, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	payKey, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("admin"), 0644); err != nil {
		t.Fatal(err)
	}
	// "admin port" is an instance with one hostname: the Admin answers on its own listener.
	for _, name := range []string{"worker", "web", "all", "admin port", "worker takeover", "payment takeover", "killed restart"} {
		t.Run(name, func(t *testing.T) {
			mode, adminHosts, adminAddr := name, "admin.test", ""
			if name == "worker takeover" {
				mode = "worker"
			}
			if name == "payment takeover" {
				mode = "web"
			}
			if name == "admin port" {
				mode, adminHosts, adminAddr = "web", "shop.test", freeAddr(t)
			}
			if name == "killed restart" {
				mode = "all"
				if !fence.WitnessSupported(t.TempDir()) {
					t.Skip("the temporary directory is not on a local file system")
				}
			}
			adminOrigin := "http://admin.test"
			if adminAddr != "" {
				adminOrigin = "http://shop.test:8443"
			}
			addr := freeAddr(t)
			payments := freeAddr(t)
			log, err := os.CreateTemp(t.TempDir(), "runtime")
			if err != nil {
				t.Fatal(err)
			}
			defer log.Close()
			cmd := exec.Command(os.Args[0], "serve")
			cmd.Env = []string{
				rendererEnv(t),
				"PATH=" + os.Getenv("PATH"),
				"MERQA_ROLE=" + mode,
				"LISTEN_ADDR=" + addr,
				"DRAIN_WAIT=500ms",
				"APP_ENV=development",
				"AUTO_MIGRATE=true",
				"MIGRATIONS_DIR=" + migrations,
				"DB_ROLES=payments=" + role,
				"POSTGRES_DSN=" + root.String(),
				"ASSETS_DIR=" + dir,
				"ADMIN_DIST_DIR=" + dir,
				"ASSETS_BASE_URL=http://assets.test",
				"PREVIEW_ORIGIN=http://{token}.preview.test",
				"STOREFRONT_ORIGIN=http://{handle}.store.test",
				"ADMIN_ORIGIN=" + adminOrigin,
				"MERQA_ADMIN_HOSTS=" + adminHosts,
				"MERQA_ADMIN_LISTEN_ADDR=" + adminAddr,
				"MERQA_STOREFRONT_HOSTS=shop.test",
				"PREVIEW_DOMAIN=preview.test",
				"SEALING_KEY=" + private.Encode(),
				"STOREFRONT_SEALING_PUBLIC_KEY=" + private.Public().Encode(),
				"PAYMENTS_POSTGRES_DSN=" + payment.String(),
				"PAYMENTS_DB_ROLE=" + role,
				"PAYMENTS_SEALING_KEY=" + payKey.Encode(),
				"PAYMENTS_LISTEN=" + payments,
			}
			previewAddr := ""
			if name == "admin port" {
				previewAddr = freeAddr(t)
				cmd.Env = append(cmd.Env, "PREVIEW_DOMAIN=", "PREVIEW_ORIGIN=http://shop.test:9443", "MERQA_PREVIEW_LISTEN_ADDR="+previewAddr)
			}
			metrics := freeAddr(t)
			if name == "all" || name == "payment takeover" {
				cmd.Env = append(cmd.Env, "METRICS_ADDR="+metrics, "MERQA_HOST_EDGE_TOKEN=secret")
			}
			if name == "killed restart" {
				cmd.Env = append(cmd.Env, "MERQA_LEASE_DIR="+filepath.Join(t.TempDir(), "run"))
			}
			if name == "web" {
				for _, tc := range []struct {
					expected string
					code     int
				}{{"invalid", 2}, {uuid.NewString(), 3}} {
					check := exec.CommandContext(t.Context(), os.Args[0], "serve")
					check.Env = append(append([]string{}, cmd.Env...), "MERQA_STORE_ID="+tc.expected, "AUTO_MIGRATE=false")
					err := check.Run()
					exit, ok := err.(*exec.ExitError)
					if !ok || exit.ExitCode() != tc.code {
						t.Fatalf("startup with expected identity %q: %v, want exit %d", tc.expected, err, tc.code)
					}
				}
			}
			cmd.Stdout = log
			cmd.Stderr = log
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			done := make(chan struct{})
			var exited error
			go func() { exited = cmd.Wait(); close(done) }()
			defer func() {
				_ = cmd.Process.Kill()
				<-done
				if t.Failed() {
					b, _ := os.ReadFile(log.Name())
					t.Log(string(b))
				}
			}()
			client := &http.Client{Timeout: 2 * time.Second}
			status := func(addr, path string) int {
				resp, err := client.Get("http://" + addr + path)
				if err != nil {
					return 0
				}
				defer resp.Body.Close()
				return resp.StatusCode
			}
			until := func(want int, timeout time.Duration) {
				t.Helper()
				deadline := time.Now().Add(timeout)
				for time.Now().Before(deadline) {
					if status(addr, "/readyz") == want {
						return
					}
					select {
					case <-done:
						t.Fatalf("runtime exited: %v", exited)
					case <-time.After(5 * time.Millisecond):
					}
				}
				t.Fatalf("readyz never reached %d", want)
			}
			until(200, 20*time.Second)
			if got := status(addr, "/healthz"); got != 204 {
				t.Fatal(got)
			}
			if name == "killed restart" {
				// Observation O-4: an instance killed outright (out of memory) cannot release its lease.
				// Its restart on the same machine must not wait the two minutes out.
				db, err := pgxpool.New(t.Context(), root.String())
				if err != nil {
					t.Fatal(err)
				}
				defer db.Close()
				if err := cmd.Process.Kill(); err != nil {
					t.Fatal(err)
				}
				<-done
				killed := time.Now()
				var epoch int64
				var expires time.Time
				if err := db.QueryRow(t.Context(), `SELECT min(fence),min(expires_at) FROM runtime_lease`).Scan(&epoch, &expires); err != nil {
					t.Fatal(err)
				}
				if left := time.Until(expires); left < time.Minute {
					t.Fatalf("the killed instance's lease has only %v left: the test would not show a wait", left)
				}
				restart := exec.CommandContext(t.Context(), os.Args[0], "serve")
				restart.Env = cmd.Env
				restart.Stdout, restart.Stderr = log, log
				if err := restart.Start(); err != nil {
					t.Fatal(err)
				}
				defer func() { _ = restart.Process.Signal(syscall.SIGTERM); _ = restart.Wait() }()
				for deadline := time.Now().Add(30 * time.Second); status(addr, "/readyz") != 200; time.Sleep(10 * time.Millisecond) {
					if time.Now().After(deadline) {
						t.Fatal("the restarted instance did not serve within 30 seconds")
					}
				}
				t.Logf("kill to serving again: %v (lease had %v left)", time.Since(killed), expires.Sub(killed).Round(time.Second))
				var early bool
				var holders, next int64
				if err := db.QueryRow(t.Context(), `SELECT clock_timestamp()<$1, count(DISTINCT holder), min(fence) FROM runtime_lease`, expires).Scan(&early, &holders, &next); err != nil {
					t.Fatal(err)
				}
				if !early || holders != 2 || next != epoch+1 {
					t.Fatalf("early=%t holders=%d epoch %d -> %d", early, holders, epoch, next)
				}
				raw, err := os.ReadFile(log.Name())
				if err != nil {
					t.Fatal(err)
				}
				if n := bytes.Count(raw, []byte(`"msg":"runtime lease holder exited, taking over"`)); n != 2 {
					t.Fatalf("%d takeover log entries, want one per slot", n)
				}
				return
			}
			if name == "worker takeover" || name == "payment takeover" {
				db, err := pgxpool.New(t.Context(), root.String())
				if err != nil {
					t.Fatal(err)
				}
				defer db.Close()
				var epoch int64
				err = db.QueryRow(t.Context(), `UPDATE runtime_lease SET holder='successor', fence=fence+1,
                    expires_at=now()+interval '2 minutes' WHERE slot=$1 RETURNING fence-1`, mode).Scan(&epoch)
				if err != nil {
					t.Fatal(err)
				}
				// In the web case only the payment child reconnects, exercising child-to-parent status propagation.
				probeAddr, probePath, login := addr, "/readyz", db.Config().ConnConfig.User
				if mode == "web" {
					probeAddr, probePath, login = payments, "/internal/admin/wake", role
				}
				_, err = db.Exec(t.Context(), `SELECT pg_terminate_backend(pid) FROM pg_stat_activity
                    WHERE datname=current_database() AND application_name=$1 AND usename=$2`, "merqa:"+mode+":"+strconv.FormatInt(epoch, 10), login)
				if err != nil {
					t.Fatal(err)
				}
				deadline := time.After(10 * time.Second)
			probe:
				for {
					if mode == "web" {
						if resp, err := client.Post("http://"+probeAddr+probePath, "", nil); err == nil {
							resp.Body.Close()
						}
					} else {
						status(probeAddr, probePath)
					}
					select {
					case <-done:
						break probe
					case <-deadline:
						t.Fatal("superseded runtime kept serving")
					case <-time.After(10 * time.Millisecond):
					}
				}
				var exit *exec.ExitError
				if !errors.As(exited, &exit) || exit.ExitCode() != 6 {
					t.Errorf("takeover exit = %v, want 6", exited)
				}
				raw, err := os.ReadFile(log.Name())
				if err != nil {
					t.Fatal(err)
				}
				count := 0
				for _, line := range bytes.Split(raw, []byte("\n")) {
					var event struct {
						Msg, Slot string
						Epoch     int64
					}
					if json.Unmarshal(line, &event) == nil && event.Msg == "runtime lease lost, exiting" {
						count++
						if event.Slot != mode || event.Epoch != epoch {
							t.Errorf("wrong lost lease: %+v", event)
						}
					}
				}
				if count != 1 {
					t.Errorf("found %d lease loss logs, want one", count)
				}
				// A hot backup can contain a short-lived remaining lease.
				if _, err := db.Exec(t.Context(), "UPDATE runtime_lease SET expires_at=clock_timestamp()+interval '3 seconds' WHERE slot=$1", mode); err != nil {
					t.Fatal(err)
				}
				restart := exec.CommandContext(t.Context(), os.Args[0], "serve")
				restart.Env = cmd.Env
				restart.Stdout, restart.Stderr = log, log
				if err := restart.Start(); err != nil {
					t.Fatal(err)
				}
				defer func() { _ = restart.Process.Signal(syscall.SIGTERM); _ = restart.Wait() }()
				for _, want := range []int{503, 200} {
					deadline := time.Now().Add(8 * time.Second)
					for status(addr, "/readyz") != want {
						if time.Now().After(deadline) {
							t.Fatalf("restarted instance never reached %d", want)
						}
						time.Sleep(10 * time.Millisecond)
					}
					if name == "payment takeover" {
						req, _ := http.NewRequest("GET", "http://"+metrics+"/metrics", nil)
						req.Header.Set("Authorization", "Bearer secret")
						resp, err := client.Do(req)
						if err != nil {
							t.Fatal(err)
						}
						body, _ := io.ReadAll(resp.Body)
						resp.Body.Close()
						if !strings.Contains(string(body), "merqa_lease_held "+map[int]string{503: "0", 200: "1"}[want]+"\n") {
							t.Fatal(string(body))
						}
					}
					if want == 503 && status(addr, "/healthz") != 503 {
						t.Fatal("standby reported healthy")
					}
				}
				raw, err = os.ReadFile(log.Name())
				if err != nil {
					t.Fatal(err)
				}
				waits := 0
				for _, line := range bytes.Split(raw, []byte("\n")) {
					var event struct {
						Msg, Slot string
						Epoch     int64
					}
					if json.Unmarshal(line, &event) == nil && event.Msg == "waiting for runtime lease" {
						waits++
						if event.Slot != mode || event.Epoch != epoch+1 {
							t.Fatalf("wrong occupied lease: %+v", event)
						}
					}
				}
				if waits != 1 {
					t.Fatalf("got %d standby log entries, want one", waits)
				}
				return
			}
			// send asks the runtime as a browser on the given host would.
			listener := addr
			send := func(method, host, path string, header ...string) (int, http.Header, string) {
				t.Helper()
				req, err := http.NewRequest(method, "http://"+listener+path, strings.NewReader("{}"))
				if err != nil {
					t.Fatal(err)
				}
				req.Host = host
				req.Header.Set("Content-Type", "application/json")
				for i := 0; i+1 < len(header); i += 2 {
					req.Header.Set(header[i], header[i+1])
				}
				resp, err := client.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				defer resp.Body.Close()
				body, _ := io.ReadAll(resp.Body)
				return resp.StatusCode, resp.Header, string(body)
			}
			if previewAddr != "" {
				listener = previewAddr
				for _, path := range []string{"/api/storefront/v1/checkout", "/__preview/abc/api/storefront/v1/checkout/payment/resume"} {
					if code, _, body := send("POST", "shop.test:9443", path); code != 403 || !strings.Contains(body, "preview_read_only") {
						t.Fatalf("preview submission %d %q", code, body)
					}
				}
				if code, _, _ := send("GET", "shop.test:9443", "/__preview/abc/admin"); code != 404 {
					t.Fatalf("preview served Admin: %d", code)
				}
				if code, _, _ := send("GET", "shop.test:9443", "/__preview/expired/"); code != 410 {
					t.Fatalf("expired preview: %d", code)
				}
				listener = addr
			}
			if name == "all" {
				listener = metrics
				deadline := time.Now().Add(5 * time.Second)
				for {
					code, _, body := send("GET", "internal", "/metrics", "Authorization", "Bearer secret")
					if code != 200 {
						t.Fatalf("metrics status %d", code)
					}
					if strings.Contains(body, "merqa_media_bytes 0\n") &&
						strings.Contains(body, "merqa_media_updated_timestamp_seconds ") &&
						strings.Contains(body, "merqa_queue_updated_timestamp_seconds ") &&
						strings.Contains(body, "merqa_payment_pending 0\n") &&
						strings.Contains(body, "merqa_payment_reconciliation_findings 0\n") &&
						strings.Contains(body, "merqa_db_last_success_age_seconds ") &&
						strings.Contains(body, "merqa_lease_held 1\n") &&
						strings.Contains(body, `postgres="`) {
						break
					}
					if time.Now().After(deadline) {
						t.Fatalf("incomplete metrics: %s", body)
					}
					time.Sleep(10 * time.Millisecond)
				}
				listener = addr
				for _, host := range []string{"admin.test", "shop.test"} {
					if _, _, body := send("GET", host, "/metrics", "Authorization", "Bearer secret"); strings.Contains(body, "merqa_") {
						t.Fatalf("metrics leaked on %s", host)
					}
				}
				if status(payments, "/metrics") != 404 {
					t.Fatal("child still exposes metrics")
				}
			}
			if mode == "worker" {
				for _, host := range []string{"admin.test", "shop.test"} {
					if code, _, _ := send("GET", host, "/orders"); code != 404 {
						t.Fatalf("worker served %s: %d", host, code)
					}
				}
				if status(payments, "/healthz") != 0 {
					t.Fatal("worker exposed the payment service")
				}
			} else if adminAddr != "" {
				// The main listener serves the storefront alone, the Admin's listener the Admin alone.
				for _, path := range []string{"/admin/orders", "/api/v1/health", "/api/v1/account/sign-in"} {
					if code, _, _ := send("GET", "shop.test", path); code != 404 {
						t.Fatalf("main listener served %s: %d", path, code)
					}
				}
				listener = adminAddr
				for _, headers := range [][]string{
					{"Origin", "http://shop.test:8080", "Sec-Fetch-Site", "same-site"},
					{"Origin", "http://shop.test:8080"},
					{"Referer", "http://shop.test:8080/cart"},
					{},
				} {
					headers = append(headers, "Cookie", "merqa_session=session")
					code, _, body := send("POST", "shop.test:8443", "/api/v1/account/sign-out", headers...)
					if code != 403 || !strings.Contains(body, `"code":"cross_origin_request"`) {
						t.Errorf("fallback write with %v: %d %q", headers, code, body)
					}
				}
				if code, _, body := send("GET", "shop.test", "/store/1/orders"); code != 200 || body != "admin" {
					t.Fatalf("console: %d %q", code, body)
				}
				if code, _, _ := send("GET", "shop.test", "/api/v1/health"); code != 200 {
					t.Fatalf("admin api: %d", code)
				}
				if code, _, _ := send("GET", "evil.test", "/api/v1/health"); code != 421 {
					t.Fatalf("admin listener served another host: %d", code)
				}
				if status(adminAddr, "/readyz") != 200 {
					t.Fatal("admin listener is not ready")
				}
			} else {
				if status(payments, "/healthz") != 204 {
					t.Fatal("payment service unavailable")
				}
				// The Admin host serves the console and the Admin API; its sign-in answers there.
				if code, _, body := send("GET", "admin.test", "/store/1/orders"); code != 200 || body != "admin" {
					t.Fatalf("console: %d %q", code, body)
				}
				if code, _, _ := send("GET", "admin.test", "/api/v1/health"); code != 200 {
					t.Fatalf("admin api: %d", code)
				}
				if code, header, _ := send("POST", "admin.test", "/api/v1/account/sign-in"); code == 404 || code == 421 || header.Get("Set-Cookie") != "" {
					t.Fatalf("sign-in on the admin host: %d %q", code, header.Get("Set-Cookie"))
				}
				// It renders no storefront: the Storefront API is not mounted beside the Admin API.
				if code, _, _ := send("GET", "admin.test", "/api/storefront/v1/cart"); code != 404 {
					t.Fatalf("storefront api on the admin host: %d", code)
				}
				// A storefront page's script is another origin: its writes are refused and no response is shared with it.
				if code, header, body := send("POST", "admin.test", "/api/v1/account/sign-in", "Origin", "http://shop.test", "Sec-Fetch-Site", "same-site"); code != 403 || !strings.Contains(body, "cross_origin_request") || header.Get("Set-Cookie") != "" {
					t.Fatalf("storefront origin signed in: %d %s", code, body)
				}
				for _, method := range []string{"OPTIONS", "GET"} {
					if _, header, _ := send(method, "admin.test", "/api/v1/account", "Origin", "http://shop.test", "Access-Control-Request-Method", "GET", "Sec-Fetch-Site", "same-site"); header.Get("Access-Control-Allow-Origin") != "" || header.Get("Access-Control-Allow-Credentials") != "" {
						t.Fatalf("%s shared the admin api with the storefront origin: %v", method, header)
					}
				}
				// The storefront host mounts nothing of the Admin and never sets its cookies.
				for _, probe := range [][2]string{{"GET", "/admin"}, {"GET", "/admin/orders"}, {"GET", "/api/v1/health"}, {"POST", "/api/v1/account/sign-in"}, {"POST", "/api/v1/account/sign-up"}, {"GET", "/api/public/v1/products"}, {"GET", "/api/ops/apps"}} {
					if code, header, _ := send(probe[0], "shop.test", probe[1]); code != 404 || header.Get("Set-Cookie") != "" {
						t.Fatalf("storefront host served %s %s: %d %q", probe[0], probe[1], code, header.Get("Set-Cookie"))
					}
				}
				// It serves the storefront: the Storefront API answers, without any Admin cookie.
				code, header, _ := send("GET", "shop.test", "/api/storefront/v1/cart", "Cookie", "merqa_session=owner; __Host-merqa_session=owner")
				if code == 421 || code >= 500 || strings.Contains(strings.Join(header.Values("Set-Cookie"), ";"), "merqa_session") || strings.Contains(strings.Join(header.Values("Set-Cookie"), ";"), "merqa_enrollment") {
					t.Fatalf("storefront: %d %v", code, header)
				}
				// Every other host is refused before either surface.
				for _, host := range []string{"evil.test", "admin.test.evil.test", addr} {
					for _, path := range []string{"/", "/api/v1/health", "/store/1/orders"} {
						if code, header, _ := send("GET", host, path); code != 421 || header.Get("Set-Cookie") != "" {
							t.Fatalf("%s%s: %d", host, path, code)
						}
					}
				}
			}
			if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
				t.Fatal(err)
			}
			until(503, time.Second)
			if status(addr, "/healthz") != 204 || adminAddr != "" && status(adminAddr, "/healthz") != 204 {
				t.Fatal("listener stopped before drain")
			}
			select {
			case <-done:
				if exited != nil {
					t.Fatal(exited)
				}
			case <-time.After(15 * time.Second):
				t.Fatal("runtime did not drain")
			}
		})
	}
}

// The runtime is one main process and the payment boundary. Functions had a third process, started
// when FUNCTIONS_POSTGRES_DSN was set; that configuration no longer starts anything.
func TestServerStartsOnlyThePaymentsChild(t *testing.T) {
	owner := pgtest.Pool(t)
	id := strings.ReplaceAll(uuid.NewString(), "-", "")
	database, role := "merqa_server_"+id, "merqa_payment_"+id
	execSQL := func(q string) {
		t.Helper()
		if _, err := owner.Exec(context.Background(), q); err != nil {
			t.Fatal(err)
		}
	}
	execSQL("CREATE ROLE " + role + " LOGIN PASSWORD '" + id + "'")
	t.Cleanup(func() { execSQL("DROP ROLE " + role) })
	execSQL("CREATE DATABASE " + database + " TEMPLATE template0")
	t.Cleanup(func() { execSQL("DROP DATABASE " + database) })
	root, err := url.Parse(owner.Config().ConnString())
	if err != nil {
		t.Fatal(err)
	}
	root.Path = "/" + database
	payment := *root
	payment.User = url.UserPassword(role, id)
	query := payment.Query()
	query.Del("user")
	query.Del("password")
	payment.RawQuery = query.Encode()
	migrations, err := filepath.Abs("../../../../db/migrations")
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"migrate", "up"}, {"store", "init", "--id", uuid.NewString()}} {
		cmd := exec.Command(os.Args[0], args...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "POSTGRES_DSN=" + root.String(), "MIGRATIONS_DIR=" + migrations}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("prepare database: %s %v", out, err)
		}
	}
	private, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	payKey, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("admin"), 0644); err != nil {
		t.Fatal(err)
	}
	addr, payments, functions := freeAddr(t), freeAddr(t), freeAddr(t)
	log, err := os.CreateTemp(t.TempDir(), "runtime")
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	cmd := exec.Command(os.Args[0], "serve")
	cmd.Env = []string{
		rendererEnv(t),
		"PATH=" + os.Getenv("PATH"),
		"MERQA_ROLE=all",
		"LISTEN_ADDR=" + addr,
		"DRAIN_WAIT=100ms",
		"APP_ENV=development",
		"AUTO_MIGRATE=true",
		"MIGRATIONS_DIR=" + migrations,
		"DB_ROLES=payments=" + role,
		"POSTGRES_DSN=" + root.String(),
		"ASSETS_DIR=" + dir,
		"ADMIN_DIST_DIR=" + dir,
		"ASSETS_BASE_URL=http://assets.test",
		"PREVIEW_ORIGIN=http://{token}.preview.test",
		"STOREFRONT_ORIGIN=http://{handle}.store.test",
		"ADMIN_ORIGIN=http://admin.test",
		"MERQA_ADMIN_HOSTS=admin.test",
		"MERQA_STOREFRONT_HOSTS=shop.test",
		"PREVIEW_DOMAIN=preview.test",
		"SEALING_KEY=" + private.Encode(),
		"STOREFRONT_SEALING_PUBLIC_KEY=" + private.Public().Encode(),
		"PAYMENTS_POSTGRES_DSN=" + payment.String(),
		"PAYMENTS_DB_ROLE=" + role,
		"PAYMENTS_SEALING_KEY=" + payKey.Encode(),
		"PAYMENTS_LISTEN=" + payments,
		// What used to start the Functions executor beside the payment boundary.
		"FUNCTIONS_POSTGRES_DSN=" + root.String(),
		"FUNCTIONS_ARTIFACT_DIR=" + t.TempDir(),
		"FUNCTIONS_KEY=" + strings.Repeat("k", 32),
		"FUNCTIONS_LISTEN=" + functions,
	}
	cmd.Stdout = log
	cmd.Stderr = log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	defer func() {
		// Let the runtime drain the payments child before dropping its database.
		_ = cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-done:
		case <-time.After(15 * time.Second):
			_ = cmd.Process.Kill()
			<-done
			t.Error("runtime did not drain")
		}
		if t.Failed() {
			b, _ := os.ReadFile(log.Name())
			t.Log(string(b))
		}
	}()
	client := &http.Client{Timeout: 2 * time.Second}
	status := func(addr, path string) int {
		resp, err := client.Get("http://" + addr + path)
		if err != nil {
			return 0
		}
		defer resp.Body.Close()
		return resp.StatusCode
	}
	deadline := time.Now().Add(20 * time.Second)
	for status(addr, "/readyz") != 200 {
		select {
		case <-done:
			t.Fatal("runtime exited before it was ready")
		case <-time.After(5 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			t.Fatal("readyz never reached 200")
		}
	}
	// children are the processes whose parent is the runtime, by the first argument each was started with.
	children := func() []string {
		t.Helper()
		if runtime.GOOS == "darwin" {
			raw, err := exec.Command("ps", "-axww", "-o", "ppid=,command=").Output()
			if err != nil {
				t.Fatal(err)
			}
			var out []string
			for _, line := range strings.Split(string(raw), "\n") {
				fields := strings.Fields(line)
				if len(fields) < 3 || fields[0] != strconv.Itoa(cmd.Process.Pid) {
					continue
				}
				out = append(out, fields[2])
			}
			return out
		}
		entries, err := os.ReadDir("/proc")
		if err != nil {
			t.Skip("no /proc to list child processes from")
		}
		var out []string
		for _, e := range entries {
			stat, err := os.ReadFile(filepath.Join("/proc", e.Name(), "stat"))
			if err != nil {
				continue
			}
			// pid (comm) state ppid …; comm may itself contain spaces and parentheses.
			fields := strings.Fields(string(stat[bytes.LastIndexByte(stat, ')')+1:]))
			if len(fields) < 2 || fields[1] != strconv.Itoa(cmd.Process.Pid) {
				continue
			}
			raw, err := os.ReadFile(filepath.Join("/proc", e.Name(), "cmdline"))
			if err != nil {
				continue
			}
			args := strings.Split(strings.TrimRight(string(raw), "\x00"), "\x00")
			if len(args) < 2 {
				continue // exited, or not yet executed
			}
			out = append(out, args[1])
		}
		return out
	}
	paymentChildren := 0
	for _, arg := range children() {
		switch {
		case arg == "payments":
			paymentChildren++
		case renderworker.IsWorker([]string{arg}):
		default:
			t.Fatalf("the runtime started a %q child process", arg)
		}
	}
	if paymentChildren != 1 {
		t.Fatalf("payment children: %d", paymentChildren)
	}
	if status(payments, "/healthz") == 0 {
		t.Fatal("the payment boundary is not listening")
	}
	if got := status(functions, "/healthz"); got != 0 {
		t.Fatalf("something answers on the Functions executor's address: %d", got)
	}
}

func freeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}
