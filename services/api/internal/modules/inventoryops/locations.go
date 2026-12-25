package inventoryops

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

type locationAddress struct {
	State    string `json:"state"`
	City     string `json:"city"`
	Postcode string `json:"postcode"`
	Address  string `json:"address"`
	Phone    string `json:"phone"`
}

func locationInvalid() error {
	return &adminerr.Error{Status: 422, Code: "invalid_location", Message: "Choose a location name and keep the default location active."}
}

func (s *Service) locationRequest(ctx context.Context, phase string, target int64, key string, input *Mutation) (out Receipt, err error) {
	id, err := uuid.Parse(key)
	if err != nil || id == uuid.Nil || target < 0 {
		return out, locationInvalid()
	}
	err = pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if phase == "prepare" {
			_, err := q.PrepareInventoryReceipt(ctx, sqlc.PrepareInventoryReceiptParams{RequestID: id, Action: "location.save", TargetID: target})
			if err != nil {
				return err
			}
		}
		var applied []byte
		var err error
		out, applied, err = lockReceipt(ctx, q, uuid.Nil, id, "location.save", target)
		if err != nil || phase == "prepare" || out.State == "expired" {
			return err
		}
		if input == nil || strings.TrimSpace(input.Name) == "" {
			return locationInvalid()
		}
		intent := []byte(inventoryDigest(input))
		if out.State == "applied" {
			if !bytes.Equal(applied, intent) {
				return &adminerr.ConflictError{}
			}
			return nil
		}
		if err = q.LockInventoryLocations(ctx); err != nil {
			return err
		}
		locs, err := readLocations(ctx, q)
		if err != nil {
			return err
		}
		if locs.ReadOnly {
			return &adminerr.Error{Status: 409, Code: "merqa_inventory_locked", Message: "Inventory is read-only."}
		}
		l := StockLocation{Active: true, FulfillsOnline: true}
		if target > 0 {
			for _, existing := range locs.Items {
				if existing.ID == target {
					l = existing
					break
				}
			}
			if l.ID == 0 {
				return errNoReceipt
			}
			if l.Version != input.ExpectedVersion {
				return &adminerr.ConflictError{}
			}
		}
		l.Name = strings.TrimSpace(input.Name)
		if input.Active != nil {
			l.Active = *input.Active
		}
		if !l.Active && (l.IsDefault || target == 0 && len(locs.Items) == 0) {
			return locationInvalid()
		}
		if target > 0 && !l.Active {
			open, err := q.LocationHasStockDocuments(ctx, target)
			if err != nil {
				return err
			}
			if open {
				return &adminerr.Error{Status: 409, Code: "inventory_conflict", Message: "Close outstanding purchase orders and transfers before deactivating this location."}
			}
		}
		if input.FulfillsOnline != nil {
			l.FulfillsOnline = *input.FulfillsOnline
		}
		for _, pair := range [][2]*string{{input.State, &l.State}, {input.City, &l.City}, {input.CountryCode, &l.CountryCode}, {input.Address, &l.Address}, {input.Phone, &l.Phone}, {input.Postcode, &l.Postcode}} {
			if pair[0] != nil {
				*pair[1] = strings.TrimSpace(*pair[0])
			}
		}
		address, _ := json.Marshal(locationAddress{l.State, l.City, l.Postcode, l.Address, l.Phone})
		if target == 0 {
			target, err = q.CreateInventoryLocation(ctx, sqlc.CreateInventoryLocationParams{Active: l.Active, FulfillsOnline: l.FulfillsOnline, CountryCode: l.CountryCode, Name: l.Name, AddressFields: address})
		} else {
			err = q.UpdateInventoryLocation(ctx, sqlc.UpdateInventoryLocationParams{LocationID: target, Active: l.Active, FulfillsOnline: l.FulfillsOnline, CountryCode: l.CountryCode, Name: l.Name, AddressFields: address})
		}
		if err != nil {
			return err
		}
		err = q.ApplyInventoryReceipt(ctx, sqlc.ApplyInventoryReceiptParams{RequestID: id, ResourceID: target, IntentDigest: intent})
		out.State, out.ResourceID = "applied", target
		return err
	})
	return
}
