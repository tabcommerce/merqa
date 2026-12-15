package fxrates

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestFrankfurterSnapshot(t *testing.T) {
	now := time.Date(2026, 10, 23, 12, 0, 0, 0, time.UTC)
	body := `[{"date":"2026-10-23","base":"USD","quote":"AAVE","rate":0.0102},{"date":"2026-10-23","base":"USD","quote":"USD","rate":1.0},{"date":"2026-10-23","base":"USD","quote":"EUR","rate":0.8},{"date":"2026-10-22","base":"USD","quote":"JPY","rate":150},{"date":"2026-10-23","base":"USD","quote":"USDC","rate":1.0}]`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("base") != "USD" {
			t.Error("must fetch one USD snapshot")
		}
		w.Write([]byte(body))
	}))
	defer server.Close()
	p := Client{HTTP: server.Client(), URL: server.URL}
	snap, err := p.Fetch(context.Background(), now)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := snap.Rates["AAVE"]; ok {
		t.Fatal("non-ISO-4217 crypto quote should be skipped")
	}
	rate, date, err := snap.Cross("EUR", "JPY", now)
	if err != nil || rate != "187.5" || date != "2026-10-22" {
		t.Fatalf("cross: %s %s %v", rate, date, err)
	}
	for _, invalid := range []string{`[]`, `[{"date":"2026-10-23","base":"USD","quote":"AAVE","rate":0.01}]`, `[{"date":"2026-10-24","base":"USD","quote":"EUR","rate":1}]`, `[{"date":"2026-10-23","base":"USD","quote":"EUR","rate":0}]`, `[{"date":"2026-10-23","base":"GBP","quote":"EUR","rate":1}]`, `[{"date":"2026-10-23","base":"USD","quote":"EUR","rate":1},{"date":"2026-10-23","base":"USD","quote":"EUR","rate":2}]`} {
		body = invalid
		if _, err = p.Fetch(context.Background(), now); err == nil {
			t.Errorf("accepted invalid snapshot %s", invalid)
		}
	}
}

func TestCrossRate(t *testing.T) {
	now := time.Date(2026, 10, 23, 12, 0, 0, 0, time.UTC)
	s := Snapshot{Rates: map[string]Quote{"USD": {Rate: "1", Date: "2026-10-23"}, "EUR": {Rate: "0.8", Date: "2026-10-23"}, "JPY": {Rate: "150", Date: "2026-10-01"}}}
	for _, tc := range []struct{ a, b, want string }{{"USD", "EUR", "0.8"}, {"EUR", "USD", "1.25"}, {"EUR", "EUR", "1"}} {
		got, _, err := s.Cross(tc.a, tc.b, now)
		if err != nil || got != tc.want {
			t.Fatalf("%+v: %s %v", tc, got, err)
		}
	}
	for _, b := range []string{"JPY", "ZZZ"} {
		if _, _, err := s.Cross("USD", b, now); err == nil {
			t.Fatalf("accepted stale/missing %s", b)
		}
	}
}

// One odd quote costs only that currency: every other store still gets its
// rates. A USD row that is not 1, or nothing usable, still fails the snapshot.
func TestSnapshotSkipsOneBadQuote(t *testing.T) {
	now := time.Date(2026, 10, 23, 12, 0, 0, 0, time.UTC)
	body := `[{"date":"2026-10-23","base":"USD","quote":"EUR","rate":0.8},{"date":"2026-10-23","base":"USD","quote":"JPY","rate":0},{"date":"2026-10-24","base":"USD","quote":"GBP","rate":0.7},` +
		`{"date":"2026-10-23","base":"USD","quote":"CHF","rate":0.9},{"date":"2026-10-23","base":"USD","quote":"CHF","rate":0.91},{"date":"2026-10-23","base":"EUR","quote":"SEK","rate":11},{"date":"2026-10-23","base":"USD","quote":"CAD","rate":1.3e0}]`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(body)) }))
	defer server.Close()
	p := Client{HTTP: server.Client(), URL: server.URL}
	snap, err := p.Fetch(context.Background(), now)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := snap.Rates["EUR"]; !ok {
		t.Fatal("good quote dropped")
	}
	for _, bad := range []string{"JPY", "GBP", "CHF", "SEK", "CAD"} {
		if _, ok := snap.Rates[bad]; ok {
			t.Errorf("bad quote %s kept", bad)
		}
	}
	body = `[{"date":"2026-10-23","base":"USD","quote":"EUR","rate":0.8},{"date":"2026-10-23","base":"USD","quote":"USD","rate":2}]`
	if _, err := p.Fetch(context.Background(), now); err == nil {
		t.Fatal("inconsistent USD row accepted")
	}
}
