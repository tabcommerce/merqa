package publicapi_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/api/internal/modules/orders"
	platformhttp "tabcommerce.io/platform/http"
	"tabcommerce.io/platform/pgtest/roletest"
)

func readPublic[T any](t *testing.T, h *publicHarness, path, key string) T {
	t.Helper()
	w := h.call("GET", path, "", key)
	var v platformhttp.Envelope[T]
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &v) != nil {
		t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
	}
	return v.Data
}

type feedPage = platformhttp.Connection[struct {
	ID      int64     `json:"id"`
	Updated time.Time `json:"updated_at"`
	Status  string    `json:"status"`
}]

const firstWindow = "/orders?updated_after=2000-01-01T00:00:00Z&per_page=1"

func TestOrderCursorIsStableAndBound(t *testing.T) {
	s := shipmentHarness(t)
	key := s.token("orders.read")
	s.exec(`INSERT INTO commerce.orders(id,order_state,updated_at) SELECT i,'pending','2020-01-01 01:02:03.123456Z' FROM generate_series(1,3) i`)
	s.exec(`INSERT INTO commerce.orders(id,order_state,updated_at) VALUES(4,'checkout-draft','2019-01-01')`)
	p := readPublic[feedPage](t, s.publicHarness, firstWindow, key)
	if len(p.Nodes) != 1 || p.Nodes[0].ID != 1 || !p.PageInfo.HasNextPage {
		t.Fatalf("first: %+v", p)
	}
	cursor := p.PageInfo.EndCursor
	for range 2 {
		next := readPublic[feedPage](t, s.publicHarness, firstWindow+"&cursor="+cursor, key)
		if len(next.Nodes) != 1 || next.Nodes[0].ID != 2 || next.Nodes[0].Updated.Nanosecond() != 123456000 {
			t.Fatalf("resume: %+v", next)
		}
	}
	for _, path := range []string{firstWindow + "&cursor=" + cursor + "x", firstWindow + "&cursor=" + cursor + "&status=pending", strings.Replace(firstWindow, "2000", "2001", 1) + "&cursor=" + cursor, "/orders?updated_after=2999-01-01T00:00:00Z", firstWindow + "&page=2", firstWindow + "&q=test", "/orders?cursor=" + cursor, "/orders?updated_after=invalid"} {
		if w := s.call("GET", path, "", key); w.Code != 422 {
			t.Errorf("%s: %d", path, w.Code)
		}
	}
}

func TestOrderWindowMovesEditsToNextPoll(t *testing.T) {
	s := shipmentHarness(t)
	key := s.token("orders.read")
	s.exec(`INSERT INTO commerce.orders(id,order_state,updated_at) SELECT i,'pending','2020-01-01' FROM generate_series(1,3) i`)
	first := readPublic[feedPage](t, s.publicHarness, firstWindow, key)
	s.exec(`UPDATE commerce.orders SET order_state='processing',updated_at=now() WHERE id IN (1,2)`)
	last := readPublic[feedPage](t, s.publicHarness, firstWindow+"&cursor="+first.PageInfo.EndCursor, key)
	if len(last.Nodes) != 1 || last.Nodes[0].ID != 3 || last.PageInfo.HasNextPage {
		t.Fatalf("fixed upper: %+v", last)
	}
	next := readPublic[feedPage](t, s.publicHarness, "/orders?updated_after="+url.QueryEscape(last.PageInfo.EndCursor), key)
	if len(next.Nodes) != 2 || next.Nodes[0].ID != 1 || next.Nodes[1].ID != 2 || next.PageInfo.HasNextPage {
		t.Fatalf("next window: %+v", next)
	}
}

func TestSparseOrderWindowBoundsWork(t *testing.T) {
	s := shipmentHarness(t)
	key := s.token("orders.read")
	s.exec(`INSERT INTO commerce.orders(id,order_state,updated_at) SELECT i,'pending','2020-01-01' FROM generate_series(1,501) i`)
	s.exec(`UPDATE commerce.orders SET order_state='completed' WHERE id=501`)
	path := firstWindow + "&status=completed"
	page := readPublic[feedPage](t, s.publicHarness, path, key)
	if len(page.Nodes) != 0 || !page.PageInfo.HasNextPage {
		t.Fatalf("unbounded filtered scan: %+v", page)
	}
	for range 20 {
		if !page.PageInfo.HasNextPage {
			break
		}
		page = readPublic[feedPage](t, s.publicHarness, path+"&cursor="+page.PageInfo.EndCursor, key)
	}
	if len(page.Nodes) != 1 || page.Nodes[0].ID != 501 || page.PageInfo.HasNextPage {
		t.Fatalf("sparse resume: %+v", page)
	}
}

func TestOrderWindowWithLaggingAPIClock(t *testing.T) {
	s := shipmentHarness(t)
	now := time.Now().UTC().Add(-30 * time.Second).Truncate(time.Microsecond)
	reader := orders.New(orders.Deps{DB: s.db, Now: func() time.Time { return now }})
	w := orders.ChangeWindow{After: now.Add(-time.Hour), Size: 1}
	first, err := reader.Changes(t.Context(), w)
	if err != nil {
		t.Fatal(err)
	}
	// The new write took its timestamp from the API host, after the fence.
	s.exec(`INSERT INTO commerce.orders(id,order_state,updated_at) VALUES(505,'pending',$1)`, now)
	w.After = first.Through
	now = now.Add(time.Second)
	page, err := reader.Changes(t.Context(), w)
	if err != nil || len(page.Items) != 1 || page.Items[0].ID != 505 {
		t.Fatalf("clock skew hid a write: %+v %v", page, err)
	}
}

// Use a real login: pg_stat_activity.usesysid identifies the session
// user, not the current role selected by SET ROLE.
func windowLogin(t *testing.T, owner *pgxpool.Pool, grants string) *pgxpool.Pool {
	t.Helper()
	asRole := roletest.Committed(t, owner, "../../../../../../db/roles/"+grants+".sql", "merqa_window_")
	var name string
	if err := asRole.QueryRow(t.Context(), "SELECT current_user").Scan(&name); err != nil {
		t.Fatal(err)
	}
	cfg := asRole.Config()
	cfg.AfterConnect = nil
	cfg.ConnConfig.User = name
	cfg.ConnConfig.Password = uuid.NewString()
	if _, err := owner.Exec(t.Context(), "ALTER ROLE "+pgx.Identifier{name}.Sanitize()+" LOGIN PASSWORD '"+cfg.ConnConfig.Password+"'"); err != nil {
		t.Fatal(err)
	}
	db, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	var restricted bool
	if err := db.QueryRow(t.Context(), `SELECT current_user=session_user AND NOT rolsuper AND NOT pg_has_role('pg_read_all_stats','MEMBER') FROM pg_roles WHERE rolname=current_user`).Scan(&restricted); err != nil || !restricted {
		t.Fatalf("expected unprivileged %s login: %v", grants, err)
	}
	return db
}

func TestOrderWindowIgnoresReadOnlyLogin(t *testing.T) {
	s := shipmentHarness(t)
	api := windowLogin(t, s.db, "api")
	// This login can read order id/version but has no order DML grants.
	other := windowLogin(t, s.db, "payments")
	reader := orders.New(orders.Deps{DB: api})
	ctx := t.Context()
	tx, err := other.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT id,version FROM commerce.orders`); err != nil {
		t.Fatal(err)
	}
	var loginVisible, startHidden, canWrite bool
	if err := api.QueryRow(ctx, `SELECT usesysid IS NOT NULL, xact_start IS NULL, has_any_column_privilege(usesysid,'commerce.orders','INSERT,UPDATE') FROM pg_stat_activity WHERE pid=$1`, tx.Conn().PgConn().PID()).Scan(&loginVisible, &startHidden, &canWrite); err != nil {
		t.Fatal(err)
	}
	t.Logf("other login visible=%v, transaction start hidden=%v, can write orders=%v", loginVisible, startHidden, canWrite)
	if !loginVisible || !startHidden || canWrite {
		t.Fatal("unexpected visibility or order grants")
	}
	w := orders.ChangeWindow{After: time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC), Size: 1}
	for _, id := range []int64{501, 502} {
		s.exec(`INSERT INTO commerce.orders(id,order_state) VALUES($1,'pending')`, id)
		page, err := reader.Changes(ctx, w)
		if err != nil || len(page.Items) != 1 || page.Items[0].ID != id {
			t.Fatalf("read-only login held back %d: %+v %v", id, page, err)
		}
		w.After = page.Through
	}
}

func TestOrderWindowRespectsSetRoleAndColumnGrants(t *testing.T) {
	s := shipmentHarness(t)
	api := windowLogin(t, s.db, "api")
	other := windowLogin(t, s.db, "payments")
	// The login cannot write directly, but can switch to a role with only
	// column-level UPDATE. Do not ignore its transaction before SET ROLE.
	writer := roletest.Committed(t, s.db, "../../../../../../db/roles/payments.sql", "merqa_column_")
	var name string
	ctx := t.Context()
	if err := writer.QueryRow(ctx, "SELECT current_user").Scan(&name); err != nil {
		t.Fatal(err)
	}
	role := pgx.Identifier{name}.Sanitize()
	s.exec("GRANT UPDATE(order_state,updated_at) ON commerce.orders TO " + role)
	s.exec("GRANT " + role + " TO " + pgx.Identifier{other.Config().ConnConfig.User}.Sanitize() + " WITH INHERIT FALSE, SET TRUE")
	s.exec(`INSERT INTO commerce.orders(id,order_state) VALUES(505,'pending')`)
	tx, err := other.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	reader := orders.New(orders.Deps{DB: api})
	w := orders.ChangeWindow{After: time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC), Size: 1}
	_, err = reader.Changes(ctx, w)
	var refusal *orders.Refusal
	if !errors.As(err, &refusal) || refusal.Status != 503 {
		t.Fatalf("expected 503 before role switch, got %v", err)
	}
	if _, err := tx.Exec(ctx, "SET LOCAL ROLE "+role); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE commerce.orders SET order_state='processing',updated_at=now() WHERE id=505`); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	page, err := reader.Changes(ctx, w)
	if err != nil || len(page.Items) != 1 || page.Items[0].Status != "processing" {
		t.Fatalf("after role switch: %+v %v", page, err)
	}
}

// A fresh storeexit.WriteBundle snapshot uses REPEATABLE READ READ WRITE.
// The Jobs login can change orders even if it is only exporting right now.
// Also cover re-export under a shared login and a privileged read-only dump.
func TestOrderWindowCatchesUpAfterExport(t *testing.T) {
	for _, kind := range []string{"jobs", "same-login", "owner-read-only"} {
		t.Run(kind, func(t *testing.T) {
			s := shipmentHarness(t)
			api := windowLogin(t, s.db, "api")
			reader := orders.New(orders.Deps{DB: api})
			ctx := t.Context()
			w := orders.ChangeWindow{After: time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC), Size: 2}
			before, err := reader.Changes(ctx, w)
			if err != nil {
				t.Fatal(err)
			}
			w.After = before.Through
			exporter := api
			opts := pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}
			switch kind {
			case "jobs":
				exporter = windowLogin(t, s.db, "jobs")
				opts.AccessMode = pgx.ReadWrite
			case "owner-read-only":
				exporter = s.db
			}
			tx, err := exporter.BeginTx(ctx, opts)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback(ctx)
			var cutoff time.Time
			if err := tx.QueryRow(ctx, `SELECT transaction_timestamp()`).Scan(&cutoff); err != nil {
				t.Fatal(err)
			}
			if _, err := tx.Exec(ctx, `SELECT id,version FROM commerce.orders`); err != nil {
				t.Fatal(err)
			}
			s.exec(`INSERT INTO commerce.orders(id,order_state) VALUES(601,'pending'),(602,'processing')`)
			during, err := reader.Changes(ctx, w)
			if kind == "same-login" {
				if err != nil || len(during.Items) != 0 || !during.Through.Before(cutoff) || during.Through.Before(w.After) {
					t.Fatalf("visible export: %+v %v", during, err)
				}
				w.After = during.Through
			} else {
				var refusal *orders.Refusal
				if !errors.As(err, &refusal) || refusal.Status != 503 || !during.Through.IsZero() {
					t.Fatalf("hidden export: %+v %v", during, err)
				}
			}
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			page, err := reader.Changes(ctx, w)
			if err != nil || len(page.Items) != 2 || page.Items[0].ID != 601 || page.Items[1].ID != 602 {
				t.Fatalf("after export: %+v %v", page, err)
			}
			w.After = page.Through
			next, err := reader.Changes(ctx, w)
			if err != nil || len(next.Items) != 0 {
				t.Fatalf("duplicate after export: %+v %v", next, err)
			}
		})
	}
}

func TestOrderWindowWithHiddenTransactionStart(t *testing.T) {
	s := shipmentHarness(t)
	db := windowLogin(t, s.db, "api")
	reader := orders.New(orders.Deps{DB: db})
	w := orders.ChangeWindow{After: time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC), Size: 1}
	tx, err := s.db.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(t.Context())
	if _, err = tx.Exec(t.Context(), `INSERT INTO commerce.orders(id,order_state) VALUES(505,'pending')`); err != nil {
		t.Fatal(err)
	}
	_, err = reader.Changes(t.Context(), w)
	var rejection *orders.Refusal
	if !errors.As(err, &rejection) || rejection.Status != 503 {
		t.Fatalf("expected a retry for an unobservable transaction, got %v", err)
	}
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	page, err := reader.Changes(t.Context(), w)
	if err != nil || len(page.Items) != 1 || page.Items[0].ID != 505 {
		t.Fatalf("retry: %+v %v", page, err)
	}
}

func TestIncrementalOrdersUnderConcurrentWrites(t *testing.T) {
	s := shipmentHarness(t)
	ctx := t.Context()
	key := s.token("orders.read")
	line := orders.ManualLine{ProductID: s.cap, Quantity: 2}
	pay, _ := s.order(line)
	edit, _ := s.order(line)
	s.exec(`INSERT INTO commerce.orders(order_state,updated_at) SELECT 'pending','2020-01-01' FROM generate_series(1,8)`)
	tx, err := s.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	var longID int64
	var started time.Time
	if err = tx.QueryRow(ctx, `INSERT INTO commerce.orders(order_state) VALUES('pending') RETURNING id,updated_at`).Scan(&longID, &started); err != nil {
		t.Fatal(err)
	}
	// The open transaction predates the read and remains uncommitted across the entire first window.
	seen := map[string]bool{}
	drain := func(start string) time.Time {
		path := start
		for range 40 {
			p := readPublic[feedPage](t, s.publicHarness, path, key)
			for _, n := range p.Nodes {
				v := fmt.Sprintf("%d/%d", n.ID, n.Updated.UnixMicro())
				if seen[v] || n.Updated.IsZero() {
					t.Fatalf("duplicate or missing version %s", v)
				}
				seen[v] = true
			}
			if !p.PageInfo.HasNextPage {
				end, err := time.Parse(time.RFC3339Nano, p.PageInfo.EndCursor)
				if err != nil {
					t.Fatal(err)
				}
				return end
			}
			path = start + "&cursor=" + url.QueryEscape(p.PageInfo.EndCursor)
		}
		t.Fatal("no progress")
		return time.Time{}
	}
	done := make(chan error, 3)
	go func() {
		op, err := s.orders.Operations(ctx, s.store, pay)
		if err == nil {
			_, err = s.orders.Operate(ctx, s.actor, pay, "mark-paid", "", orders.OperationInput{Key: uuid.NewString(), ExpectedVersion: op.Version})
		}
		if err == nil {
			_, err = s.orders.Refund(ctx, s.actor, pay, orders.RefundInput{Amount: "3.00", IdempotencyKey: uuid.NewString()})
		}
		done <- err
	}()
	go func() { _, err := s.orders.SetStatus(ctx, s.actor, edit, "on-hold"); done <- err }()
	go func() {
		out, err := s.orders.SaveManual(ctx, s.actor, orders.ManualInput{Key: uuid.NewString(), Order: orders.ManualOrder{Status: "pending", Billing: parisian, Shipping: parisian, LineItems: []orders.ManualLine{line}}})
		if err == nil && out.Status != "saved" {
			err = fmt.Errorf("create: %s", out.Status)
		}
		done <- err
	}()
	end := drain(firstWindow)
	if !end.Before(started) {
		t.Fatalf("passed uncommitted order %d: %s >= %s", longID, end, started)
	}
	for range 3 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	drain("/orders?per_page=1&updated_after=" + url.QueryEscape(end.Format(time.RFC3339Nano)))
	rows, err := s.db.Query(ctx, `SELECT id,updated_at FROM commerce.orders`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var at time.Time
		if err := rows.Scan(&id, &at); err != nil {
			t.Fatal(err)
		}
		if !seen[fmt.Sprintf("%d/%d", id, at.UnixMicro())] {
			t.Errorf("missing %d at %s", id, at)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
}

func TestExistingOrderFieldsUnchanged(t *testing.T) {
	s := shipmentHarness(t)
	key := s.token("orders.read")
	s.exec(`INSERT INTO commerce.orders(id,order_state,created_at,updated_at,currency,total_amount,billing_address) VALUES(91,'processing','2020-01-01Z','2020-01-02Z','EUR',10.50,'{"first_name":"Ada","email":"a@example.test"}')`)
	old := readPublic[platformhttp.Connection[map[string]any]](t, s.publicHarness, "/orders", key)
	expected := `{"currency":"EUR","customer_email":"a@example.test","customer_name":"Ada","date_created":"2020-01-01T00:00:00","date_modified":"2020-01-02T00:00:00","id":91,"items_count":0,"number":"91","status":"processing","total":"10.50"}`
	if b, _ := json.Marshal(old.Nodes[0]); string(b) != expected {
		t.Errorf("summary: %s", b)
	}
}

func TestOrderTaxLinesSumToTotal(t *testing.T) {
	s := shipmentHarness(t)
	key := s.token("orders.read")
	// Each currency belongs to a separate order. A posted order's
	// original scale cannot be edited to simulate a different market.
	var id int64
	s.exec(`UPDATE commerce.products SET regular_price=8 WHERE id=$1`, s.cap)
	for _, tc := range []struct {
		currency  string
		decimals  int
		inclusive bool
		expected  string
	}{
		{"EUR", 2, true, `[{"name":"City","rate_id":4,"total":"1.00"},{"name":"VAT","rate_id":9,"total":"3.00"}]`},
		{"JPY", 0, false, `[{"name":"City","rate_id":4,"total":"1"},{"name":"VAT","rate_id":9,"total":"3"}]`},
	} {
		s.exec(`UPDATE commerce.store_settings SET currency=$1,price_decimals=$2`, tc.currency, tc.decimals)
		var lines []int64
		id, lines = s.order(orders.ManualLine{ProductID: s.cap, Quantity: 1})
		s.exec(`UPDATE commerce.order_lines SET variant_title='Blue / L', total_tax=3,taxes_by_rate='[{"rate_id":9,"name":"VAT","total":"2.00"},{"rate_id":4,"name":"City","total":"1.00"}]' WHERE id=$1`, lines[0])
		s.exec(`INSERT INTO commerce.order_shipping_lines(order_id,tax,taxes_by_rate) VALUES($1,1,'{"9":"1"}')`, id)
		s.exec(`UPDATE commerce.orders SET prices_include_tax=$2,tax_total=4,shipping_tax=1 WHERE id=$1`, id, tc.inclusive)
		d := readPublic[map[string]any](t, s.publicHarness, fmt.Sprintf("/orders/%d", id), key)
		b, _ := json.Marshal(d["tax_lines"])
		if string(b) != tc.expected || d["prices_include_tax"] != tc.inclusive || d["total_tax"] != fmt.Sprintf("%.*f", tc.decimals, 4.0) || d["line_items"].([]any)[0].(map[string]any)["name"] != "Cap - Blue / L" {
			t.Errorf("%s: %+v", tc.currency, d)
		}
	}
	s.exec(`UPDATE commerce.order_lines SET taxes_by_rate=NULL WHERE order_id=$1`, id)
	d := readPublic[map[string]any](t, s.publicHarness, fmt.Sprintf("/orders/%d", id), key)
	b, _ := json.Marshal(d["tax_lines"])
	if string(b) != `[{"name":"","rate_id":0,"total":"3"},{"name":"","rate_id":9,"total":"1"}]` {
		t.Errorf("missing rate snapshot: %s", b)
	}
}

func TestIncrementalOrdersUseTheIndex(t *testing.T) {
	s := shipmentHarness(t)
	key := s.token("orders.read")
	if w := s.call("GET", "/orders?updated_after=2020-01-01T00:00:00Z&per_page=101", "", key); w.Code != 422 {
		t.Fatalf("limit: %d", w.Code)
	}
	s.exec(`INSERT INTO commerce.orders(id,order_state,updated_at)
 SELECT i,'processing','2020-01-01'::timestamptz+i*interval '1 second' FROM generate_series(1,100000) i`)
	s.exec(`INSERT INTO commerce.order_lines(order_id,quantity) SELECT id,1 FROM commerce.orders`)
	s.exec("ANALYZE commerce.orders")
	s.exec("ANALYZE commerce.order_lines")
	explainRead(t, s.publicHarness, "erp_orders", "ERPIncrementalOrders", pgx.NamedArgs{"since": "2020-01-02T00:00:00Z", "last_id": 86400, "ceiling": "2020-01-03T00:00:00Z", "page_size": 101}, "orders_erp_modified", "order_lines_order")
	s.exec(`INSERT INTO commerce.order_refunds(order_id,amount) SELECT id,1 FROM commerce.orders`)
	s.exec("ANALYZE commerce.order_refunds")
	explainRead(t, s.publicHarness, "erp_orders", "ERPPostedRefunds", pgx.NamedArgs{"order_id": 86400, "last_id": 0, "page_size": 101}, "refund_header_order")
}

// Explain the production statement with native named bindings, including the
// projection subqueries. Do not disable sequential scans or force a plan.
func explainRead(t *testing.T, h *publicHarness, file, query string, args pgx.NamedArgs, indexes ...string) {
	t.Helper()
	raw, err := os.ReadFile("../../../persistence/postgres/queries/" + file + ".sql")
	if err != nil {
		t.Fatal(err)
	}
	_, tail, ok := strings.Cut(string(raw), "-- name: "+query+" :many\n")
	if !ok {
		t.Fatal(query)
	}
	sql, _, _ := strings.Cut(tail, ";")
	rows, err := h.db.Query(t.Context(), "EXPLAIN (ANALYZE,BUFFERS) "+sql, args)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	lines, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	plan := strings.Join(lines, "\n")
	t.Logf("%s\n%s", query, plan)
	for _, idx := range indexes {
		if !strings.Contains(plan, idx) {
			t.Errorf("missing index %s", idx)
		}
	}
	if strings.Contains(plan, "Seq Scan") {
		t.Error("unexpected sequential scan")
	}
}
