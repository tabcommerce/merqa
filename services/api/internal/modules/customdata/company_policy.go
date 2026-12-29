package customdata

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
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

func validateLocationAddresses(first bool, policy *business.CompanyPurchasing, billing map[string]string) error {
	prefix := ""
	if first {
		prefix = "initial_location."
	}
	var invalid InvalidCompanyAddress
	add := func(path string, issues []postal.Issue) {
		for _, issue := range issues {
			issue.Field = prefix + path + "." + issue.Field
			invalid.Fields = append(invalid.Fields, issue)
		}
	}
	if policy != nil && len(policy.Address) > 0 {
		add("purchasing.address", business.ShippingAddressErrors(*policy))
	}
	if len(billing) > 0 {
		add("billing_address", business.FixedAddressErrors(billing))
	}
	if len(invalid.Fields) > 0 {
		return &invalid
	}
	return nil
}

type preparedCompanyPolicy struct {
	business.LocationPolicy
	buyerIDs     []int64
	addsCatalogs bool
}

// An address that predates destination checks must never prevent a merchant
// from revoking access. Keep the entire policy, including registry evidence,
// and allow only removal of entries from the current buyer map.
func onlyRemovesBuyers(old, next business.CompanyPurchasing) bool {
	if next.Buyers == nil || len(next.Buyers) >= len(old.Buyers) {
		return false
	}
	for id, role := range next.Buyers {
		if previous, ok := old.Buyers[id]; !ok || previous != role {
			return false
		}
	}
	old.Buyers = next.Buyers
	return reflect.DeepEqual(old, next)
}

// The registry runs before taking database locks. The revision in the eventual
// UPDATE binds this evidence to the same address and registration number.
func (w Metaobjects) prepareCompanyPolicy(ctx context.Context, c CompanyChange, id, parent, revision int64) (*preparedCompanyPolicy, error) {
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
		return nil, validateLocationAddresses(false, nil, profile.BillingAddress)
	}
	var out preparedCompanyPolicy
	var oldTaxID string
	if id != 0 {
		row, err := q.CompanyVATProfile(ctx, sqlc.CompanyVATProfileParams{ID: id, Parent: parent, Revision: revision})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrEditConflict
		}
		if err != nil {
			return nil, err
		}
		if err = json.Unmarshal(row.Purchasing, &out.LocationPolicy); err != nil {
			return nil, err
		}
		oldTaxID = row.TaxID
		out.SetCatalogs(out.AssignedCatalogs())
	}
	if policy != nil {
		next := *policy
		ids := next.AssignedCatalogs()
		// Single-catalog clients echo the first ID when editing other fields.
		// An explicit list, including [], always replaces the assignment.
		if next.CatalogIDs == nil && next.Catalog == out.Catalog {
			ids = out.CatalogIDs
		}
		if !w.canAssignCatalogs && !slices.Equal(ids, out.CatalogIDs) {
			return nil, ErrCatalogPermission
		}
		next.SetCatalogs(ids)
		if id != 0 && profile.TaxID == nil && profile.BillingAddress == nil && onlyRemovesBuyers(out.CompanyPurchasing, next) {
			out.Buyers = policy.Buyers
			return &out, nil
		}
		// Existing assignments can outlive a currency change. Validate the
		// resulting set when adding, but always allow incremental removal.
		out.addsCatalogs = slices.ContainsFunc(ids, func(id string) bool {
			return !slices.Contains(out.CatalogIDs, id)
		})
		out.CompanyPurchasing = next
	}
	if err := validateLocationAddresses(c.InitialLocation != nil, &out.CompanyPurchasing, profile.BillingAddress); err != nil {
		return nil, err
	}
	if out.Address == nil && out.Buyers == nil && policy == nil {
		return nil, nil
	}
	out.Review = out.RequiresReview()
	var ok bool
	if out.buyerIDs, ok = out.Validate(); !ok {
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
