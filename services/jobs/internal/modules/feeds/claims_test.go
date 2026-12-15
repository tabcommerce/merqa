package feeds

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/domain/merchantfeed"
	"tabcommerce.io/domain/productfeed"
	"tabcommerce.io/platform/pgtest"
)

func TestFeedClaimPageCompetitionAndSourceFence(t *testing.T) {
	db := pgtest.Pool(t)
	svc := Service{DB: db}
	store, other := pgtest.Store(t, db), uuid.New()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := db.Exec(t.Context(), sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	put := func(s uuid.UUID, id int, sku string) {
		exec(`INSERT INTO commerce.products(id,title,slug,product_kind,status,online_store,sku) VALUES ($1, 'test', $1::bigint::text, 'simple', 'active', true, $2) ON CONFLICT(id) DO UPDATE SET sku=excluded.sku`, id, sku)
	}
	{
		s := store
		exec(`INSERT INTO commerce.store_settings(id) VALUES (1)`)
		put(s, 21, "duplicate")
		put(s, 22, "duplicate")
	}
	capture := func(s uuid.UUID, epoch int64) (FeedClaimScope, error) {
		var scope FeedClaimScope
		err := pgx.BeginFunc(t.Context(), db, func(tx pgx.Tx) error {
			var err error
			scope, err = CaptureFeedClaimScope(t.Context(), tx, s, epoch)
			return err
		})
		return scope, err
	}
	scope, err := capture(store, 1)
	if err != nil {
		t.Fatal(err)
	}
	rule := merchantfeed.OfferRule{Base: "sku"}
	start := make(chan struct{})
	type result struct {
		id    int64
		value string
		err   error
	}
	results := make(chan result, 2)
	for _, id := range []int64{21, 22} {
		go func() {
			<-start
			out, err := svc.ResolveFeedClaimPage(t.Context(), scope, rule, "item", []int64{id})
			results <- result{id, out[id], err}
		}()
	}
	close(start)
	var winner, loser int64
	for range 2 {
		r := <-results
		if r.err != nil {
			t.Fatal(r.err)
		}
		switch r.value {
		case "duplicate":
			winner = r.id
		case fmt.Sprint(r.id):
			loser = r.id
		default:
			t.Fatalf("unexpected resolution %+v", r)
		}
	}
	if winner == 0 || loser == 0 {
		t.Fatalf("winner=%d loser=%d", winner, loser)
	}
	resolve := func(s FeedClaimScope, r merchantfeed.OfferRule, ns string, ids ...int64) map[int64]string {
		t.Helper()
		out, err := svc.ResolveFeedClaimPage(t.Context(), s, r, ns, ids)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	if out := resolve(scope, rule, "item", loser, winner); out[winner] != "duplicate" || out[loser] != fmt.Sprint(loser) {
		t.Fatal(out)
	}
	// The RSS renderer holds a READ ONLY snapshot. It must see either an
	// already committed matching claim or a miss, never a guessed fallback.
	err = pgx.BeginTxFunc(t.Context(), db, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		read := func(v string) (map[int64]string, error) {
			return ReadFeedClaimPageTx(t.Context(), tx, scope, rule, "item", []productfeed.Candidate{{OwnerID: loser, Preferred: v}})
		}
		if ids, e := read("duplicate"); e != nil || ids[loser] != fmt.Sprint(loser) {
			t.Fatalf("snapshot claim: %v %v", ids, e)
		}
		if _, e := read("changed"); !errors.Is(e, ErrFeedClaimsNotReady) {
			t.Fatalf("mismatched snapshot value: %v", e)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = capture(other, 1); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("foreign identity: %v", err)
	}
	if out := resolve(scope, rule, "group", loser); out[loser] != "duplicate" {
		t.Fatal("group namespace", out)
	}
	if out := resolve(scope, merchantfeed.OfferRule{Base: "sku_or_id"}, "item", loser); out[loser] != "duplicate" {
		t.Fatal("rule namespace", out)
	}
	// A post number alone is not reserved. An observed numeric SKU wins
	// before the post that really needs the number; the latter's fallback
	// namespace must not be merchant-claimable on another post.
	put(store, 31, "32")
	put(store, 32, "")
	put(store, 33, "MERQA-FALLBACK-32")
	if out := resolve(scope, rule, "item", 31, 32, 33); out[31] != "32" || out[32] != "merqa-fallback-32" || out[33] != "33" {
		t.Fatal("numeric/reserved collision", out)
	}
	if out := resolve(scope, merchantfeed.DefaultOfferRule, "item", 31, 32); out[31] != "31" || out[32] != "32" {
		t.Fatal("default Woo IDs", out)
	}
	var defaultClaims int
	if err := db.QueryRow(t.Context(), `SELECT count(*) FROM commerce.product_feed_id_claims WHERE rule_key=''`).Scan(&defaultClaims); err != nil || defaultClaims != 0 {
		t.Fatal("default rule created claims", defaultClaims, err)
	}
	// Removing only the other store's corresponding owner cannot release ours.

	if out := resolve(scope, rule, "item", loser); out[loser] != fmt.Sprint(loser) {
		t.Fatal("released living owner", out)
	}
	put(store, int(winner), "changed")
	if out := resolve(scope, rule, "item", loser); out[loser] != "duplicate" {
		t.Fatal("obsolete owner not reclaimed", out)
	}
	exec(`DELETE FROM commerce.products WHERE id=$1`, loser)
	put(store, 23, "duplicate")
	if out := resolve(scope, rule, "item", 23); out[23] != "duplicate" {
		t.Fatal("deleted owner not reclaimed", out)
	}
	bad := scope
	bad.generation++
	if _, err := svc.ResolveFeedClaimPage(t.Context(), bad, rule, "item", []int64{23}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal("stale generation", err)
	}
	exec(`UPDATE commerce.store_settings SET version=2`)
	newScope, err := capture(store, 2)
	if err != nil {
		t.Fatal(err)
	}
	readSnapshot := func(s FeedClaimScope, id int64) error {
		return pgx.BeginTxFunc(t.Context(), db, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
			_, err := ReadFeedClaimPageTx(t.Context(), tx, s, rule, "item", []productfeed.Candidate{{OwnerID: id, Preferred: "duplicate"}})
			return err
		})
	}
	if err := readSnapshot(scope, 23); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("snapshot accepted superseded incarnation: %v", err)
	}
	if err := readSnapshot(newScope, 23); err != nil {
		t.Fatalf("settings update lost ownership: %v", err)
	}
	// Even knowing the exact verified UUID, a transport payload cannot mint
	// a scope. Nor can a scope from the other verified store be transplanted.
	var payload FeedClaimScope
	if err := json.Unmarshal([]byte(fmt.Sprintf(`{"StoreID":%q,"SourceID":%q,"Epoch":1,"Generation":1}`, store, newScope.sourceID)), &payload); err != nil {
		t.Fatal(err)
	}
	transplanted := newScope
	transplanted.storeID = other
	for _, invalid := range []FeedClaimScope{payload, transplanted} {
		if _, err := svc.ResolveFeedClaimPage(t.Context(), invalid, rule, "item", []int64{23}); !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("forged write: %v", err)
		}
		if err := readSnapshot(invalid, 23); !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("forged read: %v", err)
		}
	}
	put(store, 24, "duplicate")
	if out := resolve(newScope, rule, "item", 24); out[24] != "24" {
		t.Fatal("existing owner lost its claim", out)
	}
	exec(`DELETE FROM commerce.store_settings`)
	if err := readSnapshot(newScope, 23); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("invalidated scope: %v", err)
	}
}
