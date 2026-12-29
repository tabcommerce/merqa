package cart

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/storefront/internal/modules/orders"
	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
	"tabcommerce.io/storefront/internal/storeapi"
)

func orderDelivery(o *orders.Order) (bool, *storeapi.CheckoutAcknowledgement) {
	digitalOnly := len(o.Lines) > 0
	var notices []string
	for _, l := range o.Lines {
		digitalOnly = digitalOnly && l.Digital && l.Virtual
		if n := strings.TrimSpace(l.Notice); l.Digital && n != "" && !slices.Contains(notices, n) {
			notices = append(notices, n)
		}
	}
	return digitalOnly, deliveryNotice(notices)
}

// Existing orders keep their stock allocation. An in-flight provider
// payment cannot be replaced with a separate offline payment.
func (s *Service) orderMethods(ctx context.Context, q *sqlc.Queries, store uuid.UUID, o *orders.Order) ([]storeapi.PaymentMethod, error) {
	methods, err := s.checkoutMethods(ctx, q, store)
	if err != nil {
		return nil, err
	}
	digital, _ := orderDelivery(o)
	return slices.DeleteFunc(methods, func(m storeapi.PaymentMethod) bool {
		if o.CompanyCardEligible {
			return m.ID != "merqa_stripe"
		}
		if m.ID == "merqa_test" || digital && m.ID == "cod" {
			return true
		}
		if online[o.PaymentMethod] != "" {
			return m.ID != o.PaymentMethod || m.ID != "merqa_stripe" || o.Source != "admin"
		}
		if online[m.ID] == "" {
			return false
		}
		return m.ID != "merqa_stripe" || o.Source != "admin" || o.OrderState != "pending" || o.PaymentMethod != "" || len(o.Lines) == 0 || o.ProviderReference != "" || o.PaidAt.Valid || o.CancelledAt.Valid
	}), nil
}

func startOrderPayment(ctx context.Context, q *sqlc.Queries, o *orders.Order, method storeapi.PaymentMethod, data []storeapi.KeyValue) (uuid.UUID, error) {
	tender, generation, err := tenderOf(data)
	if err != nil {
		return uuid.Nil, err
	}
	if tender == "" || generation != method.Config["checkout_generation"] {
		return uuid.Nil, errSettingsChanged
	}
	if o.PaymentMethod == method.ID && o.CheckoutID.Valid {
		return uuid.UUID(o.CheckoutID.Bytes), nil
	}
	if o.CompanyCardEligible {
		part, _ := o.CompanyDue()
		id, err := q.StartCompanyCardPayment(ctx, sqlc.StartCompanyCardPaymentParams{OrderID: o.ID, ExpectedVersion: o.Version, Title: method.Title, PaymentPart: part})
		if errors.Is(err, pgx.ErrNoRows) {
			return uuid.Nil, errNotPayable
		}
		return id, err
	}
	id, err := q.StartOrderCardPayment(ctx, sqlc.StartOrderCardPaymentParams{OrderID: o.ID, ExpectedVersion: o.Version, Title: method.Title})
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, errNotPayable
	}
	return id, err
}

func confirmOrderPayment(ctx context.Context, q *sqlc.Queries, o *orders.Order, method string, data []storeapi.KeyValue) error {
	_, notice := orderDelivery(o)
	part, due := o.CompanyDue()
	if part != "" && !confirmedInstalment(data, part, due) {
		return errNotPayable
	}
	amount := strconv.FormatInt(due, 10)
	seen := false
	accepted := false
	for _, entry := range data {
		switch entry.Key {
		case "payment_part":
			if part == "" {
				return errNotPayable
			}
		case "amount_due":
			if seen || entry.Value != amount {
				return errNotPayable
			}
			seen = true
		case "digital_delivery":
			accepted = notice != nil && notice.Proof == entry.Value
		}
	}
	if online[method] != "" && !seen {
		return errNotPayable
	}
	if notice == nil {
		return nil
	}
	if !accepted {
		return &storeapi.CheckoutError{Status: 422, Code: "acknowledgement_required", Message: "Review the current download terms."}
	}
	params, err := json.Marshal(map[string]string{"text": notice.Text, "proof": notice.Proof})
	if err != nil {
		return err
	}
	return q.InsertOrderEvent(ctx, sqlc.InsertOrderEventParams{OrderID: o.ID, Kind: "digital_delivery", Params: params, Body: "Customer accepted digital delivery terms.", EventKey: "delivery:" + notice.Proof})
}
