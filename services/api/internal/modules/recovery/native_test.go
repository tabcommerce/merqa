package recovery

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/domain/commerce/nativesource"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/pgtest/roletest"
)

// TestStorefrontRecoveryUnderTheStoreSourceNeedsNoConnection: the store has no woo_connections row. Its
// cart and the cart's recovery sit under source_id = the store's id, which is where the Storefront writes.
// The module, running as the API role, lists the recovery with the cart's amounts, names its lines from the
// store's products, issues its link, and reads it as converted once the same address has ordered.
func TestStorefrontRecoveryUnderTheStoreSourceNeedsNoConnection(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Pool(t)
	peerDB := pgtest.IsolatedPool(t)
	store, other := pgtest.Store(t, db), pgtest.Store(t, peerDB)
	peer := New(Deps{StorefrontURL: func(context.Context, uuid.UUID) (string, error) { return "https://peer.test", nil }})
	peer.BindCommerce(peerDB)
	source := nativesource.ID(store)
	run := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	run(`INSERT INTO commerce.products(id,title,slug,status,product_kind) VALUES(4101,'Linen Shirt','linen-shirt','active','variable'),(4103,'Mug','mug','active','simple')`)
	run(`INSERT INTO commerce.media_files(id,url) VALUES (1,'https://cdn.test/shirt.jpg'),(2,'https://cdn.test/large.jpg'),(3,''),(4,'https://cdn.test/mug.jpg')`)
	run(`INSERT INTO commerce.product_media VALUES (4101,1,1),(4101,2,2),(4103,3,1),(4103,4,2)`)
	run(`INSERT INTO commerce.product_variants(id,product_id,title,image_id) VALUES(4102,4101,'Large',2)`)

	session := sha256.Sum256([]byte("cart-session\x00buyer-token"))
	digest := sha256.Sum256([]byte("quote"))
	// The Storefront's CreateCart statement, with its selection and quote summary.
	run(`INSERT INTO commerce.checkout_cart_commits( source_id, session_hash, revision, generation, selection, quote_digest, quote, quote_expires, abandon_at)
VALUES ( $1, $2, 1, 1, $3::jsonb, $4::bytea, $5::jsonb, now() + interval '1 hour', now() + interval '1 hour')
ON CONFLICT (source_id, session_hash) DO NOTHING`, source, session[:],
		`{"lines":[{"key":"a","id":4102,"quantity":2,"properties":[{"name":"Engraving","value":"MK"}]},{"key":"b","id":4103,"quantity":1}],"billing":{"email":"Buyer@Example.test"}}`,
		digest[:], `{"currency":"KWD","decimals":3,"total":5631,"items":3}`)
	// Drive the same due-cart announcement used by the jobs worker.
	run(`UPDATE commerce.checkout_cart_commits SET abandon_at=now() WHERE source_id=$1 AND session_hash=$2`, source, session[:])
	run(`SELECT commerce.publish_checkout_abandonment()`)
	// A row left under a former connection's source is not this store's native recovery.
	stale := sha256.Sum256([]byte("former source"))
	run(`INSERT INTO commerce.recovery_generations(source_id,session_hash,email,lines,state,created_at,mutated_at,expires_at)
VALUES($1,$2,'former@example.test','[{"product_id":4103,"quantity":1}]','abandoned',now()-interval '2 hours',now()-interval '2 hours',now()+interval '28 days')`, uuid.New(), stale[:])

	var connections int
	if err := db.QueryRow(ctx, `SELECT (to_regclass('woo_connections') IS NOT NULL)::int`).Scan(&connections); err != nil || connections != 0 {
		t.Fatalf("the store must have no connection row: %d %v", connections, err)
	}

	s := New(Deps{StorefrontURL: func(context.Context, uuid.UUID) (string, error) { return "https://shop.test", nil }})
	s.BindCommerce(roletest.Committed(t, db, "../../../../../db/roles/api.sql", "recovery_native_"))

	for _, state := range []string{"", "all", "abandoned"} {
		p, err := s.List(ctx, store, Query{State: state})
		if err != nil || p.Total != 1 || len(p.Items) != 1 {
			t.Fatalf("list state=%q: %+v %v", state, p, err)
		}
		e := p.Items[0]
		if e.Email != "buyer@example.test" || e.State != "abandoned" || e.Total != "5.631" || e.Currency != "KWD" || e.ItemCount != 3 || e.Consent != "not_subscribed" || e.OrderID != 0 || e.LinkActive {
			t.Fatalf("listed entry: %+v", e)
		}
	}
	if p, err := s.List(ctx, store, Query{State: "dismissed"}); err != nil || p.Total != 0 || len(p.Items) != 0 {
		t.Fatalf("state filter: %+v %v", p, err)
	}
	if p, err := peer.List(ctx, other, Query{}); err != nil || p.Total != 0 {
		t.Fatalf("another store reads this store's recovery: %+v %v", p, err)
	}
	p, err := s.List(ctx, store, Query{Q: "BUYER@"})
	if err != nil || len(p.Items) != 1 {
		t.Fatalf("search: %+v %v", p, err)
	}
	e := p.Items[0]
	if _, err := peer.Get(ctx, other, e.ID); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("another store reads the recovery by id: %v", err)
	}
	got, err := s.Get(ctx, store, e.ID)
	if err != nil || len(got.Items) != 2 {
		t.Fatalf("detail: %+v %v", got, err)
	}
	shirt, mug := got.Items[0], got.Items[1]
	if shirt.ProductID != 4101 || shirt.VariationID != 4102 || shirt.Name != "Linen Shirt - Large" || shirt.Quantity != 2 || shirt.ImageURL != "https://cdn.test/large.jpg" ||
		len(shirt.Customization) != 1 || shirt.Customization[0].Value != "MK" {
		t.Fatalf("variant line: %+v", shirt)
	}
	if mug.ProductID != 4103 || mug.VariationID != 0 || mug.Name != "Mug" || mug.ImageURL != "https://cdn.test/mug.jpg" || mug.Customization == nil {
		t.Fatalf("product line: %+v", mug)
	}

	actor := audit.Actor{StoreID: store}
	if _, err := peer.Issue(ctx, audit.Actor{StoreID: other}, Mutation{ID: e.ID, ExpectedVersion: e.Version}); err == nil {
		t.Fatal("another store issued this store's recovery link")
	}
	link, err := s.Issue(ctx, actor, Mutation{ID: e.ID, ExpectedVersion: e.Version})
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(link.URL)
	if err != nil || u.Host != "shop.test" || u.Path != "/checkouts/recover/"+strconv.FormatInt(e.ID, 10) {
		t.Fatalf("recovery URL %q %v", link.URL, err)
	}
	token, err := hex.DecodeString(strings.TrimPrefix(u.Fragment, "token="))
	if err != nil || len(token) != 32 {
		t.Fatal("recovery token")
	}
	want := sha256.Sum256(token)
	var stored []byte
	var storedSource uuid.UUID
	if err := db.QueryRow(ctx, `SELECT token_hash,source_id FROM commerce.recovery_generations WHERE session_hash=$1`, session[:]).Scan(&stored, &storedSource); err != nil ||
		string(stored) != string(want[:]) || storedSource != store {
		t.Fatalf("the link's digest belongs on the row under the store's own source: %v", err)
	}
	issued, err := s.Get(ctx, store, e.ID)
	if err != nil || !issued.LinkActive || issued.Version == e.Version {
		t.Fatalf("issued: %+v %v", issued, err)
	}
	if _, err := s.Change(ctx, actor, "revoke-link", Mutation{ID: e.ID, ExpectedVersion: e.Version}); err == nil {
		t.Fatal("a stale version revoked the link")
	}

	if _, err := peerDB.Exec(ctx, `INSERT INTO commerce.orders(id,order_state,billing_address) VALUES(7002,'processing','{"email":"buyer@example.test"}')`); err != nil {
		t.Fatal(err)
	}
	// A cancelled order does not convert the recovery; a placed one by the same address does.
	run(`INSERT INTO commerce.orders(id,order_state,billing_address) VALUES(7001,'cancelled','{"email":"buyer@example.test"}')`)
	if got, err := s.Get(ctx, store, e.ID); err != nil || got.State != "abandoned" || got.OrderID != 0 {
		t.Fatalf("cancelled or foreign order converted the recovery: %+v %v", got, err)
	}
	run(`INSERT INTO commerce.orders(id,order_state,billing_address) VALUES(7003,'processing','{"email":" Buyer@Example.TEST "}')`)
	converted, err := s.Get(ctx, store, e.ID)
	if err != nil || converted.State != "converted" || converted.OrderID != 7003 || converted.LinkActive {
		t.Fatalf("recovered order: %+v %v", converted, err)
	}
	if p, err := s.List(ctx, store, Query{State: "converted"}); err != nil || p.Total != 1 {
		t.Fatalf("converted filter: %+v %v", p, err)
	}
	if _, err := s.Issue(ctx, actor, Mutation{ID: e.ID, ExpectedVersion: converted.Version}); !errors.Is(err, errUnavailable) {
		t.Fatalf("a link was issued after the address ordered: %v", err)
	}
	dismissed, err := s.Change(ctx, actor, "dismiss", Mutation{ID: e.ID, ExpectedVersion: converted.Version})
	if err != nil || dismissed.State != "dismissed" {
		t.Fatalf("dismiss: %+v %v", dismissed, err)
	}
}

// TestRecoveryRechecksNativeSameEmailOrderBeforeClaim: an order by the recovery's address, placed after the
// recovery began, refuses the link's claim and converts the recovery on the next sweep. The order is a row
// of commerce.orders; no checkout attempt of a connected site is read.
func TestRecoveryRechecksNativeSameEmailOrderBeforeClaim(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	source := nativesource.ID(store)
	now := time.Now().UTC().Truncate(time.Second)
	l := lifecycle{db: db, now: func() time.Time { return now }}
	m := cartMutation{Committed: true, Store: store, Source: source, SessionHash: sha256.Sum256([]byte("other cart")), Revision: 1, At: now.Add(-2 * time.Hour), Email: "buyer@example.com", Lines: []cartLine{{ProductID: 22, Quantity: 1}}}
	if err := l.capture(ctx, m); err != nil {
		t.Fatal(err)
	}
	if err := l.sweep(ctx, store); err != nil {
		t.Fatal(err)
	}
	ref := generationRef{store: store, source: source}
	var version int64
	if err := db.QueryRow(ctx, `SELECT id,version FROM commerce.recovery_generations WHERE true`).Scan(&ref.id, &version); err != nil {
		t.Fatal(err)
	}
	// Neither a failed order nor one older than the recovery suppresses it.
	if _, err := db.Exec(ctx, `INSERT INTO commerce.orders(id,order_state,billing_address,created_at) VALUES(51,'failed','{"email":"buyer@example.com"}',now()), (50,'completed','{"email":"buyer@example.com"}',now()-interval '3 hours')`); err != nil {
		t.Fatal(err)
	}
	token, err := l.issue(ctx, ref, version)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO commerce.orders(id,order_state,billing_address) VALUES(52,'on-hold','{"email":"Buyer@Example.COM "}')`); err != nil {
		t.Fatal(err)
	}
	if _, err := l.claim(ctx, ref, token); !errors.Is(err, errUnavailable) {
		t.Fatalf("claim after same-email order: %v", err)
	}
	if err := l.sweep(ctx, store); err != nil {
		t.Fatal(err)
	}
	var state string
	var digest []byte
	if err := db.QueryRow(ctx, `SELECT state,token_hash FROM commerce.recovery_generations WHERE id=$1`, ref.id).Scan(&state, &digest); err != nil || state != "converted" || len(digest) != 0 {
		t.Fatalf("suppression: %s %x %v", state, digest, err)
	}
}
