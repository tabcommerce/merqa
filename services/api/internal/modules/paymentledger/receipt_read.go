package paymentledger

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	checkoutwire "tabcommerce.io/domain/commerce/pricing/checkout"
)

// ReceiptReader uses the merchant API pool, never the payments DSN. History reads do not contact Woo.
type ReceiptReader struct {
	DB *pgxpool.Pool
}

var ErrReceiptNotFound = errors.New("payment receipt not found")

// Compare checks a capture against the store's own order it paid for, with the invariants Jobs keeps when it
// projects a refund onto that order: the same checkout, payment reference and currency, the order total equal
// to the amount captured, and the order's refunds equal to the refunds projected from this payment. There is
// no second system: a native order that agrees reads "matches".
func (s ReceiptReader) Compare(ctx context.Context, store, id uuid.UUID) (checkoutwire.CaptureComparison, error) {
	if err := verifyIdentity(ctx, s.DB, store, ErrReceiptNotFound); err != nil {
		return checkoutwire.CaptureComparison{}, err
	}
	row, err := sqlc.New(s.DB).GetReceiptComparison(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return checkoutwire.CaptureComparison{}, ErrReceiptNotFound
	}
	if err != nil {
		return checkoutwire.CaptureComparison{}, err
	}
	return compareNative(row), nil
}

func compareNative(row sqlc.GetReceiptComparisonRow) checkoutwire.CaptureComparison {
	switch {
	case !row.WooOrderID.Valid:
		return checkoutwire.CaptureComparison{Result: "in_progress"}
	case !row.OrderFound:
		return checkoutwire.CaptureComparison{Result: "not_found"}
	case !row.SamePurchase:
		return checkoutwire.CaptureComparison{Result: "identity_mismatch"}
	}
	out := checkoutwire.CaptureComparison{Version: row.OrderVersion, Reasons: row.Holds}
	if !row.SameCurrency || !row.Exact {
		out.Result = "native_mismatch"
		return out
	}
	out.Received, out.Refunded = &row.ReceivedMinor, &row.RefundedMinor
	switch {
	case row.ReceivedMinor != row.CapturedMinor:
		out.Result = "capture_mismatch"
	case row.InFlight:
		// The order shows the refund once Jobs projects it; until then the two differ by design.
		out.Result = "refund_pending"
	case row.RefundedMinor != row.Projected:
		out.Result = "refund_mismatch"
	case slices.Contains(row.Holds, "stock_shortfall"):
		out.Result = "stock_shortfall"
	case len(row.Holds) > 0:
		out.Result = "hold"
	default:
		out.Result = "matches"
	}
	return out
}

var ErrAmbiguousOrder = errors.New("multiple receipts for native order")

type ReceiptSummary struct {
	ID            uuid.UUID `json:"id"`
	Source        string    `json:"source" doc:"Recorded original installation; a native order ID is relative to this source."`
	CheckoutID    string    `json:"checkout_id"`
	Provider      string    `json:"provider"`
	Mode          string    `json:"mode"`
	Currency      string    `json:"currency"`
	CurrencyScale *int16    `json:"currency_scale,omitempty"`
	CapturedMinor int64     `json:"captured_minor"`
	RecordedAt    time.Time `json:"recorded_at"`
	WooOrderID    int64     `json:"woo_order_id,omitempty"`
}

type CheckoutReviewContext struct {
	Version       int64    `json:"version"`
	NativeVersion int64    `json:"woo_version"`
	Holds         []string `json:"hold_reasons"`
	Stock         string   `json:"stock"`
	Projection    string   `json:"projection"`
}

type ReceiptLine struct {
	Allocation
	Name string `json:"name,omitempty"`
	Kind string `json:"kind,omitempty" enum:"product,shipping,fee"`
}
type CaptureReceipt struct {
	Review *CheckoutReviewContext `json:"checkout_review,omitempty"`
	ReceiptSummary
	PaymentReference       string                 `json:"payment_reference"`
	ProviderOrder          string                 `json:"provider_order,omitempty"`
	OriginalLines          map[string]ReceiptLine `json:"original_lines,omitempty"`
	Disputes               map[string]string      `json:"disputes"`
	RefundedMinor          int64                  `json:"refunded_minor" doc:"Confirmed money returned, including refunds awaiting Woo projection."`
	UnprojectedRefundMinor int64                  `json:"unprojected_refund_minor" doc:"Subset of refunded_minor without a native Woo refund receipt."`
	PendingRefundMinor     int64                  `json:"pending_refund_minor" doc:"Pending money movement; not deducted from the balance."`
	RefundableMinor        int64                  `json:"refundable_minor" doc:"Maximum remaining allocation for a new refund, before per-line, tax and authorization checks. Zero until original lines are recorded and all previous refunds are resolved and projected."`
	BalanceMinor           int64                  `json:"balance_minor" doc:"Captured minus confirmed refunds. This balance does not authorize a new refund."`
	Funds                  string                 `json:"funds" enum:"captured,partially_refunded,refunded"`
	Stock                  string                 `json:"stock" enum:"unknown"`
	WooProjection          string                 `json:"woo_projection" enum:"unverified,order_id_recorded,original_lines_recorded" doc:"Historical linkage to the original order, not its current native status."`
	FulfillmentEligibility string                 `json:"fulfillment_eligibility" enum:"unknown,shipping_blocked" doc:"Neither result authorizes shipping."`
	OriginalGrant          string                 `json:"original_grant" enum:"active,owner_revoked,provider_refused,unavailable" doc:"Authorization this capture was taken under. Once it is owner_revoked or provider_refused, only an external refund can be recorded and disputes are no longer re-read. unavailable decides nothing."`
}

type RefundReceipt struct {
	ReviewState     string                `json:"review_state,omitempty" enum:"review,confirmed_review" doc:"Blocked recheck or blocked posting of a confirmed refund. Resume the same command after verification."`
	ID              string                `json:"id" doc:"Public history ID, not the command ID."`
	ActorID         uuid.UUID             `json:"actor_id"`
	Kind            string                `json:"kind" enum:"online,external"`
	State           string                `json:"state" enum:"pending,confirmed,projected,failed"`
	AmountMinor     int64                 `json:"amount_minor"`
	Lines           map[string]Allocation `json:"lines"`
	RefundReference string                `json:"refund_reference,omitempty"`
	WooRefundID     int64                 `json:"woo_refund_id,omitempty"`
	CreatedAt       time.Time             `json:"created_at"`
}

func (s ReceiptReader) List(ctx context.Context, store uuid.UUID, orderID int64, after string, limit int32) ([]ReceiptSummary, error) {
	if err := verifyIdentity(ctx, s.DB, store, ErrReceiptNotFound); err != nil {
		return nil, err
	}
	rows, err := sqlc.New(s.DB).ListReceiptCaptures(ctx, sqlc.ListReceiptCapturesParams{WooOrderID: orderID, AfterID: after, PageSize: limit})
	if err != nil {
		return nil, err
	}
	out := make([]ReceiptSummary, len(rows))
	for i, row := range rows {
		out[i] = ReceiptSummary{ID: row.ID, Source: row.Source, CheckoutID: row.CheckoutID, Provider: row.Provider, Mode: row.Mode, Currency: row.Currency, CapturedMinor: row.CapturedMinor, RecordedAt: row.RecordedAt, WooOrderID: row.WooOrderID.Int64}
		if row.CurrencyScale.Valid {
			out[i].CurrencyScale = &row.CurrencyScale.Int16
		}
	}
	return out, nil
}

// Get reads the balance, disputes, recorded original order and requested page of refunds
// at the same snapshot. A confirmation or projection cannot split the money and its receipt.
func (s ReceiptReader) Get(ctx context.Context, store, id uuid.UUID, after string, limit int32) (CaptureReceipt, []RefundReceipt, error) {
	return s.detail(ctx, store, id, 0, after, limit)
}

func (s ReceiptReader) ByOrder(ctx context.Context, store uuid.UUID, order int64, after string, limit int32) (CaptureReceipt, []RefundReceipt, error) {
	if order <= 0 {
		return CaptureReceipt{}, nil, ErrReceiptNotFound
	}
	return s.detail(ctx, store, uuid.Nil, order, after, limit)
}

func (s ReceiptReader) detail(ctx context.Context, store, id uuid.UUID, order int64, after string, limit int32) (CaptureReceipt, []RefundReceipt, error) {
	if err := verifyIdentity(ctx, s.DB, store, ErrReceiptNotFound); err != nil {
		return CaptureReceipt{}, nil, err
	}
	var receipt CaptureReceipt
	var refunds []RefundReceipt
	err := pgx.BeginTxFunc(ctx, s.DB, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if order > 0 {
			matches, err := q.ListReceiptCaptures(ctx, sqlc.ListReceiptCapturesParams{WooOrderID: order, PageSize: 2})
			if err != nil {
				return err
			}
			switch len(matches) {
			case 0:
				return ErrReceiptNotFound
			case 1:
				id = matches[0].ID
			default:
				return ErrAmbiguousOrder
			}
		}
		c, err := q.GetReceiptCapture(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrReceiptNotFound
		}
		if err != nil {
			return err
		}
		receipt = CaptureReceipt{
			ReceiptSummary:   ReceiptSummary{ID: c.ID, Source: c.Source, CheckoutID: c.CheckoutID, Provider: c.Provider, Mode: c.Mode, Currency: c.Currency, CapturedMinor: c.CapturedMinor, RecordedAt: c.RecordedAt, WooOrderID: c.WooOrderID.Int64},
			PaymentReference: c.PaymentReference, ProviderOrder: c.ProviderOrder.String,
			RefundedMinor: c.Refunded, PendingRefundMinor: c.Pending, UnprojectedRefundMinor: c.Unprojected, BalanceMinor: c.CapturedMinor - c.Refunded,
			Funds: "captured", WooProjection: "unverified", Stock: "unknown", FulfillmentEligibility: "unknown", OriginalGrant: c.OriginalGrant,
		}
		if c.CurrencyScale.Valid {
			receipt.CurrencyScale = &c.CurrencyScale.Int16
		}
		if c.WooOrderID.Valid {
			receipt.WooProjection = "order_id_recorded"
		}
		if c.OriginalLines != nil {
			if err := json.Unmarshal(c.OriginalLines, &receipt.OriginalLines); err != nil {
				return err
			}
			if len(receipt.OriginalLines) > 0 {
				receipt.WooProjection = "original_lines_recorded"
				if c.Pending == 0 && c.Unprojected == 0 {
					receipt.RefundableMinor = receipt.BalanceMinor
				}
			}
		}
		if err := json.Unmarshal(c.Disputes, &receipt.Disputes); err != nil {
			return err
		}
		for _, decision := range receipt.Disputes {
			if decision != "cleared" {
				receipt.FulfillmentEligibility = "shipping_blocked"
				break
			}
		}
		if c.Refunded > 0 {
			receipt.Funds = "partially_refunded"
			if c.Refunded >= c.CapturedMinor {
				receipt.Funds = "refunded"
				receipt.FulfillmentEligibility = "shipping_blocked"
			} else if receipt.FulfillmentEligibility != "shipping_blocked" {
				// Once the partial refund matches, the order determines remaining
				// quantities. The receipt itself never authorizes shipping.
				row, err := q.GetReceiptComparison(ctx, id)
				if err != nil {
					return err
				}
				if compareNative(row).Result != "matches" {
					receipt.FulfillmentEligibility = "shipping_blocked"
				}
			}
		}
		review, err := q.ReadCheckoutReviewContext(ctx, id)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if err == nil && review.OrderVersion.Valid {
			receipt.Review = &CheckoutReviewContext{review.AttemptVersion, review.OrderVersion.Int64, review.WooHoldReasons, review.Stock, review.Projection}
			receipt.FulfillmentEligibility = "shipping_blocked"
		}
		rows, err := q.ListReceiptRefunds(ctx, sqlc.ListReceiptRefundsParams{ReceiptID: id, AfterID: after, PageSize: limit})
		if err != nil {
			return err
		}
		refunds = make([]RefundReceipt, len(rows))
		for i, row := range rows {
			r := RefundReceipt{ReviewState: row.ReviewState, ID: row.ID, ActorID: row.ActorID, Kind: row.Kind, State: row.State, AmountMinor: row.AmountMinor, RefundReference: row.RefundReference.String, WooRefundID: row.WooRefundID.Int64, CreatedAt: row.CreatedAt}
			if err := json.Unmarshal(row.Lines, &r.Lines); err != nil {
				return err
			}
			refunds[i] = r
		}
		return nil
	})
	return receipt, refunds, err
}

type PaymentAccount struct {
	Provider          string `json:"provider" enum:"stripe,paypal"`
	Mode              string `json:"mode" enum:"test,live"`
	Generation        string `json:"generation"`
	Source            string `json:"source"`
	Account           string `json:"account"`
	State             string `json:"state" enum:"active,owner_revoked,provider_refused"`
	CheckoutSelection string `json:"checkout_selection" enum:"unselected,selected,disabled"`
}

func (s ReceiptReader) Accounts(ctx context.Context, store uuid.UUID) ([]PaymentAccount, error) {
	if err := verifyIdentity(ctx, s.DB, store, ErrAdminDenied); err != nil {
		return nil, err
	}
	rows, err := sqlc.New(s.DB).ListPaymentAccounts(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]PaymentAccount, 0, len(rows))
	for _, r := range rows {
		out = append(out, PaymentAccount{Provider: r.Provider, Mode: r.Mode, Generation: r.Generation, Source: r.Source, Account: r.Account, State: r.State, CheckoutSelection: r.CheckoutSelection})
	}
	return out, nil
}
