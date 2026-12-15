package stages

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/modules/customers"
)

// WriteCustomer writes one source customer (customers.WriteImportedCustomer).
func WriteCustomer(ctx context.Context, tx pgx.Tx, target int64, raw json.RawMessage, adopt func(held int64) (bool, error)) (int64, error) {
	var item struct {
		Email             string
		FirstName         string `json:"first_name"`
		LastName          string `json:"last_name"`
		Registered        string `json:"registered_at"`
		Marketing         bool   `json:"accepts_marketing"`
		Billing, Shipping customers.ImportAddress
	}
	if err := json.Unmarshal(raw, &item); err != nil {
		return 0, err
	}
	at, err := time.Parse(time.DateTime, item.Registered)
	if err != nil {
		return 0, err
	}
	return customers.WriteImportedCustomer(ctx, tx, target, customers.ImportCustomer{Email: item.Email, FirstName: item.FirstName, LastName: item.LastName, Registered: at, Marketing: item.Marketing, Billing: item.Billing, Shipping: item.Shipping}, adopt)
}
