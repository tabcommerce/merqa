package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	ledger "tabcommerce.io/api/internal/modules/paymentledger"
	"tabcommerce.io/api/testdata/nativeorder"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/pgtest/roletest"
	"tabcommerce.io/platform/sealedbox"
)

func TestPaymentsProcess(t *testing.T) {
	db := pgtest.Pool(t)
	ctx := t.Context()
	pgtest.Store(t, db)
	// The child checks its privileges across the whole database, and this test commits and
	// revokes grants on the shared ledger tables while it runs.
	roletest.ExclusiveGrants(t, db)
	name := "merqa_payments_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	role := pgx.Identifier{name}.Sanitize()
	fixture := pgx.Identifier{name, "private_fixture"}.Sanitize()
	password := uuid.NewString()
	execSQL := func(ctx context.Context, sql string) {
		t.Helper()
		if _, err := db.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	execSQL(ctx, "CREATE ROLE "+role+" LOGIN PASSWORD '"+password+"'")
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		execSQL(ctx, "DROP SCHEMA IF EXISTS "+role+" CASCADE")
		execSQL(ctx, "DROP OWNED BY "+role)
		execSQL(ctx, "DROP ROLE "+role)
	})
	execSQL(ctx, "CREATE SCHEMA "+role)
	execSQL(ctx, "CREATE TABLE "+fixture+" (private_value text)")
	execSQL(ctx, "GRANT USAGE ON SCHEMA "+role+" TO "+role)
	dsn, err := url.Parse(db.Config().ConnString())
	if err != nil {
		t.Fatal("cannot parse pgtest connection URL")
	}
	dsn.User = url.UserPassword(name, password)
	query := dsn.Query()
	query.Del("user")
	query.Del("password")
	dsn.RawQuery = query.Encode()
	child, err := pgx.ParseConfig(dsn.String())
	parent := db.Config().ConnConfig
	if err != nil || child.Database != parent.Database || child.Host != parent.Host || child.Port != parent.Port {
		t.Fatal("independent login doesn't target pgtest")
	}
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	env := map[string]string{
		"PAYMENTS_POSTGRES_DSN": dsn.String(),
		"PAYMENTS_DB_ROLE":      name,
		"PAYMENTS_SEALING_KEY":  key.Encode(),
		"PAYMENTS_LISTEN":       "127.0.0.1:0",
	}
	command := func(t *testing.T, override map[string]string) *exec.Cmd {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		t.Cleanup(cancel)
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestPaymentsProcessChild$")
		// Do not inherit API configuration, pgx defaults or any real credentials.
		cmd.Env = []string{"MERQA_PAYMENTS_TEST_CHILD=1"}
		for k, v := range env {
			if val, ok := override[k]; ok {
				v = val
			}
			cmd.Env = append(cmd.Env, k+"="+v)
		}
		for k, v := range override {
			if _, ok := env[k]; !ok {
				cmd.Env = append(cmd.Env, k+"="+v)
			}
		}
		return cmd
	}
	refuses := func(t *testing.T, override map[string]string, diagnostic string) {
		t.Helper()
		output, err := command(t, override).CombinedOutput()
		exit, ok := err.(*exec.ExitError)
		if !ok || exit.ExitCode() != 1 || bytes.Contains(output, []byte("http server listening")) || !bytes.Contains(output, []byte(diagnostic)) {
			t.Fatalf("expected %q and exit 1 before binding; exit=%v, output=%s", diagnostic, err, redactPaymentTestOutput(output, password, key.Encode()))
		}
		if bytes.Contains(output, []byte(password)) || bytes.Contains(output, []byte(key.Encode())) || bytes.Contains(output, []byte("synthetic-invalid-credential")) {
			t.Fatal("startup error disclosed credential material")
		}
		t.Logf("refused before listening: %s", diagnostic)
	}
	for _, tc := range []struct {
		name, diagnostic string
		override         map[string]string
	}{
		{"missing dedicated DSN", "PAYMENTS_POSTGRES_DSN is required", map[string]string{"PAYMENTS_POSTGRES_DSN": "", "POSTGRES_DSN": dsn.String()}},
		{"missing role", "PAYMENTS_DB_ROLE is required", map[string]string{"PAYMENTS_DB_ROLE": ""}},
		{"missing key", "PAYMENTS_SEALING_KEY is required", map[string]string{"PAYMENTS_SEALING_KEY": ""}},
		{"malformed key", "invalid PAYMENTS_SEALING_KEY", map[string]string{"PAYMENTS_SEALING_KEY": "synthetic-invalid-credential"}},
		{"malformed DSN", "invalid PAYMENTS_POSTGRES_DSN", map[string]string{"PAYMENTS_POSTGRES_DSN": "postgres://user:synthetic-invalid-credential@127.0.0.1:abc/"}},
		{"shared sealing key", "SEALING_KEY must not be present", map[string]string{"SEALING_KEY": key.Encode()}},
		{"Admin private key", "Admin signing seed must not be present", map[string]string{"ADMIN_PAYMENTS_SIGNING_SEED": "synthetic-invalid-credential"}},
		{"malformed Admin public key", "invalid PAYMENTS_ADMIN_VERIFY_KEY", map[string]string{"PAYMENTS_ADMIN_VERIFY_KEY": "synthetic-invalid-credential"}},
		{"incorrect login", "does not match PAYMENTS_DB_ROLE", map[string]string{"PAYMENTS_DB_ROLE": "some_other_login"}},
		{"bad pool size", "PAYMENTS_POSTGRES_MAX_CONNS", map[string]string{"PAYMENTS_POSTGRES_MAX_CONNS": "0"}},
		{"over pool budget", "payments pool must have 1 or 2 connections", map[string]string{"PAYMENTS_POSTGRES_MAX_CONNS": "3"}},
		{"bad test switch", "PAYMENTS_TEST_ADAPTER must be true or false", map[string]string{"PAYMENTS_TEST_ADAPTER": "live"}},
		{"public listener", "PAYMENTS_LISTEN must be a loopback address", map[string]string{"PAYMENTS_LISTEN": "0.0.0.0:0", "PAYMENTS_TEST_ADAPTER": "true"}},
	} {
		t.Run(tc.name, func(t *testing.T) { refuses(t, tc.override, tc.diagnostic) })
	}
	t.Run("database denies login", func(t *testing.T) {
		execSQL(ctx, "ALTER ROLE "+role+" NOLOGIN")
		defer execSQL(ctx, "ALTER ROLE "+role+" LOGIN")
		refuses(t, nil, "cannot connect with PAYMENTS_POSTGRES_DSN")
	})
	script := roletest.Script(t, "../../../../db/roles/payments.sql", "public", name)
	execSQL(ctx, script)
	t.Run("missing ledger grant", func(t *testing.T) {
		execSQL(ctx, "REVOKE INSERT(actor_id) ON commerce.payment_refunds FROM "+role)
		defer execSQL(ctx, script)
		refuses(t, nil, "payment database role")
	})
	t.Run("owner role", func(t *testing.T) {
		execSQL(ctx, "ALTER SCHEMA "+role+" OWNER TO "+role)
		defer execSQL(ctx, "ALTER SCHEMA "+role+" OWNER TO CURRENT_USER")
		refuses(t, nil, "database role has elevated or non-payment privileges")
	})
	t.Run("role membership", func(t *testing.T) {
		execSQL(ctx, "GRANT pg_read_all_data TO "+role+" WITH INHERIT FALSE, SET FALSE")
		defer execSQL(ctx, "REVOKE pg_read_all_data FROM "+role)
		refuses(t, nil, "database role has elevated or non-payment privileges")
	})
	t.Run("explicit column grant", func(t *testing.T) {
		execSQL(ctx, "GRANT SELECT (private_value) ON "+fixture+" TO "+role)
		defer execSQL(ctx, "REVOKE SELECT (private_value) ON "+fixture+" FROM "+role)
		refuses(t, nil, "database role has elevated or non-payment privileges")
	})
	t.Run("PUBLIC table grant", func(t *testing.T) {
		execSQL(ctx, "GRANT DELETE ON "+fixture+" TO PUBLIC")
		defer execSQL(ctx, "REVOKE DELETE ON "+fixture+" FROM PUBLIC")
		refuses(t, nil, "database role has elevated or non-payment privileges")
	})
	for _, grant := range []string{"UPDATE(captured_minor) ON commerce.payment_captures", "SELECT ON commerce.payment_refunds"} {
		t.Run(grant, func(t *testing.T) {
			execSQL(ctx, "GRANT "+grant+" TO "+role)
			defer func() { execSQL(ctx, "REVOKE "+grant+" FROM "+role); execSQL(ctx, script) }()
			refuses(t, nil, "payment database role")
		})
	}
	for _, enabled := range []bool{false, true} {
		t.Run("test_adapter="+strconv.FormatBool(enabled), func(t *testing.T) {
			public, key, err := ed25519.GenerateKey(nil)
			if err != nil {
				t.Fatal(err)
			}
			override := map[string]string{"PAYMENTS_ADMIN_VERIFY_KEY": base64.StdEncoding.EncodeToString(public)}
			if enabled { // Leave unset for the default-deny case.
				override = map[string]string{"PAYMENTS_TEST_ADAPTER": "true", "PAYMENTS_POSTGRES_MAX_CONNS": "2"}
			}
			checkRunningPaymentProcess(t, db, command(t, override), enabled, base64.StdEncoding.EncodeToString(key.Seed()))
		})
	}
}

func TestPaymentsProcessChild(t *testing.T) {
	if os.Getenv("MERQA_PAYMENTS_TEST_CHILD") != "1" {
		t.Skip("subprocess only")
	}
	main()
}

func redactPaymentTestOutput(output []byte, secrets ...string) string {
	result := string(output)
	for _, secret := range append(secrets, "synthetic-invalid-credential") {
		result = strings.ReplaceAll(result, secret, "[redacted]")
	}
	return result
}

func checkRunningPaymentProcess(t *testing.T, db *pgxpool.Pool, cmd *exec.Cmd, enabled bool, adminSeed string) {
	t.Helper()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = cmd.Stdout // one stream: the child's reason for stopping is read below
	var output strings.Builder
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()
	logs := bufio.NewScanner(stdout)
	var base string
	for logs.Scan() {
		output.WriteString(logs.Text() + "\n")
		var entry struct{ Msg, Address string }
		if json.Unmarshal(logs.Bytes(), &entry) == nil && entry.Msg == "http server listening" {
			base = "http://" + entry.Address
			break
		}
	}
	if base == "" {
		// The child's output never carries the DSN, password or keys (see refuses).
		t.Fatalf("restricted login never started the independent listener: %v: %s", cmd.Wait(), output.String())
	}
	client := &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{}}
	defer client.CloseIdleConnections()
	request := func(method, path, body string, want int) string {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, base+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != want {
			t.Fatalf("%s %s: status %d, want %d", method, path, res.StatusCode, want)
		}
		data, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	request(http.MethodGet, "/healthz", "", http.StatusNoContent)
	request(http.MethodPost, "/internal/jobs/refund-recheck", `{}`, http.StatusForbidden)
	if !enabled {
		request(http.MethodPost, ledger.AdminRefundPath, `{}`, http.StatusForbidden)
		admin, err := ledger.NewAdminClient(strings.TrimPrefix(base, "http://"), adminSeed)
		if err != nil {
			t.Fatal(err)
		}
		checkRefundWake(t, db, base, client, admin)
	} else {
		request(http.MethodPost, ledger.AdminRefundPath, `{}`, http.StatusNotFound)
	}
	if enabled {
		body := request(http.MethodGet, "/_test/observation", "", http.StatusOK)
		var observation struct {
			Mode, Reference, State string
			Amount                 struct {
				Minor    int64
				Currency string
			}
		}
		if err := json.Unmarshal([]byte(body), &observation); err != nil || observation.Mode != "test" || observation.Reference != "test_fixture" || observation.State != "captured" || observation.Amount.Minor != 125 || observation.Amount.Currency != "USD" {
			t.Fatalf("unexpected Test adapter observation: %q", body)
		}
	} else {
		request(http.MethodGet, "/_test/observation", "", http.StatusNotFound)
	}
	request(http.MethodPost, "/_test/observation", `{"mode":"live","provider":"stripe"}`, map[bool]int{true: http.StatusMethodNotAllowed, false: http.StatusNotFound}[enabled])
	request(http.MethodPost, "/api/payments/v1/charge", `{"mode":"live","provider":"stripe"}`, http.StatusNotFound)
	request(http.MethodGet, "/api/docs", "", http.StatusNotFound)
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	for logs.Scan() {
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("SIGTERM did not cleanly stop payments: %v", err)
	}
	if _, err := client.Get(base + "/healthz"); err == nil {
		t.Fatal("payments still reachable after SIGTERM")
	}
	t.Log("restricted login served health; live command and Admin route absent; SIGTERM stopped payments")
}

// The child receives no Admin/Jobs login. An accounting-only refund must not be
// acknowledged while its native projection is missing, even with a valid wake.
func checkRefundWake(t *testing.T, db *pgxpool.Pool, base string, client *http.Client, admin *ledger.AdminClient) {
	t.Helper()
	ctx := t.Context()
	r := ledger.RefundRequest{Store: pgtest.Store(t, db), Receipt: uuid.New(), Actor: uuid.New(), Command: uuid.New(), Currency: "EUR", ExternalReference: "returned", Lines: map[string]ledger.Allocation{"91": {Net: 240}}}
	if _, err := db.Exec(ctx, `INSERT INTO commerce.payment_captures(id,source,checkout_id,quote_revision,attempt_id,provider,mode,merchant,connection_generation,payment_reference,currency,captured_minor,woo_order_id,original_lines) VALUES($1,'source','purchase',1,1,'cod','test',$2,1,'paid','EUR',240,83,'{"91":{"net":240}}')`, r.Receipt, r.Store.String()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `UPDATE commerce.payment_captures SET order_version=5,currency_scale=2 WHERE id=$1`, r.Receipt); err != nil {
		t.Fatal(err)
	}
	nativeorder.At(t, db, r.Store, 83, 5)
	if b, err := admin.Refund(ctx, r); err != nil || b.Amount != 240 || b.State != "confirmed" {
		t.Fatalf("signed external refund on restricted payments login: %+v, %v", b, err)
	}
	var event uuid.UUID
	var digest string
	var hold bool
	lease := func(seconds int) string {
		secret := uuid.NewString()
		if err := db.QueryRow(ctx, `UPDATE commerce.payment_outbox SET state='working',job_id=coalesce(job_id,0)+1,due_at=now()+make_interval(secs=>$1),wake_hash=sha256(convert_to($2,'UTF8')) WHERE topic='payment.recheck' AND (hold_receipt IS NOT NULL)=$3 RETURNING event_id,digest`, seconds, secret, hold).Scan(&event, &digest); err != nil {
			t.Fatal(err)
		}
		return secret
	}
	var projection map[string]any
	var authorize bool
	send := func(store uuid.UUID, key, hash string, want int) string {
		ref := map[string]any{"event_id": event.String(), "store_id": store.String(), "digest": hash}
		if authorize {
			ref["authorize_hold_write"] = true
		}
		if projection != nil {
			if hold {
				ref["hold"] = projection
			} else {
				ref["projection"] = projection
			}
		}
		body, _ := json.Marshal(ref)
		req, err := http.NewRequestWithContext(ctx, "POST", base+"/internal/jobs/refund-recheck", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+key)
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != want {
			t.Fatalf("recheck status %d, want %d", res.StatusCode, want)
		}
		if want == http.StatusOK {
			var permit struct{ Policy, Wake string }
			if err := json.NewDecoder(res.Body).Decode(&permit); err != nil || permit.Policy != "post_original" || uuid.Validate(permit.Wake) != nil || permit.Wake == key {
				t.Fatal("expected a fresh wake granting the original hold write")
			}
			return permit.Wake
		}
		return ""
	}
	key := lease(-1)
	send(r.Store, key, digest, 403)
	key = lease(60)
	send(uuid.New(), key, digest, 403)
	send(r.Store, key, strings.Repeat("0", 64), 403)
	send(r.Store, uuid.NewString(), digest, 403)
	send(r.Store, key, digest, 503)
	send(r.Store, key, digest, 403)
	var attested bool
	stamp := func(want bool) {
		if err := db.QueryRow(ctx, `SELECT recheck_resolved FROM commerce.payment_outbox WHERE event_id=$1`, event).Scan(&attested); err != nil || attested != want {
			t.Fatalf("attested=%t want=%t: %v", attested, want, err)
		}
	}
	stamp(false)
	nativeorder.At(t, db, r.Store, 83, 6) // Jobs wrote the refund to the order.
	projection = map[string]any{"command_id": r.Command, "order_id": 83, "refund_id": 17, "version": 7, "observed_version": 6, "prior_refunds_sha256": "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"}
	key = lease(60)
	send(r.Store, key, digest, 503) // A witness cannot have observed less than the version it wrote.
	stamp(false)
	delete(projection, "prior_refunds_sha256")
	projection["version"] = 6
	projection["observed_version"] = 6
	key = lease(60)
	send(r.Store, key, digest, 503) // The old Jobs witness cannot attest the native refund history.
	stamp(false)
	projection["prior_refunds_sha256"] = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	key = lease(-1)
	send(r.Store, key, digest, 403)
	key = lease(60)
	send(r.Store, key, digest, 204)
	send(r.Store, key, digest, 403)
	stamp(true)
	var matches int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM commerce.payment_captures c JOIN commerce.payment_refunds r ON r.receipt_id=c.id WHERE c.order_version=6 AND r.state='projected' AND r.woo_refund_id=17`).Scan(&matches); err != nil || matches != 1 {
		t.Fatalf("projection not committed: %d %v", matches, err)
	}
	if _, err := db.Exec(ctx, `UPDATE commerce.payment_outbox SET state='done' WHERE event_id=$1 AND recheck_resolved`, event); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `UPDATE commerce.payment_captures SET disputes='{"dp_1":"open"}',dispute_revision=dispute_revision+1 WHERE id=$1`, r.Receipt); err != nil {
		t.Fatal(err)
	}
	hold, projection = true, nil
	key = lease(60)
	send(r.Store, key, digest, 503) // The hold takes the order's version 6 before Jobs writes it.
	send(r.Store, key, digest, 403)
	key = lease(60)
	authorize = true
	receiptWake := send(r.Store, key, digest, http.StatusOK)
	send(r.Store, key, digest, http.StatusForbidden)
	authorize = false
	nativeorder.At(t, db, r.Store, 83, 7) // Jobs wrote the hold to the order.
	projection = map[string]any{"command_id": event, "order_id": 83, "version": 7, "observed_version": 7, "hold_reasons": []string{"manual_review"}}
	key = receiptWake
	send(r.Store, key, digest, 503)
	stamp(false)
	projection["hold_reasons"] = []string{"dispute", "manual_review"}
	send(r.Store, key, digest, 403) // Even a rejected witness consumed the wake.
	key = lease(60)
	send(r.Store, key, digest, 204)
	send(r.Store, key, digest, 403)
	stamp(true)
	if err := db.QueryRow(ctx, `SELECT count(*) FROM commerce.payment_captures WHERE id=$1 AND order_version=7 AND woo_hold_reasons=ARRAY['dispute','manual_review']`, r.Receipt).Scan(&matches); err != nil || matches != 1 {
		t.Fatalf("hold not committed: %d %v", matches, err)
	}
}
