package customdata

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/commerce/business"
)

func (s *Service) CheckCompanyVAT(ctx context.Context, country, taxID string) string {
	return s.deps.Metaobjects.checkVAT(ctx, country, taxID)
}

func (w Metaobjects) checkVAT(ctx context.Context, country, taxID string) string {
	country = strings.ToUpper(strings.TrimSpace(country))
	taxID = strings.TrimSpace(taxID)
	if taxID == "" || !VATApplicable(country) {
		return "not_applicable"
	}
	if w.VAT == nil {
		return "unavailable"
	}
	status, err := w.VAT.Check(ctx, country, taxID)
	if err != nil || status != "valid" && status != "invalid" {
		return "unavailable"
	}
	return status
}

// The registry runs before taking database locks. The revision in the eventual
// UPDATE binds this evidence to the same address and registration number.
func (w Metaobjects) prepareCompanyPolicy(ctx context.Context, c CompanyChange, id, parent, revision int64) (*business.LocationPolicy, error) {
	if c.Delete || c.InitialLocation == nil && (parent == 0 || c.Purchasing == nil && c.TaxID == nil) {
		return nil, nil
	}
	profile, policy := c.CompanyProfile, c.Purchasing
	if first := c.InitialLocation; first != nil {
		profile, policy = first.CompanyProfile, &first.Purchasing
	}
	q := sqlc.New(w.DB)
	// A replay is authenticated against the request digest inside command.
	_, err := q.ReadCustomDataResult(ctx, sqlc.ReadCustomDataResultParams{Operation: "company.save", IdempotencyKey: c.Key})
	if err == nil {
		return nil, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	var out business.LocationPolicy
	var oldTaxID string
	if id != 0 {
		row, err := q.CompanyVATProfile(ctx, sqlc.CompanyVATProfileParams{ID: id, Parent: parent, Revision: revision})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrEditConflict
		}
		if err != nil {
			return nil, err
		}
		if err = json.Unmarshal(row.Purchasing, &out); err != nil {
			return nil, err
		}
		oldTaxID = row.TaxID
	}
	if policy != nil {
		out.CompanyPurchasing = *policy
	}
	if out.Address == nil && out.Buyers == nil && policy == nil {
		return nil, nil
	}
	out.Review = out.RequiresReview()
	if _, ok := out.Validate(); !ok {
		return nil, ErrInvalidEntry
	}
	country := strings.ToUpper(strings.TrimSpace(out.Address["country"]))
	taxID := strings.TrimSpace(value(profile.TaxID, oldTaxID))
	switch {
	case taxID == "" || !VATApplicable(country):
		out.VATStatus, out.VATCheckedAt, out.VATCountry = "", "", ""
	case out.VATCountry != country || taxID != oldTaxID || out.VATStatus == "" || profile.TaxID != nil || out.VATStatus != "valid" && out.ReverseCharge:
		out.VATStatus = w.checkVAT(ctx, country, taxID)
		out.VATCountry = country
		out.VATCheckedAt = time.Now().UTC().Format(time.RFC3339)
	}
	if out.VATStatus != "valid" {
		out.ReverseCharge = false
	}
	return &out, nil
}
