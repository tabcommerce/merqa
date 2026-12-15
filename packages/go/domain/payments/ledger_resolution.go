package payments

const Replenish Operation = "replenish"
const ApproveDiscrepancy Operation = "approve_discrepancy"

// ResolveReview consumes a separately journaled merchant decision only after
// the original capture, native command receipt and current Woo state agree.
func (l *Ledger) ResolveReview(a Attempt, version uint64, op Operation, before Holds, after Native) error {
	if !a.same(l.attempt) || version != l.version || l.funds != Captured || l.work.Command.ID != "" || l.nativePending.ID != "" || l.providerPending.ID != "" || l.Axes().Holds != before || !after.confirms(SettlePaid) {
		return ErrConflict
	}
	var reason Holds
	switch op {
	case Replenish:
		if l.native.Stock != Shortfall {
			return ErrConflict
		}
		reason = StockShortfall
	case ApproveDiscrepancy:
		if l.native.Woo != Mismatch && before&ManualReview == 0 {
			return ErrConflict
		}
		reason = ManualReview
	default:
		return ErrConflict
	}
	if before&reason == 0 || after.Holds != before&^reason {
		return ErrConflict
	}
	l.holds = after.Holds
	l.native = after
	l.projected = SettlePaid
	l.version++
	return nil
}
