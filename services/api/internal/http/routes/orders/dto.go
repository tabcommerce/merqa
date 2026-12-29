package orders

import (
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"tabcommerce.io/api/internal/modules/orders"
	platformhttp "tabcommerce.io/platform/http"
)

type OrderSummary orders.OrderSummary

// A profile key is a PostgreSQL bigint. Preserve all digits on the Admin
// wire, including when a draft is read and saved in a browser.
type Order struct {
	orders.Order
	CustomerID string `json:"customer_id" doc:"Customer profile ID in decimal, or 0 without a linked profile."`
}

func parseProfileID(raw string) (int64, error) {
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id < 0 || strconv.FormatInt(id, 10) != raw {
		return 0, huma.Error422UnprocessableEntity("Invalid customer profile ID.")
	}
	return id, nil
}

type RefundInput orders.RefundInput
type OrderShipmentRequest orders.ShipmentInput
type ServiceRequestDecision orders.ServiceRequestDecision
type WorkspaceResult orders.WorkspaceResult
type OrderViews orders.OrderViews
type OrderViewsInput orders.OrderViewsInput
type OrderAnnotations orders.OrderAnnotations
type AnnotationInput orders.AnnotationInput
type OrderBulkAnnotationInput orders.BulkAnnotationInput
type OrderBulkAnnotationResult orders.BulkAnnotationResult
type OrderPackingSlips orders.PackingSlips

// CompanyOrderFilters is shared by the order workspace and the draft list.
// Keep identifiers as decimal strings on the wire to preserve every bigint.
type CompanyOrderFilters struct {
	CompanyID         string `query:"company_id" pattern:"^[1-9][0-9]{0,18}$" doc:"Orders placed for any location of this company. Requires customers.read."`
	CompanyLocationID string `query:"company_location_id" pattern:"^[1-9][0-9]{0,18}$" doc:"Orders placed for this company location. Requires customers.read."`
	company, location int64
}

// Resolve rejects empty or ambiguous selection instead of listing every order.
func (f *CompanyOrderFilters) Resolve(ctx huma.Context) []error {
	u := ctx.URL()
	q := u.Query()
	for _, param := range []struct {
		key, raw string
		target   *int64
	}{
		{"company_id", f.CompanyID, &f.company},
		{"company_location_id", f.CompanyLocationID, &f.location},
	} {
		values := q[param.key]
		if len(values) == 0 && param.raw == "" {
			continue
		}
		id, err := strconv.ParseInt(param.raw, 10, 64)
		if len(values) != 1 || err != nil || id <= 0 || strconv.FormatInt(id, 10) != param.raw {
			return []error{huma.Error422UnprocessableEntity("Expected one positive decimal ID for " + param.key + ".")}
		}
		*param.target = id
	}
	return nil
}

type listInput struct {
	CompanyOrderFilters
	Page       int    `query:"page" minimum:"1" default:"1"`
	PerPage    int    `query:"per_page" minimum:"1" maximum:"100" default:"25"`
	Q          string `query:"q" maxLength:"200" doc:"Order number, customer name or email"`
	Status     string `query:"status" enum:"pending,processing,on-hold,completed,cancelled,refunded,failed,checkout-draft"`
	CustomerID int64  `query:"customer_id" minimum:"0" doc:"Customer profile ID"`
}

type listOutput struct {
	Body platformhttp.Envelope[platformhttp.Connection[OrderSummary]]
}

type idPath struct {
	ID int64 `path:"order_id" minimum:"1"`
}

type orderOutput struct {
	Body platformhttp.Envelope[Order]
}

type statusInput struct {
	ID   int64 `path:"order_id" minimum:"1"`
	Body struct {
		Status string `json:"status" enum:"pending,processing,on-hold,completed,cancelled"`
	}
}

type noteInput struct {
	ID   int64 `path:"order_id" minimum:"1"`
	Body struct {
		Text           string `json:"text" minLength:"1" maxLength:"5000"`
		CustomerNote   bool   `json:"customer_note" doc:"Email it to the customer"`
		IdempotencyKey string `json:"idempotency_key,omitempty" pattern:"^[A-Za-z0-9_-]{16,100}$" doc:"Reuse for retries of the same note: a repeat adds nothing."`
	}
}

type orderNoteInput struct {
	ID   int64 `path:"order_id" minimum:"1"`
	Body struct {
		Text string `json:"text" maxLength:"5000" doc:"Order customer note; empty clears it. May be visible in customer order details."`
	}
}

type refundInput struct {
	ID   int64 `path:"order_id" minimum:"1"`
	Body RefundInput
}

type shipmentInput struct {
	ID   int64 `path:"order_id" minimum:"1"`
	Body OrderShipmentRequest
}

type shipmentPath struct {
	ID         int64 `path:"order_id" minimum:"1"`
	ShipmentID int64 `path:"shipment_id" minimum:"1"`
}

type updateShipmentInput struct {
	ID         int64 `path:"order_id" minimum:"1"`
	ShipmentID int64 `path:"shipment_id" minimum:"1"`
	Body       OrderShipmentRequest
}

type workspaceInput struct {
	CompanyOrderFilters
	IncludeUnmatchedWithdrawals bool   `query:"include_unmatched_withdrawals"`
	Page                        int    `query:"page" minimum:"1" maximum:"100000" default:"1"`
	PerPage                     int    `query:"per_page" minimum:"1" maximum:"100" default:"25"`
	Q                           string `query:"q" maxLength:"200"`
	Payment                     string `query:"payment" enum:"unpaid,pending,partially_paid,paid,partially_refunded,refunded,failed"`
	Fulfillment                 string `query:"fulfillment" enum:"unfulfilled,partially_fulfilled,fulfilled,not_required,unavailable"`
	Service                     string `query:"service" enum:"none,requested,approved,completed,declined"`
	Tag                         string `query:"tag" maxLength:"40"`
	After                       string `query:"after" pattern:"^\\d{4}-\\d{2}-\\d{2}$"`
	Before                      string `query:"before" pattern:"^\\d{4}-\\d{2}-\\d{2}$"`
	Archived                    string `query:"archived" enum:"all,open,archived"`
	Attention                   string `query:"attention" enum:"payment,clear" doc:"payment: orders needing a payment decision; clear: no fulfillment hold or open payment dispute"`
	IncludePaymentAttention     bool   `query:"include_payment_attention" doc:"Add payment_attention (count and newest orders needing a payment decision) to this answer; Home's to-fulfill read"`
}

type paymentAttentionHandleInput struct {
	ID          int64  `path:"order_id" minimum:"1"`
	AttentionID string `path:"attention_id" pattern:"^[a-f0-9]{12}$"`
}

type workspaceOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         platformhttp.Envelope[WorkspaceResult]
}

type viewsOutput struct {
	Body platformhttp.Envelope[OrderViews]
}

type viewsInput struct{ Body OrderViewsInput }

type annotationInput struct {
	ID   int64 `path:"order_id" minimum:"1"`
	Body AnnotationInput
}

type annotationOutput struct {
	Body platformhttp.Envelope[OrderAnnotations]
}

type ManualOrder struct {
	orders.ManualOrder
	CustomerID string `json:"customer_id" pattern:"^(0|[1-9][0-9]{0,18})$"`
}

type ManualOrderInput struct {
	Key             string      `json:"key" format:"uuid"`
	ID              int64       `json:"id" minimum:"0"`
	ExpectedVersion string      `json:"expected_version" maxLength:"64"`
	Order           ManualOrder `json:"order"`
}

type manualSaveInput struct{ Body ManualOrderInput }

type ManualOrderOutcome orders.ManualOutcome

type manualSaveOutput struct {
	Body platformhttp.Envelope[ManualOrderOutcome]
}

type ManualOrderDraft struct {
	ID      int64       `json:"id"`
	Version string      `json:"version"`
	Order   ManualOrder `json:"order"`
}

type manualDraftOutput struct {
	Body platformhttp.Envelope[ManualOrderDraft]
}

type ManualShippingQuote orders.ManualShippingQuote

type manualShippingQuoteInput struct{ Body ManualShippingQuote }

type ManualShippingTax orders.ManualShippingTax

type manualShippingQuoteOutput struct {
	Body platformhttp.Envelope[ManualShippingTax]
}

type shipmentPreviewInput struct {
	Body struct {
		IDs []int64 `json:"ids" minItems:"1" maxItems:"25"`
	}
}

type OrderShipmentPreview orders.ShipmentPreview

type shipmentPreviewOutput struct {
	Body platformhttp.Envelope[OrderShipmentPreview]
}

type OrderBatchShipmentInput orders.BatchShipmentInput

type batchShipmentInput struct{ Body OrderBatchShipmentInput }

type OrderBatchShipmentResult orders.BatchShipmentResult

type batchShipmentOutput struct {
	Body platformhttp.Envelope[OrderBatchShipmentResult]
}

type serviceRequestInput struct {
	ID        int64  `path:"order_id" minimum:"1"`
	RequestID string `path:"request_id" format:"uuid"`
	Body      ServiceRequestDecision
}

type bulkAnnotationInput struct{ Body OrderBulkAnnotationInput }

type bulkAnnotationOutput struct {
	Body platformhttp.Envelope[OrderBulkAnnotationResult]
}

type packingSlipsInput struct {
	Body struct {
		IDs []int64 `json:"ids" minItems:"1" maxItems:"50" uniqueItems:"true"`
	}
}

type packingSlipsOutput struct {
	Body platformhttp.Envelope[OrderPackingSlips]
}
