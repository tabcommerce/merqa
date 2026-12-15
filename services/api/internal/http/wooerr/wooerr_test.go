package wooerr

import (
	"errors"
	"net/http"
	"testing"

	"tabcommerce.io/api/internal/adminerr"
	platformhttp "tabcommerce.io/platform/http"
)

func TestInventoryChangedReportsCurrentQuantity(t *testing.T) {
	var e *platformhttp.HumaErrorEnvelope
	if !errors.As(Map(&adminerr.InventoryChangedError{Current: 8}), &e) {
		t.Fatal("not a Huma error")
	}
	if e.GetStatus() != http.StatusConflict || e.ErrorBody.Code != "inventory_changed" ||
		len(e.ErrorBody.Details) != 1 || e.ErrorBody.Details[0].Details["current_quantity"] != 8 {
		t.Fatalf("got %d %+v", e.GetStatus(), e.ErrorBody)
	}
}

func TestInventoryLockedError(t *testing.T) {
	var e *platformhttp.HumaErrorEnvelope
	if !errors.As(Map(&adminerr.Error{Status: 409, Code: "merqa_inventory_locked", Message: "Inventory updates are disabled in Settings."}), &e) {
		t.Fatal("not a Huma error")
	}
	if e.GetStatus() != 409 || e.ErrorBody.Code != "inventory_locked" {
		t.Fatalf("got %d %+v", e.GetStatus(), e.ErrorBody)
	}
}

func TestStockCASConflictDoesNotInventCurrentQuantity(t *testing.T) {
	var e *platformhttp.HumaErrorEnvelope
	err := Map(&adminerr.Error{Status: 409, Code: "merqa_v2_stock_conflict"})
	if !errors.As(err, &e) || e.GetStatus() != 409 || len(e.ErrorBody.Details) != 0 {
		t.Fatalf("%+v", e)
	}
}

func TestV2RefusalsPreserveReceiptSemantics(t *testing.T) {
	for _, tc := range []struct {
		code   string
		status int
		want   string
	}{{"merqa_v2_command_conflict", 409, "idempotency_conflict"}, {"merqa_v2_command_completed", 409, "command_receipt_unavailable"}, {"merqa_v2_admin_forbidden", 403, "woo_forbidden"}, {"stock_cas_required", 422, "stock_cas_required"}, {"command_key_required", 422, "command_key_required"}} {
		var got *platformhttp.HumaErrorEnvelope
		err := Map(&adminerr.Error{Status: tc.status, Code: tc.code})
		if !errors.As(err, &got) || got.GetStatus() != tc.status || got.ErrorBody.Code != tc.want {
			t.Errorf("%s: %+v", tc.code, got)
		}
	}
}

func TestRefusalFields(t *testing.T) {
	for _, tc := range []struct {
		code   string
		status int
		data   map[string]any
		want   string
		fields []string
	}{
		{"product_invalid_sku", 400, nil, "sku_taken", []string{"body.sku"}},
		{"rest_invalid_param", 400, map[string]any{"params": map[string]any{"sku": "Invalid", "name": "Required"}}, "unprocessable_entity", []string{"body.name", "body.sku"}},
		{"merqa_bad_request", 400, map[string]any{"field": "variation_id"}, "invalid_request", []string{"body.variation_id"}},
		{"woocommerce_rest_product_invalid_sku", 400, map[string]any{"field": "variations[1].sku"}, "sku_taken", []string{"body.variations[1].sku"}},
	} {
		var e *platformhttp.HumaErrorEnvelope
		err := Map(&adminerr.Error{Status: tc.status, Code: tc.code, Message: "Rejected", Data: tc.data})
		if !errors.As(err, &e) || e.GetStatus() != 422 || e.ErrorBody.Code != tc.want || len(e.ErrorBody.Details) != len(tc.fields) {
			t.Errorf("%s: %+v", tc.code, e)
			continue
		}
		for i, f := range tc.fields {
			if e.ErrorBody.Details[i].Field != f {
				t.Errorf("%s: %+v", tc.code, e.ErrorBody)
			}
		}
	}
}

func TestKnownRetryAndConflictMetadata(t *testing.T) {
	var converted *platformhttp.HumaErrorEnvelope
	if !errors.As(Map(&adminerr.ConflictError{CurrentVersion: "revision-8"}), &converted) || converted.ErrorBody.Details[0].Details["current_version"] != "revision-8" {
		t.Fatal(converted)
	}
	if !errors.As(Map(&adminerr.Error{Status: 429, Code: "upstream_limit", Data: map[string]any{"retry_after": float64(12)}}), &converted) || converted.GetStatus() != 429 || converted.ErrorBody.Details[0].Details["retry_after"] != 12 {
		t.Fatal(converted)
	}
}

func TestWooRejectedPreservesMessage(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"  The storage probe failed.\n", "The storage probe failed."},
		{" \t", "The store refused the request."},
	} {
		var got *platformhttp.HumaErrorEnvelope
		err := Map(&adminerr.Error{Status: 422, Code: "merqa_media", Message: tc.input, Data: map[string]any{"field": "endpoint"}})
		if !errors.As(err, &got) || got.GetStatus() != 422 || got.ErrorBody.Code != "woo_rejected" || got.ErrorBody.Message != tc.want {
			t.Fatalf("got %+v", got)
		}
		if len(got.ErrorBody.Details) != 1 {
			t.Fatalf("got %+v", got.ErrorBody)
		}
		detail := got.ErrorBody.Details[0]
		if detail.Field != "body.endpoint" || detail.Message != tc.input || detail.Details["woo_code"] != "merqa_media" {
			t.Fatalf("detail %+v", detail)
		}
	}
}

func TestCheckoutHoldsRefuseInventoryEdit(t *testing.T) {
	var envelope *platformhttp.HumaErrorEnvelope
	err := Map(&adminerr.Error{Status: 409, Code: "below_holds", Message: "An active checkout holds this stock."})
	if !errors.As(err, &envelope) || envelope.GetStatus() != 409 || envelope.ErrorBody.Code != "below_holds" {
		t.Fatal(err)
	}
}

// A taken URL handle keeps its code and lands on the field it names; content entries name none.
func TestSlugTaken(t *testing.T) {
	for _, tc := range []struct {
		data  map[string]any
		field string
	}{{map[string]any{"field": "slug"}, "body.slug"}, {nil, ""}} {
		var e *platformhttp.HumaErrorEnvelope
		err := Map(&adminerr.Error{Status: 422, Code: "slug_taken", Message: "Another product already uses this URL handle. Choose a different one.", Data: tc.data})
		if !errors.As(err, &e) || e.GetStatus() != 422 || e.ErrorBody.Code != "slug_taken" || e.ErrorBody.Message != "Another product already uses this URL handle. Choose a different one." ||
			len(e.ErrorBody.Details) != 1 || e.ErrorBody.Details[0].Field != tc.field {
			t.Fatalf("%v: %+v", tc.data, e)
		}
	}
}

func TestSupportRemovalRefusalIsForbidden(t *testing.T) {
	var e *platformhttp.HumaErrorEnvelope
	err := Map(&adminerr.Error{Status: 403, Code: "support_forbidden", Message: "Denied"})
	if !errors.As(err, &e) || e.GetStatus() != http.StatusForbidden || e.ErrorBody.Code != "support_forbidden" {
		t.Fatal(err)
	}
}
