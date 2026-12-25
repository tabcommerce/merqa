package orders

import (
	"context"
	"encoding/json"
	"errors"
	"net/mail"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

type ContactInput struct {
	ExpectedVersion string       `json:"expected_version" pattern:"^[a-f0-9]{64}$"`
	CustomerID      int64        `json:"customer_id" minimum:"0"`
	Billing         OrderAddress `json:"billing"`
	Shipping        OrderAddress `json:"shipping"`
}

func validAddress(a OrderAddress) bool {
	for _, s := range []string{a.FirstName, a.LastName, a.Company, a.Address1, a.Address2, a.City, a.State, a.Postcode, a.Country, a.Phone, a.Email} {
		if utf8.RuneCountInString(s) > 255 || strings.IndexFunc(s, unicode.IsControl) >= 0 {
			return false
		}
	}
	if a.Email != "" {
		parsed, err := mail.ParseAddress(a.Email)
		if err != nil || parsed.Address != a.Email {
			return false
		}
	}
	return true
}

func (s *Service) UpdateContact(ctx context.Context, actor audit.Actor, id int64, in ContactInput, canLink bool) (Order, error) {
	err := s.locked(ctx, actor.StoreID, id, func(q *sqlc.Queries, o *record) error {
		if in.ExpectedVersion != o.token() {
			return errStale()
		}
		if o.OrderState == "checkout-draft" || o.OrderState == "cancelled" {
			return refuse(409, "order_closed", "This order cannot be edited here.")
		}
		if !validAddress(in.Billing) || !validAddress(in.Shipping) {
			return refuse(422, "invalid_address", "Check the email and address fields.")
		}
		if address(o.ShippingAddress) != in.Shipping && (len(o.fulfillments) > 0 || string(o.PickupPoint) != "null") {
			return refuse(409, "shipping_locked", "A shipment or pickup point already uses this address.")
		}
		if in.CustomerID != o.CustomerID && in.CustomerID != 0 {
			if !canLink {
				return refuse(403, "forbidden", "Customer access is required.")
			}
			c, err := q.AdminOrderCustomer(ctx, in.CustomerID)
			if errors.Is(err, pgx.ErrNoRows) {
				return refuse(422, "customer_not_found", "Choose an existing customer.")
			}
			if err != nil {
				return err
			}
			if !strings.EqualFold(in.Billing.Email, c.Email) {
				return refuse(422, "customer_email_mismatch", "Use the selected customer's email.")
			}
		}
		billing, err := json.Marshal(in.Billing)
		if err != nil {
			return err
		}
		shipping, err := json.Marshal(in.Shipping)
		if err != nil {
			return err
		}
		if err = q.AdminUpdateOrderContact(ctx, sqlc.AdminUpdateOrderContactParams{ID: id, CustomerID: pgtype.Int8{Int64: in.CustomerID, Valid: in.CustomerID > 0}, Billing: billing, Shipping: shipping}); err != nil {
			return err
		}
		_, err = note(ctx, q, o.store, id, "system", "", false, "Order customer or address details updated.", "")
		return err
	})
	s.audit(ctx, actor, audit.Write{Action: "order.contact", ResourceType: "order", ResourceID: ref(id), Request: map[string]any{"customer_id": in.CustomerID}}, err)
	if err != nil {
		return Order{}, err
	}
	return s.readAfterWrite(ctx, actor.StoreID, id)
}
