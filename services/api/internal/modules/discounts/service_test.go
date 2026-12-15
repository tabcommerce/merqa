package discounts

import (
	"context"
	"errors"
	"tabcommerce.io/domain/commerce/pricing"
	"tabcommerce.io/platform/pgtest"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestMarketDiscountEditionBoundary(t *testing.T) {
	scope := []string{"eu"}
	if err := New(Deps{}).authorize(context.Background(), uuid.Nil, 0, &scope); !errors.Is(err, ErrMarketDiscounts) {
		t.Fatalf("OSS scoped write: %v", err)
	}
	if err := New(Deps{MarketDiscounts: true}).authorize(context.Background(), uuid.Nil, 0, &scope); err != nil {
		t.Fatal(err)
	}
	empty := []string{}
	if err := New(Deps{}).authorize(context.Background(), uuid.Nil, 0, &empty); err != nil {
		t.Fatal(err)
	}
}

func TestDiscountCrudValidatesDefinition(t *testing.T) {
	s := New(Deps{DB: pgtest.Pool(t)})
	ctx := context.Background()
	draft := RuleDraft{Title: "Spring", Method: "automatic", Status: "active", StartsAt: time.Now(), Combinable: true}
	if _, err := s.CreateRule(ctx, draft); !errors.Is(err, pricing.ErrDefinition) {
		t.Fatalf("invalid definition: %v", err)
	}
	draft.Definition = pricing.Definition{Version: 1, Action: pricing.Action{Kind: "percent", BasisPoints: 1500}}
	created, err := s.CreateRule(ctx, draft)
	if err != nil {
		t.Fatal(err)
	}
	draft.Title = "Updated"
	updated, err := s.ReplaceRule(ctx, created.ID, created.Revision, draft)
	if err != nil || updated.Title != draft.Title || updated.Revision != created.Revision+1 {
		t.Fatalf("update: %+v %v", updated, err)
	}
	if _, err := s.ReplaceRule(ctx, created.ID, created.Revision, draft); !errors.Is(err, ErrRuleConflict) {
		t.Fatalf("stale revision: %v", err)
	}
	archived, err := s.ArchiveRule(ctx, created.ID, updated.Revision)
	if err != nil || archived.Status != "archived" {
		t.Fatalf("archive: %+v %v", archived, err)
	}
}

func TestCodeBatchAndRiverJobCommitTogether(t *testing.T) {
	db := pgtest.Pool(t)
	s := New(Deps{DB: db})
	ctx := context.Background()
	d, err := s.CreateRule(ctx, RuleDraft{Title: "Codes", Method: "code", Status: "active", StartsAt: time.Now(), Definition: pricing.Definition{Version: 1, Action: pricing.Action{Kind: "free_shipping"}}})
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.CreateCodeBatch(ctx, d.ID, BatchRequest{Total: 10, Length: 8})
	if err != nil || b.ID < 1 || b.Status != "queued" {
		t.Fatalf("queued batch %+v %v", b, err)
	}
	var count int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM river_job WHERE kind='discount_codes' AND args=jsonb_build_object('batch_id',$1::bigint)`, b.ID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("job count %d %v", count, err)
	}
}

func TestSaveRejectsInvalidCEL(t *testing.T) {
	text := "cart."
	d := RuleDraft{Expression: &text, Definition: pricing.Definition{Version: 1, Action: pricing.Action{Kind: "free_shipping"}}}
	_, err := d.encode()
	if !errors.Is(err, ErrExpression) {
		t.Fatalf("invalid expression: %v", err)
	}
}

func TestArchivedCodeCannotRedeemAndCanBeReissued(t *testing.T) {
	db := pgtest.Pool(t)
	s := New(Deps{DB: db})
	ctx := t.Context()
	r, err := s.CreateRule(ctx, RuleDraft{Title: "Codes", Method: "code", Status: "active", StartsAt: time.Now(), Definition: pricing.Definition{Version: 1, Action: pricing.Action{Kind: "free_shipping"}}})
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.IssueCode(ctx, r.ID, r.Revision, "ONE")
	if err != nil {
		t.Fatal(err)
	}
	renamed, err := s.RenameCode(ctx, r.ID, c.Code.ID, c.Revision, "TWO")
	if err != nil {
		t.Fatal(err)
	}
	archived, err := s.ArchiveCode(ctx, r.ID, c.Code.ID, renamed.Revision)
	if err != nil || archived.Code.ArchivedAt == nil {
		t.Fatalf("archive %+v %v", archived, err)
	}
	var matched int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM commerce.discount_codes WHERE discount_id=$1 AND normalized_code=lower('TWO')`, r.ID).Scan(&matched); err != nil || matched != 0 {
		t.Fatalf("archived match %d %v", matched, err)
	}
	replacement, err := s.IssueCode(ctx, r.ID, archived.Revision, "two")
	if err != nil || replacement.Code.ID == archived.Code.ID {
		t.Fatalf("replacement %+v %v", replacement, err)
	}
}

func TestInitialCodeConflictRollsBackRule(t *testing.T) {
	s := New(Deps{DB: pgtest.Pool(t)})
	ctx := t.Context()
	draft := RuleDraft{Title: "Code", Method: "code", Status: "active", StartsAt: time.Now(), Definition: pricing.Definition{Version: 1, Action: pricing.Action{Kind: "free_shipping"}}}
	if _, err := s.CreateRuleWithCode(ctx, draft, "ONE"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateRuleWithCode(ctx, draft, "one"); !errors.Is(err, ErrCodeTaken) {
		t.Fatal(err)
	}
	rows, err := s.ListNativeRules(ctx, 0, 100)
	if err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
}
