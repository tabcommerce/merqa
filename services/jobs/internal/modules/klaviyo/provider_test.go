package klaviyo

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/riverqueue/river"
	"tabcommerce.io/domain/platformevents"
	"tabcommerce.io/platform/pgtest/roletest"
)

func TestMockServerReceivesPlacedOrderAndProfile(t *testing.T) {
	for _, orderTopic := range []string{"order.created", "order.placed"} {
		t.Run(orderTopic, func(t *testing.T) { checkOrderAndProfile(t, orderTopic) })
	}
}

func checkOrderAndProfile(t *testing.T, orderTopic string) {
	t.Helper()
	s := fixture(t)
	ctx := t.Context()
	if _, err := s.DB.Exec(ctx, `
		UPDATE commerce.customers SET accepts_marketing=true;
		INSERT INTO commerce.orders(id,customer_id,total_amount,currency) VALUES(20,20,12.30,'EUR');
		INSERT INTO commerce.order_lines(id,order_id) VALUES(51,20),(52,20);
		INSERT INTO commerce.discounts(id,title,method,status,starts_at,definition) VALUES
		  (7,'Spring sale','code','active',now(),'{"version":1}'),
		  (8,'Loyalty','automatic','active',now(),'{"version":1}');
		INSERT INTO commerce.discount_codes(id,discount_id,code) VALUES(91,7,'SPRING');
		INSERT INTO commerce.discount_redemptions(discount_id,code_id,order_id,subject_id)
          SELECT d.id, d.code, 20, c.discount_subject_id FROM commerce.customers c
          CROSS JOIN (VALUES (7,91),(8,NULL)) d(id,code) WHERE c.id=20;
		INSERT INTO commerce.order_discount_allocations(order_line_id,discount_id,amount_minor) VALUES(52,8,90),(51,7,125),(52,7,175)`); err != nil {
		t.Fatal(err)
	}
	storefront := roletest.Committed(t, s.DB, "../../../../../db/roles/storefront.sql", "g6_discount_")
	_, err := storefront.Exec(ctx, "SELECT amount_minor FROM commerce.order_discount_allocations")
	var permission *pgconn.PgError
	if !errors.As(err, &permission) || permission.Code != "42501" {
		t.Fatalf("expected storefront allocation read to be denied, got %v", err)
	}
	type received struct {
		Body []byte
		Path string
		Data map[string]any
	}
	calls := make(chan received, 2)
	var orderCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.Header.Get("Authorization") != "Klaviyo-API-Key pk_test" || r.Header.Get("revision") != "2026-10-15" {
			t.Error("wrong credentials or protocol")
		}
		var payload struct {
			Data struct{ Attributes map[string]any }
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Error(err)
		}
		calls <- received{body, r.URL.Path, payload.Data.Attributes}
		if r.URL.Path == "/api/events" && orderCalls.Add(1) == 1 {
			w.WriteHeader(503)
			return
		}
		w.WriteHeader(202)
	}))
	defer server.Close()
	target, _ := url.Parse(server.URL)
	s.Client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "a.klaviyo.com" {
			t.Fatal("unexpected provider origin")
		}
		req := r.Clone(r.Context())
		req.URL.Host = target.Host
		req.URL.Scheme = target.Scheme
		return server.Client().Transport.RoundTrip(req)
	})
	for _, topic := range []string{orderTopic, "customer.updated"} {
		id := uuid.NewString()
		raw := strings.Replace(string(event(s, id)), "customer.updated", topic, 1)
		if topic == orderTopic {
			raw = strings.Replace(raw, `"kind":"customer"`, `"kind":"order"`, 1)
		}
		if topic == "order.created" {
			if err := pgx.BeginFunc(ctx, storefront, func(tx pgx.Tx) error { return platformevents.Publish(ctx, tx, topic, 0, 20) }); err != nil {
				t.Fatal(err)
			}
			if err := s.DB.QueryRow(ctx, `SELECT uuid,payload::text FROM watermill_platform_events WHERE payload->>'type'='order.created'`).Scan(&id, &raw); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.Consume(ctx, []byte(raw)); err != nil {
			t.Fatal(err)
		}
		job := &river.Job[Args]{Args: Args{id}}
		var original []byte
		if topic == orderTopic {
			if _, err := s.DB.Exec(ctx, "UPDATE commerce.discounts SET title='Renamed' WHERE id=7"); err != nil {
				t.Fatal(err)
			}
			var snooze *river.JobSnoozeError
			if err := s.Work(ctx, job); !errors.As(err, &snooze) {
				t.Fatalf("expected retry, got %v", err)
			}
			select {
			case first := <-calls:
				original = first.Body
			default:
				t.Fatal("missing initial order request")
			}
			if _, err := s.DB.Exec(ctx, `UPDATE commerce.order_discount_allocations SET amount_minor=1;
				UPDATE commerce.discount_codes SET code='EDITED';
				UPDATE klaviyo_deliveries SET next_attempt_at=now()`); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.Work(ctx, job); err != nil {
			t.Fatal(err)
		}
		select {
		case got := <-calls:
			if topic == orderTopic && (got.Path != "/api/events" || got.Data["value"] != 12.3 || got.Data["value_currency"] != "EUR" || got.Data["unique_id"] != id) {
				t.Fatalf("bad order %#v", got)
			}
			if topic == orderTopic {
				want := []any{
					map[string]any{"rule_id": 7.0, "rule_name": "Spring sale", "code": "SPRING", "amount_minor": 300.0},
					map[string]any{"rule_id": 8.0, "rule_name": "Loyalty", "code": nil, "amount_minor": 90.0},
				}
				props := got.Data["properties"].(map[string]any)
				if !reflect.DeepEqual(props["discount_allocations"], want) {
					t.Fatalf("discount_allocations = %#v; want %#v", props["discount_allocations"], want)
				}
				if !bytes.Equal(got.Body, original) {
					t.Fatalf("retry changed body: %s vs %s", got.Body, original)
				}
			}
			if topic == "customer.updated" && (got.Path != "/api/profile-import" || got.Data["email"] != "buyer@example.test" || len(got.Data) != 1) {
				t.Fatalf("bad profile %#v", got)
			}
		default:
			t.Fatalf("missing %s", topic)
		}
	}
}
