// Package commerce manages commercial settings for the store.
package commerce

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

type Choice struct {
	Value string `json:"value"`
	Label string `json:"label"`
}
type Field struct {
	ID           string  `json:"id"`
	Label        string  `json:"label"`
	Help         string  `json:"help"`
	Type         string  `json:"type"`
	Value        string  `json:"value"`
	DefaultValue *string `json:"default_value,omitempty"`
	// PreviewURL is an image field's medium-size preview (commerce-settings.md "Brand").
	PublicationState string   `json:"publication_state,omitempty" enum:"public,protected,unpublished,none"`
	PreviewURL       string   `json:"preview_url,omitempty"`
	Readonly         bool     `json:"readonly"`
	Choices          []Choice `json:"choices"`
}
type Snapshot struct {
	Group   string  `json:"group"`
	Version string  `json:"version"`
	Fields  []Field `json:"fields"`
}
type Mutation struct {
	ConfirmCurrencyChange bool              `json:"confirm_currency_change,omitempty"`
	Version               string            `json:"expected_version"`
	Key                   string            `json:"idempotency_key"`
	Values                map[string]string `json:"values"`
}
type Deps struct {
	DB *pgxpool.Pool

	Record func(context.Context, audit.Actor, audit.Write, error)
	// Rename sets the platform store's name. The admin shows the Brand name, so a saved Brand name renames the store.
	Rename func(ctx context.Context, store uuid.UUID, name string) error
}
type Service struct{ deps Deps }

func New(d Deps) *Service { return &Service{deps: d} }

// ErrInvalidLayout is a checkout field arrangement outside the contract's limits.
var ErrInvalidLayout = errors.New("invalid checkout field layout")

// MaxLayoutIDs bounds each list of the checkout field arrangement.
const MaxLayoutIDs = 40

// CheckoutFields is the store's additional checkout fields and their arrangement.
func (s *Service) CheckoutFields(ctx context.Context, store uuid.UUID) (CheckoutFields, error) {
	raw, err := sqlc.New(s.deps.DB).GetCheckoutFieldSettings(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		raw, err = []byte("{}"), nil
	}
	return checkoutFields(raw, err)
}

func checkoutFields(raw []byte, err error) (CheckoutFields, error) {
	out := CheckoutFields{Fields: []CheckoutField{}, Order: []string{}, Hidden: []string{}}
	if err != nil {
		return out, err
	}
	err = json.Unmarshal(raw, &out)
	return out, err
}

// SaveCheckoutFields stores the store's arrangement of additional checkout
// fields (checkout-layout.md "Field editor and visibility"): each list at
// most 40 distinct ids of 1–200 bytes. The audit keeps the counts only.
func (s *Service) SaveCheckoutFields(ctx context.Context, actor audit.Actor, in CheckoutFieldLayout) (CheckoutFields, error) {
	if in.Order == nil {
		in.Order = []string{}
	}
	if in.Hidden == nil {
		in.Hidden = []string{}
	}
	for name, ids := range map[string][]string{"order": in.Order, "hidden": in.Hidden} {
		if len(ids) > MaxLayoutIDs {
			return CheckoutFields{}, fmt.Errorf("%w: %s holds at most %d field ids", ErrInvalidLayout, name, MaxLayoutIDs)
		}
		seen := map[string]bool{}
		for _, id := range ids {
			if id == "" || len(id) > 200 || seen[id] {
				return CheckoutFields{}, fmt.Errorf("%w: %s entries are distinct field ids of 1 to 200 bytes", ErrInvalidLayout, name)
			}
			seen[id] = true
		}
	}
	layout, err := json.Marshal(in)
	if err != nil {
		return CheckoutFields{}, err
	}
	raw, err := sqlc.New(s.deps.DB).SaveCheckoutFieldSettings(ctx, layout)
	out, err := checkoutFields(raw, err)
	s.deps.Record(ctx, actor, audit.Write{Action: "commerce.checkout_fields", ResourceType: "commerce_settings", After: map[string]int{"ordered": len(in.Order), "hidden": len(in.Hidden)}}, err)
	return out, err
}

type CheckoutField struct {
	Key         string `json:"key"`
	Label       string `json:"label"`
	Type        string `json:"type"`
	Location    string `json:"location" enum:"contact,address,order"`
	Required    bool   `json:"required"`
	Hidden      bool   `json:"hidden"`
	Conditional bool   `json:"conditional"`
}

// CheckoutFields is the store's additional checkout fields and its
// arrangement of them (checkout-layout.md "Field editor and visibility").
type CheckoutFields struct {
	Fields []CheckoutField `json:"fields"`
	// Order lists field ids shown first within their location; Hidden, optional fields the store hides.
	Order  []string `json:"order"`
	Hidden []string `json:"hidden"`
}

// CheckoutFieldLayout is what the store saves: at most 40 distinct ids each.
type CheckoutFieldLayout struct {
	Order  []string `json:"order"`
	Hidden []string `json:"hidden"`
}
