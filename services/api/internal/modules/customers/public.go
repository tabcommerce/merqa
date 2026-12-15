package customers

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

type SavedProfile struct {
	ID    string   `json:"id"`
	Email string   `json:"email"`
	Name  string   `json:"name"`
	Tags  []string `json:"tags"`
}

func (s *Service) SavedProfiles(ctx context.Context, last int64, size int) ([]SavedProfile, int64, error) {
	rows, err := sqlc.New(s.deps.DB).PublicCustomerProfiles(ctx, sqlc.PublicCustomerProfilesParams{LastID: last, PageSize: int32(size + 1)})
	if err != nil {
		return nil, 0, err
	}
	var next int64
	if len(rows) > size {
		rows = rows[:size]
		next = rows[size-1].ID
	}
	out := make([]SavedProfile, len(rows))
	for i, r := range rows {
		out[i] = SavedProfile{ID: s.ID(r.Email), Email: r.Email, Name: r.Name}
		if err := json.Unmarshal(r.Tags, &out[i].Tags); err != nil {
			return nil, 0, err
		}
	}
	return out, next, nil
}

type SavedAddress struct {
	Kind string `json:"kind"`
	CustomerAddress
}

func (s *Service) PublicProfile(ctx context.Context, store uuid.UUID, email string) (Customer, []SavedAddress, error) {
	rows, _, err := s.directory(ctx, store, WorkspaceQuery{Page: 1, PerPage: 1}, []string{email})
	if err != nil {
		return Customer{}, nil, err
	}
	if len(rows) == 0 {
		return Customer{}, nil, ErrNotFound
	}
	c := rows[0]
	if c.profileID == 0 {
		return c, []SavedAddress{}, nil
	}
	addresses, err := sqlc.New(s.deps.DB).PublicCustomerAddresses(ctx, sqlc.PublicCustomerAddressesParams{ProfileID: c.profileID, Email: c.Email})
	if err != nil {
		return Customer{}, nil, err
	}
	out := make([]SavedAddress, len(addresses))
	for i, a := range addresses {
		out[i] = SavedAddress{Kind: a.Kind, CustomerAddress: CustomerAddress{FirstName: a.FirstName, LastName: a.LastName, Company: a.Company, Address1: a.Address1, Address2: a.Address2, City: a.City, State: a.State, Postcode: a.Postcode, Country: a.Country}}
	}
	return c, out, nil
}
