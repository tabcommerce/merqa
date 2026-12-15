package customers

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

type ImportAddress struct {
	FirstName                                      string `json:"first_name"`
	LastName                                       string `json:"last_name"`
	Address1                                       string `json:"address_1"`
	Address2                                       string `json:"address_2"`
	Company, City, State, Postcode, Country, Phone string
}
type ImportCustomer struct {
	Email, FirstName, LastName string
	Registered                 time.Time
	Marketing                  bool
	Billing, Shipping          ImportAddress
}

// WriteImportedCustomer writes one source customer: target is the customer an earlier run wrote it to, 0
// for a first write. One customer holds an address (customers_email_key), so a first write whose address
// a customer of the store already holds adopts that customer, when adopt allows it (nil allows): their
// name and phone follow the source as for any imported customer, their marketing consent and the day
// they joined stay as the store recorded them. ErrImportEmailTaken, with nothing written, when the
// address belongs to a customer this one may not become.
func WriteImportedCustomer(ctx context.Context, tx pgx.Tx, target int64, in ImportCustomer, adopt func(held int64) (bool, error)) (int64, error) {
	if target < 0 || in.Email == "" || in.Registered.IsZero() {
		return 0, errors.New("invalid historical customer")
	}
	q := sqlc.New(tx)
	// The lock Storefront and the admin take before they give a customer an address: the holder read
	// here is still the holder when the row is written.
	if err := q.LockNativeCustomers(ctx); err != nil {
		return 0, err
	}
	held, err := q.NativeCustomerByEmail(ctx, in.Email)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return 0, err
	}
	adopted := false
	switch {
	case held == 0 || held == target:
	case target != 0:
		// The source moved an imported customer to an address another customer holds here.
		return 0, ErrImportEmailTaken
	default:
		if adopt != nil {
			ok, err := adopt(held)
			if err != nil {
				return 0, err
			}
			if !ok {
				return 0, ErrImportEmailTaken
			}
		}
		target, adopted = held, true
	}
	row, err := q.ImportWooCustomer(ctx, sqlc.ImportWooCustomerParams{TargetID: target, Adopted: adopted, Email: in.Email, FirstName: in.FirstName, LastName: in.LastName, Phone: in.Billing.Phone, Marketing: in.Marketing, Registered: pgtype.Timestamptz{Time: in.Registered, Valid: true}})
	if err != nil {
		return 0, err
	}
	address := func(kind string, previous int64, a ImportAddress) (int64, error) {
		if a == (ImportAddress{}) {
			return 0, nil
		}
		id, err := q.SaveNativeCustomerAddress(ctx, sqlc.SaveNativeCustomerAddressParams{CustomerID: row.ID, AddressID: previous, Kind: kind, FirstName: a.FirstName, LastName: a.LastName, Company: a.Company, Address1: a.Address1, Address2: a.Address2, City: a.City, State: a.State, Postcode: a.Postcode, CountryCode: a.Country})
		if err != nil {
			return 0, err
		}
		return id, q.SetImportedAddressPhone(ctx, sqlc.SetImportedAddressPhoneParams{Phone: a.Phone, CustomerID: row.ID, AddressID: id})
	}
	billing, err := address("billing", row.BillingID, in.Billing)
	if err != nil {
		return 0, err
	}
	previous := row.ShippingID
	if previous == row.BillingID {
		previous = 0
	}
	shipping, err := address("shipping", previous, in.Shipping)
	if err != nil {
		return 0, err
	}
	return row.ID, q.SetImportedDefaultAddresses(ctx, sqlc.SetImportedDefaultAddressesParams{CustomerID: row.ID, BillingID: billing, ShippingID: shipping})
}
