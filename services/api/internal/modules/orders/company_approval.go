package orders

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/commerce/business"
)

// Storefront drafts never enter the manual order rewrite path. The location
// was locked and the buyer reauthorized by applyCompanyPolicy. A new revision
// alone (for example, a private note) does not invalidate the quote.
func (s *Service) saveCompanyQuote(ctx context.Context, tx pgx.Tx, q *sqlc.Queries, store uuid.UUID, draft *record, in ManualOrder, submittedShipping OrderAddress, key uuid.UUID, want []byte) (int64, error) {
	old := draft.manualForm().Order
	p, current := business.Snapshot(draft.BusinessPurchase), in.purchase
	if p.Terms != current.Terms || p.Review != current.Review || p.Catalog != current.Catalog || p.TaxExempt != current.TaxExempt || p.ReverseCharge != current.ReverseCharge || p.DepositPercent != current.DepositPercent {
		return 0, failure("Company payment, catalog, review or tax terms changed. Restore the original terms or request a new checkout.")
	}
	if !slices.Equal(old.LineItems, in.LineItems) || old.Billing != in.Billing {
		return 0, failure("Keep the original checkout items and billing address. Create a new order for these changes.")
	}
	if in.ShippingLines != nil && !slices.EqualFunc(*old.ShippingLines, *in.ShippingLines, func(a, b ManualShippingLine) bool {
		return a.MethodTitle == b.MethodTitle && rat(a.Amount).Cmp(rat(b.Amount)) == 0 && (b.Tax == "" || rat(a.Tax).Cmp(rat(b.Tax)) == 0)
	}) {
		return 0, failure("Keep the original checkout shipping charges or create a new order.")
	}
	settings, err := q.AdminOrderSettings(ctx)
	if err != nil {
		return 0, err
	}
	items, err := manualItems(ctx, q, in, settings.ManageStockEnabled)
	if err != nil {
		return 0, err
	}
	physical := false
	for i, it := range items {
		if draft.lines[i].OwnerID != it.row.OwnerID || draft.lines[i].Virtual != it.row.Virtual {
			return 0, failure("The stock owner or shipping requirement changed. Review the items before accepting this order.")
		}
		physical = physical || !it.row.Virtual
	}
	// A fixed location may supply an address even for a digital order. The
	// checkout intentionally left that order's shipping address empty.
	patch := []byte("{}")
	if physical {
		original := old.Shipping
		if submittedShipping != in.Shipping {
			return 0, failure("Keep the original fixed shipping address for this checkout.")
		}
		if original != in.Shipping {
			original.Address1, original.Address2 = in.Shipping.Address1, in.Shipping.Address2
			if original != in.Shipping || strings.TrimSpace(original.Address1) == "" || pickupPoint(draft.PickupPoint) != nil || in.fixedShipping {
				return 0, failure("Only a street correction within the same delivery area is allowed on a checkout draft. Create a new order to change the destination.")
			}
			patch, err = json.Marshal(map[string]string{"address_1": original.Address1, "address_2": original.Address2})
			if err != nil {
				return 0, err
			}
		}
	}
	stockState := "none"
	var plan []plannedRow
	var deducted map[int]int64
	var moves []movement
	if in.Status == "pending" {
		plan, deducted, moves, err = s.reserve(ctx, tx, q, items)
		if err != nil {
			return 0, err
		}
		if len(moves) > 0 {
			stockState = "reduced"
		}
	}
	ids, err := s.approveCompanyQuote(ctx, q, draft, in, stockState, deducted, patch)
	if err != nil {
		return 0, err
	}
	return finishManual(ctx, tx, q, store, draft.ID, in.Status, plan, ids, moves, key, want)
}

func (s *Service) approveCompanyQuote(ctx context.Context, q *sqlc.Queries, draft *record, in ManualOrder, stockState string, deducted map[int]int64, patch []byte) ([]int64, error) {
	p := business.Snapshot(draft.BusinessPurchase)
	p.PO = in.purchase.PO
	title := "Payment due"
	if p.Terms > 0 {
		title = fmt.Sprintf("Net %d", p.Terms)
	}
	n, err := q.AdminApproveCompanyQuote(ctx, sqlc.AdminApproveCompanyQuoteParams{ShippingPatch: patch, ID: draft.ID, Expected: draft.Version, At: stamp(s.now()), NewState: in.Status, StockState: stockState, Purchase: p.Encode(), Title: title, CustomerNote: in.CustomerNote})
	if err != nil {
		return nil, err
	}
	if n != 1 {
		return nil, errStale()
	}
	ids := make([]int64, len(draft.lines))
	reserve := sqlc.AdminReserveCompanyLinesParams{OrderID: draft.ID}
	for i, line := range draft.lines {
		ids[i] = line.ID
		if qty := deducted[i]; qty != 0 {
			reserve.LineIds = append(reserve.LineIds, line.ID)
			reserve.Quantities = append(reserve.Quantities, int32(qty))
		}
	}
	if len(reserve.LineIds) > 0 {
		n, err = q.AdminReserveCompanyLines(ctx, reserve)
		if err != nil {
			return nil, err
		}
		if n != int64(len(reserve.LineIds)) {
			return nil, errStale()
		}
	}
	if in.Status == "pending" {
		err = q.AdminDeleteOrderPlan(ctx, draft.ID)
	}
	return ids, err
}
