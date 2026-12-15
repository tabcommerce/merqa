package customerevents

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/integrations/meta"
	"tabcommerce.io/platform/metagraph/metagraphtest"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
)

type fixture struct {
	ctx   context.Context
	db    *pgxpool.Pool
	store uuid.UUID
	fake  *metagraphtest.Fake
	key   *sealedbox.PrivateKey
	s     *Service
}

func setup(t *testing.T) *fixture {
	t.Helper()
	db := pgtest.Pool(t)
	f := metagraphtest.New()
	t.Cleanup(f.Close)
	key, _ := sealedbox.GenerateKey()
	fx := &fixture{ctx: context.Background(), db: db, store: pgtest.Store(t, db), fake: f, key: key}
	fx.s = New(Deps{DB: db, Key: key, Meta: &meta.Client{HTTP: f.HTTP()}})
	return fx
}

func TestConversionTokenIsSealedAndNeverReturned(t *testing.T) {
	f := setup(t)
	const token = "merchant-private-token"
	f.fake.Datasets["123"] = token
	in := ConversionInput{PixelID: "123", AccessToken: token, Enabled: true}
	if err := f.s.SaveConversions(f.ctx, f.store, in); err != nil {
		t.Fatal(err)
	}
	var sealed []byte
	if err := f.db.QueryRow(f.ctx, "SELECT sealed_token FROM meta_conversion_settings WHERE true").Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	raw, err := f.key.Open(sealed)
	if err != nil || string(raw) != token || strings.Contains(string(sealed), token) {
		t.Fatal("expected sealed credential")
	}
	in.AccessToken = ""
	if err = f.s.SaveConversions(f.ctx, f.store, in); err != nil {
		t.Fatal(err)
	}
	out, err := f.s.Conversions(f.ctx, f.store)
	wire, _ := json.Marshal(out)
	if err != nil || out.State != "active" || strings.Contains(string(wire), token) || len(f.fake.Leaks) > 0 {
		t.Fatal("unsafe or unverified settings")
	}
}

func TestRemovingConversionSettingsErasesTokenAndCancelsDeliveries(t *testing.T) {
	f := setup(t)
	f.fake.Datasets["123"] = "tok"
	in := ConversionInput{PixelID: "123", AccessToken: "tok", Enabled: true}
	save := func() {
		t.Helper()
		if err := f.s.SaveConversions(f.ctx, f.store, in); err != nil {
			t.Fatal(err)
		}
	}
	save()
	if _, err := f.db.Exec(f.ctx, "INSERT INTO meta_conversion_deliveries(order_id,event_time) VALUES(1,now())"); err != nil {
		t.Fatal(err)
	}
	state := func(want string) {
		t.Helper()
		var got string
		if err := f.db.QueryRow(f.ctx, "SELECT state FROM meta_conversion_deliveries WHERE true").Scan(&got); err != nil || got != want {
			t.Fatalf("state %q, %v; want %s", got, err, want)
		}
	}
	in.Enabled = false
	save()
	state("held")
	in.Enabled = true
	save()
	state("pending")
	if err := f.s.RemoveConversions(f.ctx, f.store); err != nil {
		t.Fatal(err)
	}
	state("skipped")
	var n int
	if err := f.db.QueryRow(f.ctx, "SELECT count(*) FROM meta_conversion_settings WHERE true").Scan(&n); err != nil || n != 0 {
		t.Fatal("credential survived removal")
	}
}

func TestHeldConversionsRequireVerifiedReplacement(t *testing.T) {
	f := setup(t)
	f.fake.Datasets["123"] = "old"
	in := ConversionInput{PixelID: "123", AccessToken: "old", Enabled: true}
	if err := f.s.SaveConversions(f.ctx, f.store, in); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(f.ctx, "UPDATE meta_conversion_settings SET state='needs_token',last_error='invalid_token' WHERE true"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(f.ctx, "INSERT INTO meta_conversion_deliveries(order_id,event_time,state)VALUES(1,now(),'held'), (2,now()-interval '8 days','held')"); err != nil {
		t.Fatal(err)
	}
	in.AccessToken = "replacement"
	f.fake.Datasets["123"] = "replacement"
	f.fake.Fail["GET /123"] = metagraphtest.Failure{Status: 503, Code: 2, Times: 2}
	for i := 0; i < 2; i++ {
		if err := f.s.SaveConversions(f.ctx, f.store, in); err != nil {
			t.Fatal(err)
		}
	}
	var held int
	if err := f.db.QueryRow(f.ctx, "SELECT count(*) FROM meta_conversion_deliveries WHERE state='held'").Scan(&held); err != nil || held != 1 {
		t.Fatalf("unverified replacement released held work: %d, %v", held, err)
	}
	if err := f.s.SaveConversions(f.ctx, f.store, in); err != nil {
		t.Fatal(err)
	}
	var pending, expired int
	if err := f.db.QueryRow(f.ctx, "SELECT count(*) FILTER(WHERE state='pending'),count(*) FILTER(WHERE last_error='too_old') FROM meta_conversion_deliveries WHERE true").Scan(&pending, &expired); err != nil || pending != 1 || expired != 1 {
		t.Fatalf("resume: pending=%d expired=%d err=%v", pending, expired, err)
	}
}

func TestFunnelOverrideAndReset(t *testing.T) {
	f := setup(t)
	f.fake.Datasets["123"] = "token"
	in := ConversionInput{PixelID: "123", AccessToken: "token", Enabled: true}
	check := func(n int, override bool) {
		t.Helper()
		if err := f.s.SaveConversions(f.ctx, f.store, in); err != nil {
			t.Fatal(err)
		}
		out, err := f.s.Conversions(f.ctx, f.store)
		if err != nil || len(out.EffectiveFunnelEvents) != n || (out.FunnelEvents != nil) != override {
			t.Fatal(out, err)
		}
	}
	check(4, false)
	none := []string{}
	in.FunnelEvents = &none
	check(0, true)
	in.FunnelEvents = nil
	check(0, true)
	two := []string{"AddToCart", "ViewContent"}
	in.FunnelEvents = &two
	check(2, true)
	in.FunnelEvents = nil
	in.ResetFunnelEvents = true
	check(4, false)
}

func TestRejectedStoredDatasetStopsFunnel(t *testing.T) {
	f := setup(t)
	in := ConversionInput{PixelID: "123", AccessToken: "saved", Enabled: true}
	f.fake.Datasets["123"] = "saved"
	if err := f.s.SaveConversions(f.ctx, f.store, in); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(f.ctx, "SELECT meta_funnel_enqueue('view','visitor',1,'{}')"); err != nil {
		t.Fatal(err)
	}
	for _, token := range []string{"wrong replacement", ""} {
		in.AccessToken = token
		if token == "" {
			delete(f.fake.Datasets, "123")
		}
		if err := f.s.SaveConversions(f.ctx, f.store, in); err != ErrCredential {
			t.Fatal(err)
		}
		var rows int
		if err := f.db.QueryRow(f.ctx, "SELECT count(*) FROM meta_funnel_events WHERE true").Scan(&rows); err != nil {
			t.Fatal(err)
		}
		out, err := f.s.Conversions(f.ctx, f.store)
		if err != nil || token == "" && (out.State != "needs_token" || rows != 0) || token != "" && (out.State != "active" || rows != 1) {
			t.Fatal(out, rows, err)
		}
	}
}
