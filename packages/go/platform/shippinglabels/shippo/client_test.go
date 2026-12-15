package shippo

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	labels "tabcommerce.io/platform/shippinglabels"
)

func TestShippoRecordedFlows(t *testing.T) {
	raw, err := os.ReadFile("testdata/flows.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixtures map[string]json.RawMessage
	if err = json.Unmarshal(raw, &fixtures); err != nil {
		t.Fatal(err)
	}

	var bought bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "ShippoToken key" {
			t.Error("wrong credentials")
		}
		switch r.URL.Path {
		case "/shipments/":
			w.Write(fixtures[r.URL.Path])
		case "/transactions/":
			var tx struct {
				Metadata string `json:"metadata"`
				Rate     string `json:"rate"`
			}
			if json.NewDecoder(r.Body).Decode(&tx) != nil || tx.Metadata != "merqa:req=k;order=0;mode=test" || tx.Rate != "r" {
				t.Error("wrong purchase intent")
			}
			bought = true
			w.Write(fixtures[r.URL.Path])
		case "/refunds/":
			w.Write(fixtures[r.URL.Path])
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer srv.Close()
	a := New()
	a.origin = srv.URL
	rec := labels.Receipt{RequestID: "k", Mode: "test"}
	if err := a.Quote(t.Context(), "key", labels.Shipment{}, &rec); err != nil || len(rec.Rates) != 1 {
		t.Fatalf("quote %v %+v", err, rec)
	}
	rec.RateID = rec.Rates[0].ID
	a.Buy(t.Context(), "key", &rec)
	if !bought || rec.State != "purchased" || rec.TransactionID != "transaction1" {
		t.Fatalf("purchase %+v", rec)
	}
	a.Void(t.Context(), "key", &rec)
	if _, err := a.SearchPoints(t.Context(), "key", labels.Search{}); err == nil {
		t.Fatal("Shippo offered pickup points")
	}
	if rec.State != "voided" {
		t.Fatalf("void %+v", rec)
	}
}
