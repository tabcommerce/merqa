package publicapi

import (
	"context"
	"errors"
	"strings"

	"tabcommerce.io/api/internal/modules/analytics"
	"tabcommerce.io/api/internal/modules/orders"
	platformhttp "tabcommerce.io/platform/http"
)

func (h *Handler) WithAnalytics(s *analytics.Service) *Handler { h.analytics = s; return h }

type salesArgs struct {
	Today bool   `json:"today,omitempty" doc:"Shop's current calendar day. Omit dates when true."`
	Start string `json:"start,omitempty" format:"date"`
	End   string `json:"end,omitempty" format:"date"`
}
type refundPage struct {
	OrderID int64  `json:"order_id" minimum:"1"`
	Cursor  string `json:"cursor,omitempty" maxLength:"512"`
	PerPage int    `json:"per_page,omitempty" minimum:"1" maximum:"100"`
}
type allocationPage struct {
	OrderID int64 `json:"order_id" minimum:"1"`
	Rule    int64 `json:"after_rule_id,omitempty" minimum:"0"`
	Line    int64 `json:"after_line_id,omitempty" minimum:"0"`
	Limit   int32 `json:"limit,omitempty" minimum:"1" maximum:"100"`
}
type noteArgs struct {
	MCPDraftKey
	OrderID  int64  `json:"order_id" minimum:"1"`
	Text     string `json:"text" minLength:"1" maxLength:"5000"`
	Customer bool   `json:"customer_visible,omitempty" doc:"Default false. True shows this note to the customer."`
}
type statusArgs struct {
	OrderID  int64  `json:"order_id" minimum:"1"`
	Expected string `json:"expected_status" enum:"pending,on-hold,processing,completed,failed"`
	Status   string `json:"status" enum:"pending,on-hold,processing,completed"`
}

type shipmentArgs struct {
	MCPDraftKey
	OrderID  int64                 `json:"order_id" minimum:"1"`
	Items    []orders.ShipmentItem `json:"items" minItems:"1" maxItems:"100" nullable:"false"`
	Carrier  string                `json:"carrier,omitempty" maxLength:"100"`
	Number   string                `json:"tracking_number,omitempty" maxLength:"100"`
	URL      string                `json:"tracking_url,omitempty" pattern:"^https://.+" maxLength:"500"`
	Notify   bool                  `json:"notify_customer,omitempty"`
	Location *int64                `json:"location_id,omitempty" minimum:"0"`
}

func acknowledged(err error) (any, error) {
	if err != nil {
		return nil, err
	}
	return platformhttp.Data(map[string]bool{"ok": true}), nil
}

func (h *Handler) mcpOrders(tools map[string]mcpTool) {
	if h.analytics != nil {
		bindTool(tools, "get_sales_report", "integrationListOrders", "Compare sales, refunds, order counts and top products with the previous period. Amounts in minor units. Defaults to the last 30 shop days including today. Specify today or inclusive dates up to 366 days.", queryTool, func(ctx context.Context, in salesArgs) (any, error) {
			report, err := h.analytics.Sales(ctx, admission(ctx).StoreID, analytics.ReportInput{Today: in.Today, Start: in.Start, End: in.End})
			if errors.Is(err, analytics.ErrReportRange) {
				return nil, platformhttp.NewHumaError(422, "invalid_report_range", err.Error())
			}
			if err != nil {
				return nil, err
			}
			return platformhttp.Data(report), nil
		})
	}
	if h.orders == nil {
		return
	}
	bindTool(tools, "list_order_queue", "integrationListOrders", "Filter orders by payment and fulfillment, search text or inclusive UTC dates. Use unfulfilled and partially_fulfilled for the shipping queue.", queryTool, h.orderQueue)
	bindTool(tools, "get_packing_slips", "integrationGetOrder", "Read price-free packing details and private shipping addresses for up to 50 orders. Check missing IDs.", queryTool, func(ctx context.Context, in struct {
		IDs []int64 `json:"order_ids" minItems:"1" maxItems:"50" uniqueItems:"true" nullable:"false"`
	}) (any, error) {
		slips, err := h.orders.PackingSlips(ctx, admission(ctx).StoreID, in.IDs)
		if errors.Is(err, orders.ErrPackingSlipsInvalid) {
			return nil, invalidEdit()
		}
		if err != nil {
			return nil, orderError(err)
		}
		return platformhttp.Data(map[string]any{"slips": slips.Slips, "missing": slips.Missing}), nil
	})
	bindTool(tools, "list_order_refunds", "integrationListOrderRefunds", "Read posted refunds and line allocations. Does not move money.", queryTool, func(ctx context.Context, in refundPage) (any, error) {
		out, err := h.orderRefunds(ctx, &orderRefundInput{ID: in.OrderID, Cursor: in.Cursor, PerPage: pageSize(in.PerPage)})
		if err != nil {
			return nil, err
		}
		return out.Body, nil
	})
	bindTool(tools, "list_order_discount_allocations", "integrationOrderDiscountAllocations", "Page through discounts applied to order lines. Continue after the last rule and line IDs.", queryTool, func(ctx context.Context, in allocationPage) (any, error) {
		if in.Limit == 0 {
			in.Limit = 50
		}
		out, err := h.orderAllocations(ctx, &orderAllocationPage{ID: in.OrderID, AfterRule: in.Rule, AfterLine: in.Line, Limit: in.Limit})
		if err != nil {
			return nil, err
		}
		return out.Body, nil
	})
	bindTool(tools, "list_order_notes", "integrationGetOrder", "Read order timeline notes. Includes private staff notes. Never forward them to customers.", queryTool, func(ctx context.Context, in orderArgs) (any, error) {
		row, err := h.orders.Get(ctx, admission(ctx).StoreID, in.OrderID)
		if err != nil {
			return nil, orderError(err)
		}
		type note struct {
			ID      int64  `json:"id"`
			Kind    string `json:"kind,omitempty"`
			Text    string `json:"text"`
			Visible bool   `json:"customer_visible"`
			Date    string `json:"date_created"`
		}
		notes := make([]note, 0, len(row.Notes))
		for _, n := range row.Notes {
			notes = append(notes, note{n.ID, n.Kind, n.Text, n.CustomerNote, n.DateCreated})
		}
		return platformhttp.Data(notes), nil
	})
	bindTool(tools, "add_order_note", "mcpWriteOrder", "Confirm adding a private timeline note. Only set customer_visible when explicitly asked to show the text to the customer.", liveCreate, func(ctx context.Context, in noteArgs) (any, error) {
		if strings.TrimSpace(in.Text) == "" {
			return nil, invalidEdit()
		}
		_, err := h.orders.AddNote(ctx, actor(ctx), in.OrderID, in.Text, in.Customer, in.scoped(ctx))
		return acknowledged(orderError(err))
	})
	bindTool(tools, "set_order_status", "mcpWriteOrder", "Confirm a lifecycle transition using current status from get_order. Does not charge, refund, cancel or create a shipment.", changeExisting, func(ctx context.Context, in statusArgs) (any, error) {
		_, err := h.orders.SetStatusAt(ctx, actor(ctx), in.OrderID, in.Expected, in.Status)
		return acknowledged(orderError(err))
	})
	bindTool(tools, "create_shipment", "integrationCreateOrderShipment", "Confirm shipping specified remaining quantities with optional location and tracking. Use get_order for line IDs. Only retry identical requests with the same key.", liveCreate, func(ctx context.Context, in shipmentArgs) (any, error) {
		req := createShipmentInput{ID: in.OrderID}
		req.Body.IdempotencyKey = in.scoped(ctx)
		req.Body.Items, req.Body.LocationID = in.Items, in.Location
		req.Body.Carrier, req.Body.TrackingNumber, req.Body.TrackingURL, req.Body.NotifyCustomer = in.Carrier, in.Number, in.URL, in.Notify
		out, err := h.createShipment(ctx, &req)
		if err != nil {
			return nil, err
		}
		return out.Body, nil
	})
	tools["create_shipment"].definition.Annotations.OpenWorldHint = new(true)
	bindTool(tools, "undo_shipment", "integrationDeleteOrderShipment", "Confirm removing a shipment recorded by this integration. Reopens quantities in Merqa only. Does not cancel a physical parcel.", changeExisting, func(ctx context.Context, in struct {
		OrderID    int64 `json:"order_id" minimum:"1"`
		ShipmentID int64 `json:"shipment_id" minimum:"1"`
	}) (any, error) {
		_, err := h.deleteShipment(ctx, &deleteShipmentInput{ID: in.OrderID, ShipmentID: in.ShipmentID})
		return acknowledged(err)
	})
}

type orderQueueArgs struct {
	MCPSearchArgs
	Payment     string `json:"payment,omitempty" enum:"unpaid,pending,partially_paid,paid,partially_refunded,refunded,failed"`
	Fulfillment string `json:"fulfillment,omitempty" enum:"unfulfilled,partially_fulfilled,fulfilled,not_required"`
	After       string `json:"after,omitempty" format:"date"`
	Before      string `json:"before,omitempty" format:"date"`
}

func (h *Handler) orderQueue(ctx context.Context, in orderQueueArgs) (any, error) {
	if in.Before != "" && in.After > in.Before {
		return nil, invalidEdit()
	}
	page, err := h.orders.Workspace(ctx, admission(ctx).StoreID, orders.WorkspaceQuery{Page: in.page(), PerPage: pageSize(in.PerPage), Q: in.Q, Payment: in.Payment, Fulfillment: in.Fulfillment, After: in.After, Before: in.Before})
	if err != nil {
		return nil, orderError(err)
	}
	type entry struct {
		PublicOrderSummary
		Payment     string `json:"payment"`
		Fulfillment string `json:"fulfillment"`
	}
	rows := make([]entry, 0, len(page.Items))
	for _, item := range page.Items {
		rows = append(rows, entry{publicSummary(item.OrderSummary), item.Payment, item.Fulfillment})
	}
	return platformhttp.List(rows, orderPageInfo(in.page(), pageSize(in.PerPage), orders.Page{Total: page.Total, More: page.TotalMore})), nil
}
