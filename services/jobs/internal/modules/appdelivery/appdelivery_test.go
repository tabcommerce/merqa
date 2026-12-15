package appdelivery

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
)

type hit struct {
	header http.Header
	body   []byte
}

// A custom application's event is queued and delivered, signed with its sealed secret, though the
// store has no feature observation; an event started in Woo is not.
func TestDeliversCustomApplicationEventsWithoutAPlan(t *testing.T) {
	ctx := context.Background()
	db := pgtest.Pool(t)
	store, owner := pgtest.Store(t, db), uuid.New()
	if _, err := db.Exec(ctx, `INSERT INTO users(id,email,name,password_hash) VALUES($1,$2,'Owner','x')`, owner, owner.String()+"@example.test"); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var hits []hit
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		hits = append(hits, hit{r.Header.Clone(), body})
		mu.Unlock()
	}))
	t.Cleanup(endpoint.Close)
	key, _ := sealedbox.GenerateKey()
	app, secret := uuid.New(), "erp_signing_secret_0123456789abcdef"
	sealed := sealedDestination(t, key, app, endpoint.URL+"/hooks", secret)
	if _, err := db.Exec(ctx, `INSERT INTO application_installations(id,creator_id,name,topics,desired_state,revision,config,created_at,updated_at) VALUES ($1, $2, 'ERP', '{product.changed}', 'active', 1, $3, now(), now())`, app, owner, sealed); err != nil {
		t.Fatal(err)
	}
	var observations int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM billing_entitlement_observations`).Scan(&observations); err != nil || observations != 0 {
		t.Fatalf("fixture: %d observations %v", observations, err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	s := &Service{DB: db, Sealing: key, HTTP: endpoint.Client(), AllowLoopback: true, Now: func() time.Time { return now }}
	event := func(origin string) uuid.UUID {
		t.Helper()
		id := uuid.New()
		raw, _ := json.Marshal(map[string]any{"id": id, "store_id": store, "version": 1, "type": "product.changed", "time": now.Format(time.RFC3339), "resource": map[string]string{"kind": "product", "id": "12", "parent_id": "11"}, "origin": origin})
		if err := s.Consume(ctx, raw); err != nil {
			t.Fatal(err)
		}
		return id
	}
	queued := func(db *pgxpool.Pool, id uuid.UUID) (n int) {
		t.Helper()
		if err := db.QueryRow(ctx, `SELECT count(*) FROM app_event_deliveries WHERE event_id=$1 AND application_id=$2`, id, app).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	platform := event("platform")
	woo := event("woo")
	if queued(db, platform) != 1 || queued(db, woo) != 0 {
		t.Fatalf("queued: platform %d, woo %d", queued(db, platform), queued(db, woo))
	}
	if err := s.Deliver(ctx); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	got := append([]hit(nil), hits...)
	mu.Unlock()
	want := `{"id":"` + platform.String() + `","version":1,"type":"product.changed","store_id":"` + store.String() + `","time":"` + now.Format(time.RFC3339) + `","resource":{"id":12,"parent_id":11}}`
	if len(got) != 1 || string(got[0].body) != want || got[0].header.Get(HeaderEvent) != platform.String() || got[0].header.Get(HeaderTopic) != "product.changed" ||
		!verified(secret, now, got[0].body, got[0].header.Get(HeaderSignature)) {
		t.Fatalf("deliveries: %+v", got)
	}
	var state string
	if err := db.QueryRow(ctx, `SELECT state FROM app_event_deliveries WHERE event_id=$1`, platform).Scan(&state); err != nil || state != "accepted" {
		t.Fatalf("state %q %v", state, err)
	}
}
