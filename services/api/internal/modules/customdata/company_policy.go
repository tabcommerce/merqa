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
	"tabcommerce.io/domain/commerce/postal"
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

type InvalidCompanyAddress struct {
	Fields []postal.Issue
}

func (*InvalidCompanyAddress) Error() string {
	return "Correct the company location address before saving."
}
func (*InvalidCompanyAddress) Unwrap() error { return ErrInvalidEntry }

func validateFixedAddresses(first bool, policy *business.CompanyPurchasing, billing map[string]string) error {
	prefix := ""
	if first {
		prefix = "initial_location."
	}
	var invalid InvalidCompanyAddress
	check := func(path string, a map[string]string) {
		if len(a) == 0 {
			return
		}
		for _, issue := range business.FixedAddressErrors(a) {
			issue.Field = prefix + path + "." + issue.Field
			invalid.Fields = append(invalid.Fields, issue)
		}
	}
	if policy != nil && !policy.Flexible {
		check("purchasing.address", policy.Address)
	}
	check("billing_address", billing)
	if len(invalid.Fields) > 0 {
		return &invalid
	}
	return nil
}

// The registry runs before taking database locks. The revision in the eventual
// UPDATE binds this evidence to the same address and registration number.
func (w Metaobjects) prepareCompanyPolicy(ctx context.Context, c CompanyChange, id, parent, revision int64) (*business.LocationPolicy, error) {
	if c.Delete || c.InitialLocation == nil && (parent == 0 || c.Purchasing == nil && c.TaxID == nil && c.BillingAddress == nil) {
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
	if policy == nil && profile.TaxID == nil {
		return nil, validateFixedAddresses(false, nil, profile.BillingAddress)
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
	if err := validateFixedAddresses(c.InitialLocation != nil, &out.CompanyPurchasing, profile.BillingAddress); err != nil {
		return nil, err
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
