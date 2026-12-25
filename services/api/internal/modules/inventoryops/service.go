// Package inventoryops reads and changes the store's stock by location: the balances the products module
// writes and Storefront sells from, in the store's own PostgreSQL rows.
package inventoryops

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

type Deps struct {
	DB     *pgxpool.Pool
	Record func(context.Context, audit.Actor, audit.Write, error)
}
type Service struct{ deps Deps }

func New(d Deps) *Service { return &Service{deps: d} }

// StockLocation is a named location with its routing address and order
// (inventory-operations.md "Order routing"): Rank orders active locations,
// FulfillsOnline admits it to online-order routing. An inactive location is
// activated again by saving it with active true (ranked last).
type StockLocation struct {
	IsDefault      bool   `json:"is_default"`
	ID             int64  `json:"id"`
	Name           string `json:"name"`
	Active         bool   `json:"active"`
	CountryCode    string `json:"country_code,omitempty"`
	State          string `json:"state,omitempty"`
	City           string `json:"city,omitempty"`
	Postcode       string `json:"postcode,omitempty"`
	Address        string `json:"address,omitempty"`
	Phone          string `json:"phone,omitempty"`
	FulfillsOnline bool   `json:"fulfills_online"`
	// PickupEnabled: the location offers pickup in store (shipping.md "Pickup
	// in store": dormant, nothing writes it).
	PickupEnabled bool   `json:"pickup_enabled"`
	Rank          int    `json:"rank"`
	Version       string `json:"version"`
}

// Locations lists every named location; Version is the ranking version a
// rank write must name.
type Locations struct {
	Items    []StockLocation `json:"items"`
	ReadOnly bool            `json:"read_only"`
	Version  string          `json:"version"`
}

// LocationRank is a complete permutation of the active named locations.
type LocationRank struct {
	IDs             []int64 `json:"ids"`
	ExpectedVersion string  `json:"expected_version"`
}

// ErrRank refuses a ranking that is not a list of distinct location IDs.
var ErrRank = errors.New("List every active location once, in the order orders should use them")

type StockLocationBalance struct {
	LocationID int64  `json:"location_id"`
	Name       string `json:"name"`
	Quantity   int    `json:"quantity"`
}
type StockMovement struct {
	ID          int64  `json:"id"`
	ProductID   int64  `json:"product_id"`
	LocationID  int64  `json:"location_id"`
	Delta       int    `json:"delta"`
	Before      int    `json:"before_quantity"`
	After       int    `json:"after_quantity"`
	NativeTotal int    `json:"native_total"`
	Kind        string `json:"kind"`
	ReferenceID int64  `json:"reference_id"`
	RequestID   string `json:"request_id"`
	Reason      string `json:"reason"`
	CreatedAt   int64  `json:"created_at"`
}
type Stock struct {
	ProductID int64                  `json:"product_id"`
	Name      string                 `json:"name"`
	SKU       string                 `json:"sku"`
	Quantity  int                    `json:"quantity"`
	Version   string                 `json:"version"`
	ReadOnly  bool                   `json:"read_only"`
	Balances  []StockLocationBalance `json:"balances"`
	Movements []StockMovement        `json:"movements"`
}
type StockDocumentLine struct {
	ProductID int64  `json:"product_id"`
	Name      string `json:"name"`
	SKU       string `json:"sku"`
	Quantity  int    `json:"quantity"`
	Received  int    `json:"received"`
}
type StockDocument struct {
	ID            int64               `json:"id"`
	Kind          string              `json:"kind"`
	State         string              `json:"state"`
	SourceID      int64               `json:"source_id"`
	DestinationID int64               `json:"destination_id"`
	Supplier      string              `json:"supplier"`
	Reference     string              `json:"reference"`
	ExpectedDate  string              `json:"expected_date"`
	Version       string              `json:"version"`
	CreatedAt     int64               `json:"created_at"`
	UpdatedAt     int64               `json:"updated_at"`
	Lines         []StockDocumentLine `json:"lines"`
	ReadOnly      bool                `json:"read_only"`
}
type Documents struct {
	Items      []StockDocument `json:"items"`
	NextBefore int64           `json:"next_before"`
	ReadOnly   bool            `json:"read_only"`
}
type Receipt struct {
	RequestID  string `json:"request_id"`
	Action     string `json:"action"`
	TargetID   int64  `json:"target_id"`
	State      string `json:"state" enum:"prepared,running,applied,failed,expired"`
	Deadline   int64  `json:"deadline"`
	ResourceID int64  `json:"resource_id,omitempty"`
	Error      string `json:"error,omitempty"`
}
type StockMutationLine struct {
	ProductID int64 `json:"product_id" minimum:"1"`
	Quantity  int   `json:"quantity" minimum:"1" maximum:"1000000"`
}
type Mutation struct {
	ExpectedVersion string              `json:"expected_version,omitempty" maxLength:"64"`
	Name            string              `json:"name,omitempty" maxLength:"160"`
	Active          *bool               `json:"active,omitempty"`
	CountryCode     *string             `json:"country_code,omitempty" maxLength:"2"`
	State           *string             `json:"state,omitempty" maxLength:"100"`
	City            *string             `json:"city,omitempty" maxLength:"100"`
	Postcode        *string             `json:"postcode,omitempty" maxLength:"20"`
	Address         *string             `json:"address,omitempty" maxLength:"240"`
	Phone           *string             `json:"phone,omitempty" maxLength:"40"`
	FulfillsOnline  *bool               `json:"fulfills_online,omitempty" doc:"Routes online orders to this location; new locations default to true"`
	LocationID      int64               `json:"location_id,omitempty" minimum:"1"`
	Quantity        *int                `json:"quantity,omitempty" minimum:"0" maximum:"1000000"`
	Direction       string              `json:"direction,omitempty" enum:"assign,unassign"`
	Reason          string              `json:"reason,omitempty" maxLength:"240"`
	Kind            string              `json:"kind,omitempty" enum:"purchase,transfer"`
	SourceID        int64               `json:"source_id,omitempty" minimum:"1"`
	DestinationID   int64               `json:"destination_id,omitempty" minimum:"1"`
	Supplier        string              `json:"supplier,omitempty" maxLength:"160"`
	Reference       string              `json:"reference,omitempty" maxLength:"160"`
	ExpectedDate    string              `json:"expected_date,omitempty" maxLength:"10"`
	Lines           []StockMutationLine `json:"lines,omitempty" maxItems:"50"`
	Transition      string              `json:"transition,omitempty" enum:"order,dispatch,receive,cancel,return"`
	ConfirmReturn   bool                `json:"confirm_return,omitempty"`
}

func (s *Service) Read(ctx context.Context, store uuid.UUID, action string, in, out any) error {
	switch action {
	case "documents":
		input, ok := in.(struct {
			Kind   string `json:"kind"`
			Before int64  `json:"before"`
		})
		if !ok || input.Before < 0 || (input.Kind != "purchase" && input.Kind != "transfer") {
			return errInvalidDocument
		}
		data, err := readDocuments(ctx, sqlc.New(s.deps.DB), sqlc.ReadStockDocumentsParams{Kind: documentKind(input.Kind), BeforeID: input.Before})
		return assignResult(out, data, err)
	case "document":
		input, ok := in.(struct {
			ID int64 `json:"id"`
		})
		if !ok || input.ID <= 0 {
			return errInvalidDocument
		}
		data, err := readDocument(ctx, sqlc.New(s.deps.DB), input.ID)
		return assignResult(out, data, err)
	case "locations":
		data, err := s.locations(ctx, store)
		return assignResult(out, data, err)
	case "stock":
		input, ok := in.(struct {
			ID int64 `json:"id"`
		})
		if !ok || input.ID <= 0 {
			return &adminerr.Error{Status: 422, Code: "invalid_inventory_request", Message: "Invalid inventory request."}
		}
		data, err := s.stock(ctx, store, input.ID)
		return assignResult(out, data, err)
	case "receipt":
		input, ok := in.(struct {
			Key string `json:"request_id"`
		})
		if !ok {
			return &adminerr.Error{Status: 422, Code: "invalid_inventory_request", Message: "Invalid inventory request."}
		}
		data, err := s.receipt(ctx, store, input.Key)
		return assignResult(out, data, err)
	}
	return unsupportedInventory()
}

// Rank applies a complete active-location order against the reviewed list version.
func (s *Service) Rank(ctx context.Context, actor audit.Actor, in LocationRank) (Locations, error) {
	seen := map[int64]bool{}
	for _, id := range in.IDs {
		if id < 1 || seen[id] {
			return Locations{}, ErrRank
		}
		seen[id] = true
	}
	if len(in.IDs) == 0 || in.ExpectedVersion == "" {
		return Locations{}, ErrRank
	}
	var out Locations
	err := pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := q.LockInventoryLocations(ctx); err != nil {
			return err
		}
		current, err := readLocations(ctx, q)
		if err != nil {
			return err
		}
		if current.ReadOnly {
			return &adminerr.Error{Status: 409, Code: "merqa_inventory_locked", Message: "Inventory is read-only."}
		}
		if current.Version != in.ExpectedVersion {
			return &adminerr.ConflictError{}
		}
		for _, l := range current.Items {
			if l.Active {
				if !seen[l.ID] {
					return ErrRank
				}
				delete(seen, l.ID)
			}
		}
		if len(seen) != 0 {
			return ErrRank
		}
		if err = q.OffsetInventoryRanks(ctx); err != nil {
			return err
		}
		if err = q.SaveInventoryRanks(ctx, in.IDs); err != nil {
			return err
		}
		out, err = readLocations(ctx, q)
		return err
	})
	if s.deps.Record != nil {
		s.deps.Record(ctx, actor, audit.Write{Action: "inventory.location_rank", ResourceType: "inventory_location", Request: map[string]any{"ids": in.IDs}}, err)
	}
	return out, err
}

func (s *Service) Request(ctx context.Context, actor audit.Actor, phase, action string, target int64, key string, input *Mutation) (Receipt, error) {
	var out Receipt
	var err error
	switch {
	case action == "document.create" || action == "document.transition":
		out, err = s.documentRequest(ctx, actor.StoreID, phase, action, target, key, input)
	case action == "location.save":
		out, err = s.locationRequest(ctx, phase, target, key, input)
	case action == actionCount || action == actionAllocate:
		out, err = s.request(ctx, actor.StoreID, phase, action, target, key, input)
	default:
		err = unsupportedInventory()
	}
	if phase == "apply" && s.deps.Record != nil {
		// A refusal applied nothing; the audit log records a cut-off transaction as unknown.
		auditErr := err
		if err == nil && out.State == "expired" {
			auditErr = errors.New("Inventory operation was not applied")
		}
		s.deps.Record(ctx, actor, audit.Write{Action: audit.OperationAction("inventory", action), ResourceType: "inventory_request", ResourceID: key}, auditErr)
	}
	return out, err
}

func unsupportedInventory() error {
	return &adminerr.Error{Status: 422, Code: "inventory_operation_unsupported", Message: "This inventory operation is unavailable with the current location schema."}
}
