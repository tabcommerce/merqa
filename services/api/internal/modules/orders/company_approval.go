package orders

import (
	"context"
	"fmt"
	"slices"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/commerce/business"
)

// A storefront quote may contain discounts or fractional prices a manual
// order cannot reproduce. Honor the submitted quote for an unchanged order.
func sameCompanyQuote(ctx context.Context, q *sqlc.Queries, draft *record, in ManualOrder, items []item) (bool, error) {
	old := draft.manualForm().Order
	purchase := business.Snapshot(draft.BusinessPurchase)
	same := purchase != nil && in.purchase != nil && old.LocationID == in.LocationID && old.CustomerID == in.CustomerID &&
		purchase.Revision == in.purchase.Revision && purchase.Exempt() == in.purchase.Exempt() &&
		old.Billing == in.Billing && old.Shipping == in.Shipping && slices.Equal(old.LineItems, in.LineItems)
	if same && in.ShippingLines != nil {
		same = slices.EqualFunc(*old.ShippingLines, *in.ShippingLines, func(a, b ManualShippingLine) bool {
			return a.MethodTitle == b.MethodTitle && a.Amount == b.Amount && (b.Tax == "" || a.Tax == b.Tax)
		})
	}
	if same {
		for i, it := range items {
			if draft.lines[i].OwnerID != it.row.OwnerID {
				return false, failure("The stock owner changed. Review the items before accepting this order.")
			}
		}
		return true, nil
	}
	discounts, err := q.AdminOrderDiscounts(ctx, draft.ID)
	if err != nil {
		return false, err
	}
	if len(discounts) > 0 || rat(draft.DiscountTotal).Sign() != 0 {
		return false, failure("This draft contains checkout discounts. Approve the original quote unchanged or create a new order.")
	}
	return false, nil
}

func (s *Service) approveCompanyQuote(ctx context.Context, q *sqlc.Queries, draft *record, in ManualOrder, stockState string, deducted map[int]int64) ([]int64, error) {
	p := business.Snapshot(draft.BusinessPurchase)
	p.PO = in.purchase.PO
	title := "Payment due"
	if p.Terms > 0 {
		title = fmt.Sprintf("Net %d", p.Terms)
	}
	n, err := q.AdminApproveCompanyQuote(ctx, sqlc.AdminApproveCompanyQuoteParams{ID: draft.ID, Expected: draft.Version, At: stamp(s.now()), NewState: in.Status, StockState: stockState, Purchase: p.Encode(), Title: title, CustomerNote: in.CustomerNote})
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
