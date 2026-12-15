package discounts

import (
	"errors"
	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/domain/commerce/pricing"
	"testing"
	"time"
)

func TestDraftReceiptCommitsWithCode(t *testing.T) {
	s, a := ruleStore(t, "UTC")
	d := RuleDraft{Title: "Summer", Method: "code", Status: "draft", StartsAt: time.Unix(1700000000, 0).UTC(), Definition: pricing.Definition{Version: 1, Action: pricing.Action{Kind: "percent", BasisPoints: 1000}}}
	const key = "summer-draft-test-key"
	first, err := s.CreateDraftOnce(t.Context(), a.StoreID, key, d, "SUMMER")
	if err != nil || first.ID == 0 || first.Status != "draft" {
		t.Fatal(first, err)
	}
	again, err := s.CreateDraftOnce(t.Context(), a.StoreID, key, d, "SUMMER")
	if err != nil || again.ID != first.ID {
		t.Fatal(again, err)
	}
	if _, err = s.CreateDraftOnce(t.Context(), a.StoreID, key, d, "CHANGE"); !errors.As(err, new(*adminerr.ConflictError)) {
		t.Fatal("intent changed", err)
	}
	if _, err = s.CreateDraftOnce(t.Context(), a.StoreID, key+"2", d, "SUMMER"); !errors.Is(err, ErrCodeTaken) {
		t.Fatal("duplicate", err)
	}
	if _, err = s.CreateDraftOnce(t.Context(), a.StoreID, key+"2", d, "NEW"); err != nil {
		t.Fatal("failed claim did not roll back", err)
	}
	d.Status = "active"
	if _, err = s.CreateDraftOnce(t.Context(), a.StoreID, key+"3", d, "ACTIVE"); err == nil {
		t.Fatal("accepted a live discount")
	}
}
