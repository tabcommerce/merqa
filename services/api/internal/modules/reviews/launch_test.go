package reviews

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/commerce/nativesource"
	model "tabcommerce.io/domain/reviews"
	"tabcommerce.io/platform/email"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/reviewtoken"
	"tabcommerce.io/platform/sealedbox"
)

// invitationSender is the store's email provider: it records what it was asked to send.
type invitationSender struct {
	sent   []email.Message
	result email.Result
	err    error
}

func (f *invitationSender) Send(_ context.Context, _ email.Config, m email.Message) (email.Result, error) {
	f.sent = append(f.sent, m)
	return f.result, f.err
}

const invitationFrom = "Shop <hello@example.test>"

// launchService is a store that was never connected to anything: a primary domain, a verified email
// provider, and three products of its own (the third archived).
func launchService(t *testing.T, sender *invitationSender, now *time.Time) (*Service, *pgxpool.Pool, uuid.UUID, *sealedbox.PrivateKey) {
	t.Helper()
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	ctx := context.Background()
	key, _ := sealedbox.GenerateKey()
	front, _ := sealedbox.GenerateKey()
	raw, _ := json.Marshal(email.Config{Provider: "resend", From: invitationFrom, APIKey: "re_test"})
	sealed, err := key.Public().Seal(raw)
	if err != nil {
		t.Fatal(err)
	}
	host := "shop-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:10] + ".example.test"
	for query, args := range map[string][]any{
		`INSERT INTO domains(host,kind,is_primary) VALUES($1,'custom',true)`:                                                                                                                   {host},
		`INSERT INTO notification_settings(sealed_config,verified_revision) VALUES($1,1)`:                                                                                                      {sealed},
		`INSERT INTO commerce.products(id,title,slug,product_kind,status) VALUES(7,'Mug','mug','simple','active'), (8,'Plate','plate','simple','active'), (9,'Old','old','simple','archived')`: {},
	} {
		if _, err := db.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	var connections int
	if err := db.QueryRow(ctx, `SELECT (to_regclass('woo_connections') IS NOT NULL)::int`).Scan(&connections); err != nil || connections != 0 {
		t.Fatalf("the store must have no connection: %d %v", connections, err)
	}
	return New(Deps{DB: db, Key: key, StorefrontKey: front.Public(), Now: func() time.Time { return *now }, Sender: sender, Audit: audit.New(audit.Deps{DB: db})}), db, store, key
}

// order writes one of the store's orders with a line per product, and answers its invitation binding.
func order(t *testing.T, db *pgxpool.Pool, store uuid.UUID, id int64, state string, completed *time.Time, buyer string, products ...int64) string {
	t.Helper()
	ctx := context.Background()
	orderKey := fmt.Sprintf("key_%d", id)
	billing, _ := json.Marshal(map[string]string{"email": buyer, "first_name": "Ada", "last_name": "Buyer"})
	if _, err := db.Exec(ctx, `INSERT INTO commerce.orders(id,order_key,order_state,completed_at,billing_address) VALUES($1,$2,$3,$4,$5)`, id, orderKey, state, completed, billing); err != nil {
		t.Fatal(err)
	}
	for _, product := range products {
		if _, err := db.Exec(ctx, `INSERT INTO commerce.order_lines(order_id,product_id,title,quantity) VALUES($1,$2,'Line',1)`, id, product); err != nil {
			t.Fatal(err)
		}
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d\n%s\n%s", id, strings.ToLower(strings.TrimSpace(buyer)), orderKey)))
	return hex.EncodeToString(sum[:])
}

// completedOrder is order 41, completed ten days ago: a mug still to review and a plate the buyer
// reviewed on the storefront.
func completedOrder(t *testing.T, db *pgxpool.Pool, store uuid.UUID, now time.Time) (string, time.Time) {
	t.Helper()
	completed := now.Add(-10 * 24 * time.Hour)
	binding := order(t, db, store, 41, "completed", &completed, " Buyer@Example.test", 7, 8)
	review(t, db, store, 8, "order:41")
	return binding, completed
}

func review(t *testing.T, db *pgxpool.Pool, store uuid.UUID, product int64, binding string) {
	t.Helper()
	if _, err := db.Exec(context.Background(), `INSERT INTO commerce.review_records(source_id,product_id,purchase_binding,rating,body,author,verified,status) VALUES($1,$2,$3,5,'Fine','Ada B.',true,'unapproved')`, nativesource.ID(store), product, binding); err != nil {
		t.Fatal(err)
	}
}

func TestManualSendUsesInviteOperation(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	sender := &invitationSender{result: email.Result{Status: "accepted", ID: "re_1"}}
	s, db, store, key := launchService(t, sender, &now)
	binding, completed := completedOrder(t, db, store, now)
	peerDB := pgtest.IsolatedPool(t)
	theirs := pgtest.Store(t, peerDB)
	order(t, peerDB, theirs, 77, "completed", &completed, "other@example.test")
	ctx := context.Background()
	actor := audit.Actor{StoreID: store}
	for _, id := range []int64{404, 77} {
		var missing *adminerr.Error
		if _, err := s.SendInvitation(ctx, actor, id); !errors.As(err, &missing) || missing.Status != 404 || len(sender.sent) != 0 {
			t.Fatalf("order %d of no store or another store: %v", id, err)
		}
	}
	inv, err := s.SendInvitation(ctx, actor, 41)
	if err != nil || inv.Status != "sent" || inv.Next != "none" || inv.NextAt == nil || inv.Products != 2 || inv.Reviewed != 1 || inv.Number != "41" || inv.Customer != "Ada B." || !inv.CompletedAt.Equal(completed) {
		t.Fatalf("send: %+v %v", inv, err)
	}
	if len(sender.sent) != 1 {
		t.Fatalf("mail: %+v", sender.sent)
	}
	m := sender.sent[0]
	if m.Key != model.InviteOperation(store.String(), binding) || len(m.To) != 1 || m.To[0] != "buyer@example.test" || m.From != invitationFrom || m.Subject != "How was your purchase?" {
		t.Fatalf("mail: %+v", m)
	}
	if !strings.Contains(m.HTML, `href="https://shop-`) || !strings.Contains(m.HTML, "/reviews/#token=") || !strings.Contains(m.HTML, "/reviews/#unsubscribe=") || !strings.HasPrefix(m.ListUnsubscribe, "https://shop-") || !m.ListUnsubscribePost {
		t.Fatalf("links: %+v", m)
	}
	// The token works for this store's order only and lives 120 days from completion.
	row, _ := s.ensureKeys(ctx, store)
	secret, _ := key.Open(row.AdminKey)
	token := m.HTML[strings.Index(m.HTML, "#token=")+7:]
	claims, err := reviewtoken.Verify(secret, token[:strings.IndexByte(token, '"')], store.String(), now)
	if err != nil || claims.Order != 41 || claims.Binding != binding || claims.Expires != completed.Unix()+int64(model.LinkLifetime/time.Second) {
		t.Fatalf("token: %+v %v", claims, err)
	}
	var state string
	if err := db.QueryRow(ctx, `SELECT state FROM review_deliveries WHERE operation_id=$1`, m.Key).Scan(&state); err != nil || state != "accepted" {
		t.Fatalf("receipt %q %v", state, err)
	}
	// An order with every product reviewed has nothing to send: the mug's review came through the emailed link.
	review(t, db, store, 7, binding)
	if _, err := s.SendInvitation(ctx, actor, 41); !errors.Is(err, ErrNotEligible) {
		t.Fatalf("reviewed order: %v", err)
	}
}

func TestResendRateLimited(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	sender := &invitationSender{result: email.Result{Status: "accepted"}}
	s, db, store, _ := launchService(t, sender, &now)
	binding, _ := completedOrder(t, db, store, now)
	ctx := context.Background()
	actor := audit.Actor{StoreID: store}
	if _, err := s.SendInvitation(ctx, actor, 41); err != nil {
		t.Fatal(err)
	}
	var soon *model.TooSoonError
	if _, err := s.SendInvitation(ctx, actor, 41); !errors.As(err, &soon) || len(sender.sent) != 1 {
		t.Fatalf("resend within a day: %v, %d mails", err, len(sender.sent))
	}
	for n := 1; n <= model.MaxResends; n++ {
		now = now.Add(25 * time.Hour)
		inv, err := s.SendInvitation(ctx, actor, 41)
		if err != nil || inv.Resends != n || sender.sent[len(sender.sent)-1].Key != model.ResendOperation(store.String(), binding, n) {
			t.Fatalf("resend %d: %+v %v", n, inv, err)
		}
	}
	now = now.Add(25 * time.Hour)
	if _, err := s.SendInvitation(ctx, actor, 41); !errors.Is(err, model.ErrLimit) || len(sender.sent) != 3 {
		t.Fatalf("third resend: %v, %d mails", err, len(sender.sent))
	}
}

// The list is the store's own completed orders of the last 120 days, newest first; an order whose only
// product is archived, or that has no email to write to, has nothing to send.
func TestInvitationListReadsNativeOrders(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	s, db, store, _ := launchService(t, &invitationSender{}, &now)
	completedOrder(t, db, store, now)
	ago := func(days int) *time.Time { at := now.Add(-time.Duration(days) * 24 * time.Hour); return &at }
	order(t, db, store, 264, "completed", ago(20), "ann@example.test", 9)
	order(t, db, store, 302, "completed", ago(5), "", 7)
	order(t, db, store, 300, "processing", nil, "new@example.test", 7)
	order(t, db, store, 301, "completed", ago(130), "late@example.test", 7)
	peerDB := pgtest.IsolatedPool(t)
	order(t, peerDB, pgtest.Store(t, peerDB), 500, "completed", ago(3), "other@example.test")
	page, err := s.Invitations(context.Background(), store, 1)
	if err != nil || len(page.Items) != 3 || page.Total != 3 || page.Pages != 1 || page.Page != 1 {
		t.Fatalf("list: %+v %v", page, err)
	}
	if got := page.Items[0]; got.OrderID != 302 || got.Products != 1 || got.Next != "none" || got.Status != "not_sent" {
		t.Fatalf("order without an email: %+v", got)
	}
	if got := page.Items[1]; got.OrderID != 41 || got.Next != "send" || got.Products != 2 || got.Reviewed != 1 || got.Customer != "Ada B." {
		t.Fatalf("own order: %+v", got)
	}
	if got := page.Items[2]; got.OrderID != 264 || got.Number != "264" || got.Products != 0 || got.Next != "none" || got.Status != "not_sent" {
		t.Fatalf("order with an archived product: %+v", got)
	}
	if page, err = s.Invitations(context.Background(), store, 2); err != nil || len(page.Items) != 0 || page.Total != 3 {
		t.Fatalf("page 2: %+v %v", page, err)
	}
}

// A buyer who unsubscribed from a purchase's review emails is not written to again, by hand either.
func TestManualSendHonoursUnsubscribe(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	sender := &invitationSender{result: email.Result{Status: "accepted"}}
	s, db, store, key := launchService(t, sender, &now)
	binding, _ := completedOrder(t, db, store, now)
	ctx := context.Background()
	row, _ := s.ensureKeys(ctx, store)
	secret, _ := key.Open(row.AdminKey)
	token, err := reviewtoken.IssueUnsubscribe(secret, store.String(), 41, binding)
	if err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256([]byte(token))
	if _, err := db.Exec(ctx, `INSERT INTO oneclick_unsubscribes(kind,token_hash,sealed) VALUES('reviews',$1,'\x00')`, hash[:]); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SendInvitation(ctx, audit.Actor{StoreID: store}, 41); !errors.Is(err, model.ErrUnsubscribed) || len(sender.sent) != 0 {
		t.Fatalf("send to an unsubscribed buyer: %v, %d mails", err, len(sender.sent))
	}
	page, err := s.Invitations(ctx, store, 1)
	if err != nil || len(page.Items) != 1 || page.Items[0].Status != "unsubscribed" || page.Items[0].Next != "none" {
		t.Fatalf("list: %+v %v", page, err)
	}
}

// Without a verified provider nothing is sent and nothing is recorded; a provider that could not be
// reached leaves the operation to be continued by the next send, under the same key.
func TestManualSendThroughTheStoreProvider(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	sender := &invitationSender{err: email.ErrTemporary}
	s, db, store, _ := launchService(t, sender, &now)
	binding, _ := completedOrder(t, db, store, now)
	ctx := context.Background()
	actor := audit.Actor{StoreID: store}
	operation := model.InviteOperation(store.String(), binding)
	if _, err := db.Exec(ctx, `UPDATE notification_settings SET verified_revision=0 WHERE true`); err != nil {
		t.Fatal(err)
	}
	var refused *adminerr.Error
	if _, err := s.SendInvitation(ctx, actor, 41); !errors.As(err, &refused) || refused.Status != 409 || refused.Code != "email_provider_required" || len(sender.sent) != 0 {
		t.Fatalf("send without a verified provider: %v", err)
	}
	var receipts int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM review_deliveries WHERE true`).Scan(&receipts); err != nil || receipts != 0 {
		t.Fatalf("receipts without a provider: %d %v", receipts, err)
	}
	if _, err := db.Exec(ctx, `UPDATE notification_settings SET verified_revision=revision WHERE true`); err != nil {
		t.Fatal(err)
	}
	inv, err := s.SendInvitation(ctx, actor, 41)
	if err != nil || inv.Status != "sending" || inv.Next != "send" || len(sender.sent) != 1 {
		t.Fatalf("unreachable provider: %+v %v", inv, err)
	}
	sender.err, sender.result = nil, email.Result{Status: "accepted"}
	inv, err = s.SendInvitation(ctx, actor, 41)
	if err != nil || inv.Status != "sent" || len(sender.sent) != 2 || sender.sent[0].Key != operation || sender.sent[1].Key != operation {
		t.Fatalf("continued send: %+v %v", inv, err)
	}
	sender.result = email.Result{Status: "failed"}
	now = now.Add(25 * time.Hour)
	if inv, err = s.SendInvitation(ctx, actor, 41); err != nil || inv.Resends != 1 || len(sender.sent) != 3 {
		t.Fatalf("refused resend: %+v %v", inv, err)
	}
	deliveries, err := sqlc.New(db).ListReviewDeliveries(ctx)
	if err != nil || len(deliveries) != 1 {
		t.Fatalf("failed deliveries: %+v %v", deliveries, err)
	}
	delivery := deliveries[0]
	if delivery.OperationID != model.ResendOperation(store.String(), binding, 1) || delivery.State != "failed" || delivery.OrderID != 41 || delivery.Customer != "Ada B." {
		t.Fatalf("resend receipt: %+v", delivery)
	}
}

func TestFailedInvitationIdentifiesOrderAndCustomer(t *testing.T) {
	now := time.Now().UTC()
	s, db, store, _ := launchService(t, &invitationSender{result: email.Result{Status: "failed"}}, &now)
	completedOrder(t, db, store, now)
	if _, err := s.SendInvitation(t.Context(), audit.Actor{StoreID: store}, 41); err != nil {
		t.Fatal(err)
	}
	rows, err := s.Deliveries(t.Context(), store)
	if err != nil || len(rows) != 1 || rows[0].OrderID != 41 || rows[0].Customer != "Ada B." {
		t.Fatalf("receipts %+v: %v", rows, err)
	}
}

// R1: a buyer who marked the store's mail as spam gets no review invitation, even one the merchant sends
// by hand; the receipt is terminal like an unsubscribe.
func TestManualSendHonoursTheSuppressionList(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	sender := &invitationSender{result: email.Result{Status: "accepted"}}
	s, db, store, _ := launchService(t, sender, &now)
	completedOrder(t, db, store, now)
	ctx := context.Background()
	if _, err := db.Exec(ctx, `INSERT INTO email_suppressions(address,reason) VALUES('buyer@example.test','complained')`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SendInvitation(ctx, audit.Actor{StoreID: store}, 41); err != nil || len(sender.sent) != 0 {
		t.Fatalf("send to a complained address: %v, %d mails", err, len(sender.sent))
	}
	var state string
	if err := db.QueryRow(ctx, `SELECT state FROM review_deliveries`).Scan(&state); err != nil || state != "suppressed" {
		t.Fatalf("receipt %q %v", state, err)
	}
	if _, err := s.SendInvitation(ctx, audit.Actor{StoreID: store}, 41); !errors.Is(err, model.ErrUnsubscribed) || len(sender.sent) != 0 {
		t.Fatalf("second send: %v", err)
	}
}
