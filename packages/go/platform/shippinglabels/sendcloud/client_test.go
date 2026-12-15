package sendcloud

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	labels "tabcommerce.io/platform/shippinglabels"
)

func TestSendcloudRecordedFlows(t *testing.T) {
	raw, err := os.ReadFile("testdata/flows.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixtures map[string]json.RawMessage
	if err = json.Unmarshal(raw, &fixtures); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, _ := r.BasicAuth()
		if u != "public123" || p != "secret123" {
			t.Error("wrong credentials")
		}
		switch r.URL.Path {
		case "/api/v3/shipping-options":
			w.Write(fixtures[r.URL.Path])
		case "/api/v3/shipments/announce":
			var payload struct {
				Reference string `json:"external_reference_id"`
			}
			if json.NewDecoder(r.Body).Decode(&payload) != nil || payload.Reference != "merqa-k" {
				t.Error("missing purchase reference")
			}
			w.Write(fixtures[r.URL.Path])
		case "/api/v3/shipments/s1/cancel":
			w.Write(fixtures[r.URL.Path])
		case "/api/v3/service-points", "/api/v3/service-points/2", "/api/v3/service-points/2/check-availability":
			w.Write(fixtures[r.URL.Path])
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer srv.Close()
	a := New()
	a.origin = srv.URL
	key := "public123\nsecret123"
	codes, err := a.PickupCarriers(t.Context(), key, "NL", labels.Search{Country: "DE", WeightGrams: 340, Carriers: []string{"dhl", "ups"}})
	if err != nil || len(codes) != 1 || codes[0] != "dhl" {
		t.Fatal(codes, err)
	}
	live := labels.Receipt{Mode: "live"}
	if problem := a.Quote(t.Context(), key, labels.Shipment{}, &live); problem != nil || len(live.Rates) != 1 || live.Rates[0].Amount != "2.49" {
		t.Fatalf("carrier rates %v %+v", problem, live)
	}
	rec := labels.Receipt{RequestID: "k", Mode: "test", Sender: &labels.Address{}}
	if err := a.Quote(t.Context(), key, labels.Shipment{}, &rec); err != nil || len(rec.Rates) != 1 {
		t.Fatalf("quote %v %+v", err, rec)
	}
	rec.RateID = rec.Rates[0].ID
	a.Buy(t.Context(), key, &rec)
	if rec.State != "purchased" || rec.TransactionID != "s1" {
		t.Fatalf("purchase %+v", rec)
	}
	a.Void(t.Context(), key, &rec)
	if rec.State != "voided" {
		t.Fatalf("void %+v", rec)
	}
	points, err := a.SearchPoints(t.Context(), key, labels.Search{Country: "DE", City: "Berlin", Carriers: []string{"dhl"}, Limit: 5})
	if err != nil || len(points) != 1 || points[0].ID != "2" {
		t.Fatalf("points %+v %v", points, err)
	}
	point, err := a.CheckPoint(t.Context(), key, "2", false)
	if err != nil || !point.Valid("DE", []string{"dhl"}) {
		t.Fatal(point, err)
	}

}
