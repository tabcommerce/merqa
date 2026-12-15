package analytics

import (
	"os"
	"reflect"
	"testing"

	"github.com/google/uuid"
	"tabcommerce.io/platform/pgtest"
)

func TestFrozenSessionBatchMovesExactlyOnce(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	peer := pgtest.IsolatedPool(t)
	batch, late := uuid.New(), uuid.New()
	ctx := t.Context()
	_, err := db.Exec(ctx, `INSERT INTO session_buffer
 (bucket_start,channel,source,landing,device,country,sessions,cart_sessions,checkout_sessions,batch_id,claimed_at,deliver_to_pg)
 SELECT '2026-11-01T05:15Z','direct','',landing,'mobile','',n,c,k,b,CASE WHEN b IS NOT NULL THEN now() END,b IS NOT NULL FROM (VALUES
 ('/a',3,2,1,$1::uuid),('/b',4,1,0,$1),
 ('/a',2,0,1,$2::uuid),('/a',8,0,0,NULL)) f(landing,n,c,k,b)`, batch, late)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := peer.Exec(ctx, `INSERT INTO session_buffer(bucket_start,channel,source,landing,device,country,sessions,cart_sessions,checkout_sessions,batch_id,claimed_at,deliver_to_pg) VALUES('2026-11-01T05:15Z','direct','','/a','mobile','',99,10,5,$1,now(),true)`, batch); err != nil {
		t.Fatal(err)
	}
	// Exercise the Jobs statement itself. Its generated Go client is internal to Jobs.
	move, err := os.ReadFile("../../../../../services/jobs/internal/persistence/postgres/queries/analytics.sql")
	if err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, string(move), batch); err != nil {
		t.Fatal(err)
	}
	if err = tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		id           uuid.UUID
		acknowledged int64
	}{{batch, 1}, {batch, 0}, {late, 1}} {
		tag, err := db.Exec(ctx, string(move), step.id)
		if err != nil || tag.RowsAffected() != step.acknowledged {
			t.Fatalf("acknowledged %d batches, want %d, error %v", tag.RowsAffected(), step.acknowledged, err)
		}
	}
	days, err := New(Deps{DB: db}).SessionTraffic(ctx, store, "UTC", "2026-11-01", "2026-11-01")
	want := []TrafficDay{{Day: "2026-11-01", Totals: TrafficCounts{9, 3, 2}, Channels: []TrafficChannel{{"direct", TrafficCounts{9, 3, 2}}}}}
	if err != nil || !reflect.DeepEqual(days, want) {
		t.Fatalf("after retry and late batch: got %+v, want %+v, error %v", days, want, err)
	}
	var retained int
	err = db.QueryRow(ctx, `SELECT count(*) FROM session_buffer WHERE (batch_id IS NULL) OR (batch_id=$1)`, batch).Scan(&retained)
	if err != nil || retained != 1 {
		t.Fatalf("untouched open rows = %d, error %v", retained, err)
	}
	if err := peer.QueryRow(ctx, `SELECT count(*) FROM session_buffer WHERE batch_id=$1`, batch).Scan(&retained); err != nil || retained != 1 {
		t.Fatalf("peer batch rows: %d %v", retained, err)
	}
}

func TestSessionTrafficRecomputesShopDaysByChannel(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	other := pgtest.IsolatedPool(t)
	ctx := t.Context()
	// New York's 25-hour day: two distinct UTC buckets are both 01:15 local.
	if _, err := other.Exec(t.Context(), `INSERT INTO commerce.analytics_session_buckets
 (bucket_start,channel,sessions,cart_sessions,checkout_sessions) VALUES
 ('2026-11-01T06:15Z','email',300,200,100)`); err != nil {
		t.Fatal(err)
	}
	_, err := db.Exec(ctx, `INSERT INTO commerce.analytics_session_buckets
 (bucket_start,channel,sessions,cart_sessions,checkout_sessions) VALUES
 ('2026-11-01T03:45Z','email',100,0,0), ('2026-11-01T04:00Z','direct',1,0,0), ('2026-11-01T05:15Z','email',3,2,1), ('2026-11-01T06:15Z','email',4,0,2), ('2026-11-02T04:45Z','direct',0,1,2), ('2026-11-02T05:00Z','direct',200,0,0), ('2026-07-01T22:00Z','direct',6,0,0), ('2026-11-07T18:00Z','direct',90,0,0), ('2026-11-07T18:15Z','direct',7,0,0)`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(ctx, `INSERT INTO consent_daily(market,day,shown,accepted,rejected) VALUES ('us','2026-11-03',51,50,1)`)
	if err != nil {
		t.Fatal(err)
	}
	svc := New(Deps{DB: db})
	for _, tc := range []struct {
		zone, day string
		want      []TrafficDay
	}{
		{"America/New_York", "2026-11-01", []TrafficDay{{Day: "2026-11-01", Totals: TrafficCounts{8, 3, 5}, Channels: []TrafficChannel{{"direct", TrafficCounts{1, 1, 2}}, {"email", TrafficCounts{7, 2, 3}}}}}},
		{"+05:45", "2026-11-08", []TrafficDay{{Day: "2026-11-08", Totals: TrafficCounts{7, 0, 0}, Channels: []TrafficChannel{{"direct", TrafficCounts{7, 0, 0}}}}}},
		{"CET", "2026-07-02", []TrafficDay{{Day: "2026-07-02", Totals: TrafficCounts{6, 0, 0}, Channels: []TrafficChannel{{"direct", TrafficCounts{6, 0, 0}}}}}}, // IANA zone observes summer time; a fixed SQL abbreviation does not
		{"UTC", "2026-11-03", []TrafficDay{}}, // consent-only day is not a visit
	} {
		t.Run(tc.zone, func(t *testing.T) {
			got, err := svc.SessionTraffic(ctx, store, tc.zone, tc.day, tc.day)
			if err != nil || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %+v, want %+v, err %v", got, tc.want, err)
			}
		})
	}
	for _, zone := range []string{"", "unavailable", "Local", "+05:70"} {
		if _, err := svc.SessionTraffic(ctx, store, zone, "2026-11-01", "2026-11-01"); err == nil {
			t.Errorf("accepted invalid shop zone %q", zone)
		}
	}
	for _, dates := range [][2]string{{"", ""}, {"2026-02-29", "2026-04-01"}, {"2024-01-01", "2025-01-01"}} {
		if _, err := svc.SessionTraffic(ctx, store, "UTC", dates[0], dates[1]); err != ErrReportRange {
			t.Errorf("range %v: got %v, want ErrReportRange", dates, err)
		}
	}
}
