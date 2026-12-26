package customers

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"tabcommerce.io/api/internal/adminerr"
)

func TestNormalizeTags(t *testing.T) {
	got, err := NormalizeTags([]string{" VIP ", "vip", "", "  ", "Été\t", "Wholesale B2B", "wholesale b2b"})
	if err != nil || !reflect.DeepEqual(got, []string{"vip", "été", "wholesale b2b"}) {
		t.Fatalf("normalized: %q %v", got, err)
	}
	if _, err := NormalizeTags([]string{strings.Repeat("é", MaxTagLength)}); err != nil {
		t.Fatalf("a tag of exactly %d characters: %v", MaxTagLength, err)
	}
	if _, err := NormalizeTags([]string{strings.Repeat("a", MaxTagLength+1)}); !errors.Is(err, ErrTagTooLong) {
		t.Fatalf("a longer tag: %v", err)
	}
	many := make([]string, MaxTags+1)
	for i := range many {
		many[i] = fmt.Sprint("t", i)
	}
	if _, err := NormalizeTags(many[:MaxTags]); err != nil {
		t.Fatalf("%d tags: %v", MaxTags, err)
	}
	if _, err := NormalizeTags(many); !errors.Is(err, ErrTooManyTags) {
		t.Fatalf("%d tags: %v", MaxTags+1, err)
	}
}

// Customer tags are a field of the customer master row in PostgreSQL: lower-case keys, at most 50 of at
// most 40 characters, held to that form by the table itself, written under the customer's version, and
// filterable through the GIN index. Nothing is kept on a Woo site.
func TestCustomerTagsAreNativeAndFilterable(t *testing.T) {
	h := newHarness(t)
	ada := h.customer(h.store, "ada@example.test", "Ada", "Lovelace", true)
	bob := h.customer(h.store, "bob@example.test", "Bob", "Stone", true)
	h.order(h.store, order{email: "guest@example.test", country: "fr", total: "40.00", paid: true, at: "2026-02-01T10:00:00Z"})
	// The same email and tag on another store never match this store's filter.
	peer := h.customer(h.other, "ada@example.test", "Other", "Store", true)
	if _, err := h.peerDB.Exec(h.ctx, `UPDATE commerce.customers SET tags='["vip"]' WHERE id=$1`, peer); err != nil {
		t.Fatal(err)
	}

	storedTags := func(email string) string {
		t.Helper()
		var tags string
		if err := h.db.QueryRow(h.ctx, `SELECT tags::text FROM commerce.customers WHERE lower(email)=$1`, email).Scan(&tags); err != nil {
			t.Fatalf("tags of %s: %v", email, err)
		}
		return tags
	}
	tagged := func(tag string) []string {
		t.Helper()
		got, err := h.svc.Workspace(h.ctx, h.store, WorkspaceQuery{Page: 1, PerPage: 25, OrderBy: "email", Order: "asc", CustomerFilters: CustomerFilters{Tag: tag}})
		if err != nil {
			t.Fatal(err)
		}
		emails := []string{}
		for _, c := range got.Items {
			emails = append(emails, c.Email)
		}
		if got.Total != len(emails) {
			t.Fatalf("total %d for %d rows", got.Total, len(emails))
		}
		return emails
	}

	// Annotate normalizes what was typed and replaces note and tags under the version.
	before, err := h.svc.Get(h.ctx, h.store, "ada@example.test")
	if err != nil {
		t.Fatal(err)
	}
	after, err := h.svc.Annotate(h.ctx, h.actor, "ada@example.test", "prefers email", []string{" VIP ", "vip", "Été", ""}, before.Version)
	if err != nil || !reflect.DeepEqual(after.Tags, []string{"vip", "été"}) || after.Note != "prefers email" || after.Version == before.Version {
		t.Fatalf("annotated: %+v %v", after, err)
	}
	if got := storedTags("ada@example.test"); got != `["vip", "été"]` {
		t.Fatalf("stored tags: %s", got)
	}
	var conflict *adminerr.ConflictError
	if _, err := h.svc.Annotate(h.ctx, h.actor, "ada@example.test", "", nil, before.Version); !errors.As(err, &conflict) || conflict.CurrentVersion != after.Version {
		t.Fatalf("a stale version must conflict: %v", err)
	}
	if _, err := h.svc.Annotate(h.ctx, h.actor, "ada@example.test", "", []string{strings.Repeat("x", MaxTagLength+1)}, after.Version); !errors.Is(err, ErrTagTooLong) {
		t.Fatalf("a tag over %d characters: %v", MaxTagLength, err)
	}
	if _, err := h.svc.Annotate(h.ctx, h.actor, "stranger@example.test", "", []string{"vip"}, after.Version); !errors.Is(err, ErrNotFound) {
		t.Fatalf("an email that names nobody: %v", err)
	}

	// The filter matches the key however the tag is typed, on this store only.
	if got := tagged("VIP "); !reflect.DeepEqual(got, []string{"ada@example.test"}) {
		t.Fatalf("customers tagged vip: %v", got)
	}
	if got := tagged("été"); !reflect.DeepEqual(got, []string{"ada@example.test"}) {
		t.Fatalf("customers tagged été: %v", got)
	}
	if got := tagged("vi"); len(got) != 0 {
		t.Fatalf("a tag is matched whole, not by prefix: %v", got)
	}

	// Bulk tags: one outcome per customer, each under its own version. A guest keeps the same profile.
	bobBefore, err := h.svc.Get(h.ctx, h.store, "bob@example.test")
	if err != nil {
		t.Fatal(err)
	}
	guest, err := h.svc.Get(h.ctx, h.store, "guest@example.test")
	if err != nil || guest.Registered || guest.MetafieldOwnerID == "" {
		t.Fatalf("guest before: %+v %v", guest, err)
	}
	result, err := h.svc.BulkTags(h.ctx, h.actor, BulkTagsInput{Add: []string{"Wholesale", "vip"}, Remove: []string{"ÉTÉ"}, Customers: []CustomerSelection{
		{ID: h.svc.ID("ada@example.test"), ExpectedVersion: after.Version},
		{ID: h.svc.ID("bob@example.test"), ExpectedVersion: before.Version}, // another customer's version: stale
		{ID: h.svc.ID("guest@example.test"), ExpectedVersion: guest.Version},
		{ID: h.svc.ID("stranger@example.test"), ExpectedVersion: guest.Version},
	}})
	want := []CustomerOutcome{{h.svc.ID("ada@example.test"), "applied"}, {h.svc.ID("bob@example.test"), "conflict"}, {h.svc.ID("guest@example.test"), "applied"}, {h.svc.ID("stranger@example.test"), "not_found"}}
	if err != nil || !reflect.DeepEqual(result.Items, want) {
		t.Fatalf("bulk outcomes: %+v %v", result.Items, err)
	}
	if got := storedTags("ada@example.test"); got != `["vip", "wholesale"]` {
		t.Fatalf("ada after bulk: %s", got)
	}
	if got := storedTags("bob@example.test"); got != `[]` {
		t.Fatalf("a conflicting customer changed: %s", got)
	}
	if got := storedTags("guest@example.test"); got != `["wholesale", "vip"]` {
		t.Fatalf("the guest's new customer row: %s", got)
	}
	if got := tagged("wholesale"); !reflect.DeepEqual(got, []string{"ada@example.test", "guest@example.test"}) {
		t.Fatalf("customers tagged wholesale: %v", got)
	}
	// Annotating a guest does not make them an account, and their orders still are theirs.
	if again, err := h.svc.Get(h.ctx, h.store, "guest@example.test"); err != nil || again.Registered || again.MetafieldOwnerID != guest.MetafieldOwnerID || again.OrdersCount != 1 || again.Name != "Order Name" || again.Version == guest.Version {
		t.Fatalf("guest after: %+v %v", again, err)
	}
	var stranger int
	if err := h.db.QueryRow(h.ctx, `SELECT count(*) FROM commerce.customers WHERE lower(email)='stranger@example.test'`).Scan(&stranger); err != nil || stranger != 0 {
		t.Fatalf("an unknown email got a customer row: %d %v", stranger, err)
	}

	// A customer never ends up with more than 50 tags: the bulk change is rejected for that customer only.
	many := make([]string, 0, MaxTags)
	for i := range MaxTags - 1 {
		many = append(many, fmt.Sprint("t", i))
	}
	full, err := h.svc.Annotate(h.ctx, h.actor, "bob@example.test", "", many, bobBefore.Version)
	if err != nil || len(full.Tags) != MaxTags-1 {
		t.Fatalf("49 tags: %d %v", len(full.Tags), err)
	}
	adaNow, err := h.svc.Get(h.ctx, h.store, "ada@example.test")
	if err != nil {
		t.Fatal(err)
	}
	result, err = h.svc.BulkTags(h.ctx, h.actor, BulkTagsInput{Add: []string{"one-more", "and-another"}, Customers: []CustomerSelection{
		{ID: h.svc.ID("bob@example.test"), ExpectedVersion: full.Version}, {ID: h.svc.ID("ada@example.test"), ExpectedVersion: adaNow.Version}}})
	if err != nil || result.Items[0].Status != "rejected" || result.Items[1].Status != "applied" {
		t.Fatalf("over the tag limit: %+v %v", result.Items, err)
	}

	// The table itself refuses tags that are not in the stored form, whoever writes them.
	for _, bad := range []string{`["VIP"]`, `[" vip"]`, `[""]`, `{"a":1}`, `[1]`, `["` + strings.Repeat("a", MaxTagLength+1) + `"]`} {
		_, err := h.db.Exec(h.ctx, `UPDATE commerce.customers SET tags=$2::jsonb WHERE id=$1`, ada, bad)
		var pg *pgconn.PgError
		if !errors.As(err, &pg) || pg.ConstraintName != "customers_tags_check" {
			t.Fatalf("tags %s were stored: %v", bad, err)
		}
	}
	_ = bob

	// The tag filter is answered by the GIN index. With a store of a few thousand customers of whom few
	// carry the tag, the planner chooses it on its own for the predicate the directory query uses.
	h.exec(`INSERT INTO commerce.customers(email,first_name,last_name,phone,accepts_marketing,tags,metadata)
		SELECT 'bulk'||n||'@example.test','','','',false,jsonb_build_array('segment-'||(n%40)),'{}' FROM generate_series(1,4000) n`)
	h.exec(`ANALYZE commerce.customers`)
	var plan strings.Builder
	err = pgx.BeginFunc(h.ctx, h.db, func(tx pgx.Tx) error {
		rows, err := tx.Query(h.ctx, `EXPLAIN SELECT t.id FROM commerce.customers t WHERE t.tags @> jsonb_build_array($1::text)`, "vip")
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				return err
			}
			plan.WriteString(line + "\n")
		}
		return rows.Err()
	})
	if err != nil || !strings.Contains(plan.String(), "customers_tags_idx") {
		t.Fatalf("the tag filter does not use customers_tags_idx: %v\n%s", err, plan.String())
	}
}
