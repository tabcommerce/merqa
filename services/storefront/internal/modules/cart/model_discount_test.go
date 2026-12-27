package cart

import (
	"errors"
	"maps"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
	"tabcommerce.io/storefront/internal/storeapi"
)

func TestOneQuotaAcrossLogin(t *testing.T) {
	t.Run("company buyer", func(t *testing.T) {
		s := newShop(t)
		product := s.Product("Ticket", "ticket", "3")
		s.Exec(`INSERT INTO commerce.discounts(id,title,method,status,starts_at,definition,per_customer_limit)
            VALUES(1,'First purchase','automatic','active',now(),'{"version":1,"action":{"kind":"fixed","amount_minor":100}}',1)`)
		s.Exec(`INSERT INTO commerce.company_records(id,parent_id,name,purchasing) VALUES
            (90,NULL,'Business','{}'),
            (91,90,'Branch',jsonb_build_object('buyers',jsonb_build_object($1::bigint::text,'ordering'),'terms',30,'flexible',true,'address','{}'::jsonb))`, s.customer)
		_, token := s.add(t, "", product, 1)
		visit := s.visit(token)
		id := "91"
		in := storeapi.CustomerInput{BillingAddress: home, ShippingAddress: home, LocationID: &id}
		if _, _, err := s.svc.UpdateCustomer(t.Context(), visit, in); err == nil {
			t.Fatal("matching guest email authorized company checkout")
		}
		visit.Customer = "ada"
		ch, _, err := s.svc.UpdateCustomer(t.Context(), visit, in)
		if err != nil || len(ch.Locations) != 1 || ch.Cart.DiscountTotal != 100 {
			t.Fatalf("buyer quote: %v", err)
		}
		_, _, err = s.svc.Submit(t.Context(), visit, storeapi.SubmitInput{BillingAddress: home, ShippingAddress: home, LocationID: id, LocationRevision: ch.Locations[0].Revision, ExpectedTotal: ch.Cart.Total, PaymentMethod: "company_terms"})
		if err != nil {
			t.Fatal(err)
		}
		_, token = s.add(t, "", product, 1)
		if s.addressed(t, token).Cart.DiscountTotal != 0 {
			t.Fatal("company purchase did not consume buyer's quota")
		}
	})
	for _, first := range []string{"guest", "account"} {
		t.Run(first, func(t *testing.T) {
			s := newShop(t)
			product := s.Product("Ticket", "ticket", "3")
			s.Exec(`INSERT INTO commerce.discounts(id,title,method,status,starts_at,definition,per_customer_limit)
			 VALUES(1,'First purchase','automatic','active',now(),'{"version":1,"action":{"kind":"fixed","amount_minor":100}}',1)`)
			for step := range 2 {
				_, token := s.add(t, "", product, 1)
				visit := s.visit(token)
				address := maps.Clone(home)
				if (step == 0) == (first == "account") {
					visit.Customer = "ada"
					address["email"] = "delivery@example.test"
				} else {
					address["email"] = "Ada@EXAMPLE.test"
				}
				quote, _, err := s.svc.UpdateCustomer(t.Context(), visit, storeapi.CustomerInput{BillingAddress: address, ShippingAddress: address})
				if err != nil {
					t.Fatal(err)
				}
				if got, want := quote.Cart.DiscountTotal, int64(100*(1-step)); got != want {
					t.Fatalf("checkout %d discount %d, want %d", step, got, want)
				}
				if _, err := s.submit2(t, visit, address, quote.Cart.Total); err != nil {
					t.Fatal(err)
				}
			}
			if s.Count(`SELECT count(*) FROM commerce.orders WHERE customer_id=$1 AND guest_checkout`, s.customer) != 1 ||
				s.Count(`SELECT count(*) FROM commerce.discount_redemptions r JOIN commerce.customers c ON c.discount_subject_id=r.subject_id WHERE c.id=$1`, s.customer) != 1 {
				t.Fatal("quotas and checkout authentication disagree")
			}
		})
	}
}

func TestCompetingDiscountSubjects(t *testing.T) {
	db := discountOrders(t, 50, 5, 1)
	ctx := t.Context()
	// Five distinct profiles, each simultaneously submitting ten orders.
	if _, err := db.Exec(ctx, `
		INSERT INTO commerce.customers(id,email) SELECT n,'user' || n || '@example.test' FROM generate_series(11,15) n;
		UPDATE commerce.orders SET customer_id=11+id%5, guest_checkout=(id%2=0)`); err != nil {
		t.Fatal(err)
	}
	results := make(chan error, 50)
	for i := int64(1); i <= 50; i++ {
		go func() { results <- tryDiscount(t, db, i) }()
	}
	winners := 0
	for range 50 {
		if err := <-results; err == nil {
			winners++
		} else if !errors.Is(err, errDiscountUnavailable) {
			t.Error(err)
		}
	}
	var first int64
	if err := db.QueryRow(ctx, "SELECT min(order_id) FROM commerce.discount_redemptions").Scan(&first); err != nil {
		t.Fatal(err)
	}
	if err := tryDiscount(t, db, first); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "UPDATE commerce.orders SET order_state='failed' WHERE id=$1", first); err != nil {
		t.Fatal(err)
	}
	if err := tryDiscount(t, db, first); !errors.Is(err, errDiscountUnavailable) {
		t.Fatalf("replayed released claim: %v", err)
	}
	var ok bool
	if err := db.QueryRow(ctx, `SELECT count(*)=5 AND count(DISTINCT subject_id)=5 AND count(*) FILTER(WHERE status='claimed')=4
		AND (SELECT used FROM commerce.discount_usage WHERE discount_id=1)=4 FROM commerce.discount_redemptions`).Scan(&ok); err != nil || !ok || winners != 5 {
		t.Fatalf("claims diverged: %d winners, reconciled %v, %v", winners, ok, err)
	}
}

func TestDiscountIdentityIsNotAuthentication(t *testing.T) {
	s := newShop(t)
	product := s.Product("Ticket", "ticket", "3")
	s.Exec(`INSERT INTO commerce.discounts(id,title,method,status,starts_at,definition,per_customer_limit)
	 VALUES(1,'First purchase','automatic','active',now(),'{"version":1,"action":{"kind":"fixed","amount_minor":100}}',1)`)
	_, token := s.add(t, "", product, 1)
	address := maps.Clone(home)
	address["email"] = "new-buyer@example.test"
	// Quoting a new address is read-only. Saving the checkout below is a
	// separate action which may create an active recovery profile.
	ctx := t.Context()
	tx, err := s.DB.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	for _, tc := range []struct {
		email string
		want  int
	}{
		{"", 0}, {"invalid", 0}, {"Ada@Example.test", 1}, {" new-buyer@example.test ", 1},
	} {
		in := quoteInput{state: selection{Lines: []line{{ID: product, Quantity: 1}}, Billing: map[string]any{"email": tc.email}}, now: time.Now()}
		rules, err := loadDiscountRules(ctx, sqlc.New(tx), in, &quote{}, nil)
		if err != nil || len(rules.rules) != tc.want {
			t.Fatalf("discount quote %q: rules=%d, err=%v", tc.email, len(rules.rules), err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if s.Count(`SELECT count(*) FROM commerce.customers WHERE email=$1`, address["email"]) != 0 {
		t.Fatal("guest quote created a profile")
	}
	quote, _, err := s.svc.UpdateCustomer(t.Context(), s.visit(token), storeapi.CustomerInput{BillingAddress: address, ShippingAddress: address})
	if err != nil || quote.Cart.DiscountTotal != 100 {
		t.Fatalf("discount after saving the checkout: %v", err)
	}
	if _, err := s.submit2(t, s.visit(token), address, quote.Cart.Total); err != nil {
		t.Fatal(err)
	}
	if s.Count(`SELECT count(*) FROM commerce.orders o JOIN commerce.customers c ON o.customer_id=c.id
		JOIN commerce.discount_redemptions r ON r.order_id=o.id AND r.subject_id=c.discount_subject_id
		WHERE o.guest_checkout AND c.email=$1`, address["email"]) != 1 {
		t.Fatal("profile matching changed guest status")
	}
	s.Exec(`UPDATE commerce.customers SET email='changed@example.test' WHERE email=$1`, address["email"])
	if s.Count(`SELECT count(*) FROM commerce.discount_redemptions r JOIN commerce.customers c ON c.discount_subject_id=r.subject_id
		WHERE c.email='changed@example.test'`) != 1 {
		t.Fatal("email change reset quota")
	}
	s.Exec(`DELETE FROM commerce.customers WHERE email='changed@example.test'`)
	if s.Count(`SELECT count(*) FROM commerce.discount_redemptions WHERE subject_id IS NULL AND status='claimed' AND to_jsonb(discount_redemptions)::text NOT LIKE '%@%'`) != 1 {
		t.Fatal("erasure must detach the subject without deleting usage")
	}
}

func TestUnresolvedClaimFreezesOnlyLimitedRule(t *testing.T) {
	s := newShop(t)
	product := s.Product("Ticket", "ticket", "3")
	s.Exec(`INSERT INTO commerce.discounts(id,title,method,status,starts_at,definition,per_customer_limit)
	 VALUES(1,'First purchase','automatic','active',now(),'{"version":1,"action":{"kind":"fixed","amount_minor":100}}',1)`)
	s.Exec(`INSERT INTO commerce.orders(id,customer_id,order_state) VALUES (20,$1,'processing'),(21,$1,'pending')`, s.customer)
	s.Exec(`INSERT INTO commerce.discount_usage VALUES(1,1);
	INSERT INTO commerce.discount_redemptions(discount_id,order_id,identity_review) VALUES(1,20,true)`)
	_, token := s.add(t, "", product, 1)
	if s.addressed(t, token).Cart.DiscountTotal != 0 {
		t.Error("uncertain history granted a new quote")
	}
	if err := tryDiscount(t, s.DB, 21); !errors.Is(err, errDiscountUnavailable) {
		t.Fatalf("claim with ambiguous history: %v", err)
	}
	if s.Count(`SELECT used FROM commerce.discount_usage WHERE discount_id=1`) != 1 {
		t.Fatal("failed claim consumed quota")
	}
	s.Exec(`UPDATE commerce.discounts SET per_customer_limit=NULL WHERE id=1`)
	if s.addressed(t, token).Cart.DiscountTotal != 100 {
		t.Fatal("global-only rule was frozen")
	}
}
