package customdata

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/commerce/business"
	"tabcommerce.io/domain/commerce/catalogstock"
)

// CompanyIDConflict identifies which external ID the merchant needs to change.
type CompanyIDConflict struct{ InitialLocation bool }

func (*CompanyIDConflict) Error() string { return "This external ID is already in use." }

func companyWriteError(err error, initial bool) error {
	var conflict *pgconn.PgError
	if errors.As(err, &conflict) && conflict.ConstraintName == "company_external_id" {
		return &CompanyIDConflict{InitialLocation: initial}
	}
	return err
}

// Companies and their locations have separate identities. A location always has
// a company parent. Renaming a record cannot move it or change its field owner.
type CompanyRecord struct {
	VATStatus        string                      `json:"vat_status,omitempty" enum:"valid,invalid,unavailable,not_applicable"`
	VATCheckedAt     string                      `json:"vat_checked_at,omitempty"`
	OrderingApproved bool                        `json:"ordering_approved"`
	OrderSummary     *CompanyOrderSummary        `json:"order_summary,omitempty"`
	ExternalID       string                      `json:"external_id,omitempty"`
	Note             string                      `json:"note,omitempty"`
	TaxID            string                      `json:"tax_id,omitempty"`
	BillingAddress   map[string]string           `json:"billing_address,omitempty"`
	MainContactID    string                      `json:"main_contact_id,omitempty"`
	MainContactName  string                      `json:"main_contact_name,omitempty"`
	MainContactEmail string                      `json:"main_contact_email,omitempty"`
	LocationCount    int64                       `json:"location_count"`
	ContactCount     int64                       `json:"contact_count"`
	BuyerEmails      map[string]string           `json:"buyer_emails,omitempty"`
	BuyerNames       map[string]string           `json:"buyer_names,omitempty"`
	Purchasing       *business.CompanyPurchasing `json:"purchasing,omitempty"`
	ID               string                      `json:"id"`
	Parent           string                      `json:"parent"`
	Name             string                      `json:"name"`
	Revision         string                      `json:"revision"`
}
type CompanyOrderSummary struct {
	TotalOrders int64  `json:"total_orders"`
	DraftOrders int64  `json:"draft_orders"`
	TotalSales  string `json:"total_sales"`
	Currency    string `json:"currency"`
}
type CompanyPage struct {
	Nodes   []CompanyRecord `json:"nodes"`
	HasMore bool            `json:"has_more"`
}
type CompanyQuery struct {
	IncludeOrders bool   `json:"-"`
	Buyer         string `query:"buyer" default:"0" pattern:"^(0|[1-9][0-9]{0,18})$"`
	Parent        string `query:"parent" default:"0" pattern:"^(0|[1-9][0-9]{0,18})$"`
	OnlyID        string `query:"id" default:"0" pattern:"^(0|[1-9][0-9]{0,18})$"`
	After         string `query:"after" default:"0" pattern:"^(0|[1-9][0-9]{0,18})$"`
	Query         string `query:"q" maxLength:"160"`
}

// Pointers distinguish a partial update from explicitly clearing a value.
type CompanyProfile struct {
	ExternalID     *string           `json:"external_id,omitempty" maxLength:"100"`
	Note           *string           `json:"note,omitempty" maxLength:"5000"`
	TaxID          *string           `json:"tax_id,omitempty" maxLength:"100"`
	BillingAddress map[string]string `json:"billing_address,omitempty" maxProperties:"10"`
}

type InitialCompanyLocation struct {
	CompanyProfile
	Name       string                     `json:"name" minLength:"1" maxLength:"160"`
	Purchasing business.CompanyPurchasing `json:"purchasing"`
}

type CompanyChange struct {
	CompanyProfile
	MainContactID          *string                     `json:"main_contact_id,omitempty" pattern:"^([1-9][0-9]{0,18})?$"`
	InitialLocation        *InitialCompanyLocation     `json:"initial_location,omitempty"`
	Delete                 bool                        `json:"delete,omitempty"`
	Purchasing             *business.CompanyPurchasing `json:"purchasing,omitempty"`
	ID                     string                      `json:"id" pattern:"^(0|[1-9][0-9]{0,18})$"`
	Parent                 string                      `json:"parent" pattern:"^(0|[1-9][0-9]{0,18})$"`
	Name                   string                      `json:"name" minLength:"1" maxLength:"160"`
	ExpectedRevision       string                      `json:"expected_revision" pattern:"^(0|[1-9][0-9]{0,18})$"`
	ExpectedSchemaRevision string                      `json:"expected_schema_revision" pattern:"^(0|[1-9][0-9]{0,18})$"`
	Key                    string                      `json:"idempotency_key" minLength:"1" maxLength:"100"`
}

func companyRecords(ctx context.Context, q *sqlc.Queries, in CompanyQuery) (CompanyPage, error) {
	if in.Buyer == "" {
		in.Buyer = "0"
	}
	p := sqlc.ListCompanyRecordsParams{Buyer: in.Buyer, Parent: decimal(in.Parent), OnlyID: decimal(in.OnlyID), AfterID: decimal(in.After), Query: in.Query}
	if p.Parent < 0 || p.OnlyID < 0 || p.AfterID < 0 {
		return CompanyPage{}, ErrInvalidEntry
	}
	rows, err := q.ListCompanyRecords(ctx, p)
	if err != nil {
		return CompanyPage{}, err
	}
	out := CompanyPage{Nodes: []CompanyRecord{}, HasMore: len(rows) > 50}
	rows = rows[:min(50, len(rows))]
	var summaries map[int64]*CompanyOrderSummary
	if in.IncludeOrders && len(rows) > 0 {
		summaries, err = companyOrderSummaries(ctx, q, rows)
		if err != nil {
			return CompanyPage{}, err
		}
	}
	for _, r := range rows {
		record := CompanyRecord{
			ID: number(r.ID), Parent: number(r.Parent), Name: r.Name, Revision: number(r.Revision),
			ExternalID: r.ExternalID, Note: r.Note, TaxID: r.TaxID,
			MainContactID: r.MainContactID, MainContactName: r.MainContactName, MainContactEmail: r.MainContactEmail,
			LocationCount: r.LocationCount, ContactCount: r.ContactCount,
			OrderingApproved: r.OrderingApproved, OrderSummary: summaries[r.ID],
		}
		if err := json.Unmarshal(r.BuyerNames, &record.BuyerNames); err != nil {
			return CompanyPage{}, err
		}
		if err := json.Unmarshal(r.BuyerEmails, &record.BuyerEmails); err != nil {
			return CompanyPage{}, err
		}
		if r.Parent > 0 {
			if err := json.Unmarshal(r.BillingAddress, &record.BillingAddress); err != nil {
				return CompanyPage{}, err
			}
			if string(r.Purchasing) != "{}" {
				var policy business.LocationPolicy
				if err := json.Unmarshal(r.Purchasing, &policy); err != nil {
					return CompanyPage{}, err
				}
				policy.SetCatalogs(policy.AssignedCatalogs())
				record.Purchasing = &policy.CompanyPurchasing
				record.VATStatus, record.VATCheckedAt = policy.VATStatus, policy.VATCheckedAt
			}
		}
		out.Nodes = append(out.Nodes, record)
	}
	return out, nil
}

func companyOrderSummaries(ctx context.Context, q *sqlc.Queries, rows []sqlc.ListCompanyRecordsRow) (map[int64]*CompanyOrderSummary, error) {
	shop, err := q.CatalogStock().NativeShop(ctx)
	if err != nil {
		return nil, err
	}
	ids := make([]int64, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
	}
	summaries, err := q.CompanyOrderSummaries(ctx, sqlc.CompanyOrderSummariesParams{Ids: ids, Currency: shop.Currency, PriceDecimals: shop.PriceDecimals})
	if err != nil {
		return nil, err
	}
	byID := make(map[int64]*CompanyOrderSummary, len(summaries))
	for _, s := range summaries {
		byID[s.ID] = &CompanyOrderSummary{TotalOrders: s.TotalOrders, DraftOrders: s.DraftOrders, TotalSales: s.TotalSales, Currency: shop.Currency}
	}
	return byID, nil
}

var ErrCatalogPermission = errors.New("changing catalog assignments requires markets.read")

// SaveCompany passes the request's additional catalog permission to the
// writer on a copy. Editing unrelated customer data needs no markets grant.
func (s Service) SaveCompany(ctx context.Context, actor audit.Actor, body json.RawMessage, out *CompanyRecord, canAssignCatalogs bool) error {
	s.deps.Metaobjects.canAssignCatalogs = canAssignCatalogs
	return s.Write(ctx, actor, "companies/save", body, out)
}

func (w Metaobjects) saveCompany(ctx context.Context, store uuid.UUID, body json.RawMessage) error {
	var c CompanyChange
	if json.Unmarshal(body, &c) != nil || !validName(c.Name) {
		return ErrInvalidEntry
	}
	id, parent, revision := decimal(c.ID), decimal(c.Parent), decimal(c.ExpectedRevision)
	if id < 0 || parent < 0 || revision < 0 || (id == 0) != (revision == 0) || (c.Delete && id == 0) ||
		(c.InitialLocation != nil && (id != 0 || parent != 0 || !validName(c.InitialLocation.Name))) {
		return ErrInvalidEntry
	}
	if c.Delete {
		// There is no live resource to read after a successful delete.
		w.wire.readOp = ""
	}
	if parent == 0 && c.Purchasing != nil {
		return ErrInvalidEntry
	}
	policy, err := w.prepareCompanyPolicy(ctx, c, id, parent, revision)
	if err != nil {
		return err
	}
	var locationPolicy *preparedCompanyPolicy
	if parent != 0 {
		locationPolicy = policy
	}
	_, err = w.command(ctx, store, "company.save", c.Key, c, func(_ pgx.Tx, q *sqlc.Queries) (Version, error) {
		if c.Delete {
			return deleteCompany(ctx, q, sqlc.LockCompanyForDeletionParams{ID: id, Parent: parent, Revision: revision}, w.wire.out.(*CompanyRecord))
		}
		saved, err := saveCompanyRecord(ctx, q, id, parent, revision, c.Name, c.CompanyProfile, c.MainContactID, locationPolicy)
		if err != nil {
			return Version{}, companyWriteError(err, false)
		}
		if loc := c.InitialLocation; loc != nil {
			_, err = saveCompanyRecord(ctx, q, 0, saved.ID, 0, loc.Name, loc.CompanyProfile, nil, policy)
		}
		return saved, companyWriteError(err, true)
	})
	var fk *pgconn.PgError
	if errors.Is(err, pgx.ErrNoRows) || (errors.As(err, &fk) && (fk.ConstraintName == "location_catalog" || fk.ConstraintName == "company_records_main_contact_id_fkey")) {
		return ErrEditConflict
	}
	return err
}

func profileText(s *string) pgtype.Text {
	return pgtype.Text{String: strings.TrimSpace(value(s, "")), Valid: s != nil}
}

func saveCompanyRecord(ctx context.Context, q *sqlc.Queries, id, parent, revision int64, name string, profile CompanyProfile, main *string, policy *preparedCompanyPolicy) (Version, error) {
	if parent == 0 && (policy != nil || profile.TaxID != nil || profile.BillingAddress != nil) || parent != 0 && main != nil {
		return Version{}, ErrInvalidEntry
	}
	params := sqlc.UpdateCompanyRecordParams{ID: id, Parent: parent, Revision: revision, Name: strings.TrimSpace(name),
		ExternalID: profileText(profile.ExternalID), Note: profileText(profile.Note), TaxID: profileText(profile.TaxID)}
	if utf8.RuneCountInString(params.ExternalID.String) > 100 || utf8.RuneCountInString(params.TaxID.String) > 100 ||
		utf8.RuneCountInString(params.Note.String) > 5000 || strings.ContainsRune(params.ExternalID.String+params.Note.String+params.TaxID.String, 0) {
		return Version{}, ErrInvalidEntry
	}
	if a := profile.BillingAddress; a != nil {
		if !business.ValidCompanyAddress(a, len(a) > 0) {
			return Version{}, ErrInvalidEntry
		}
		params.Billing, _ = json.Marshal(a)
	}
	var ids []int64
	if main != nil {
		params.Contact.Valid = true
		if *main != "" {
			params.Contact.Int64 = decimal(*main)
			if params.Contact.Int64 <= 0 {
				return Version{}, ErrInvalidEntry
			}
			ids = []int64{params.Contact.Int64}
		}
	}
	if policy != nil {
		ids = policy.buyerIDs
		if !policy.revocation && len(policy.CatalogIDs) > 0 {
			// Serialize with catalog edits until this location's revision and
			// assignments have been saved. Validation needs no item prices.
			if _, err := q.LockNativeCatalogSettings(ctx); err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return Version{}, ErrInvalidEntry
				}
				return Version{}, err
			}
			catalog := q.CatalogStock()
			shop, err := catalog.NativeShop(ctx)
			if err != nil {
				return Version{}, err
			}
			if _, _, err = catalogstock.LoadBuyerCatalogs(ctx, catalog, shop, "", []int64{0}, policy.CatalogIDs); err != nil {
				if errors.Is(err, catalogstock.ErrUnavailable) {
					return Version{}, ErrInvalidEntry
				}
				return Version{}, err
			}
		}
		params.Purchasing, _ = json.Marshal(policy.LocationPolicy)
	}
	if len(ids) > 0 {
		count, err := q.CheckCompanyBuyers(ctx, ids)
		if err != nil {
			return Version{}, err
		}
		if count != int64(len(ids)) {
			return Version{}, ErrInvalidEntry
		}
	}
	if id == 0 {
		row, err := q.CreateCompanyRecord(ctx, sqlc.CreateCompanyRecordParams{
			Parent: parent, Name: params.Name, Purchasing: params.Purchasing, ExternalID: params.ExternalID.String,
			Note: params.Note.String, Contact: params.Contact.Int64, TaxID: params.TaxID.String, Billing: params.Billing})
		return Version(row), err
	}
	row, err := q.UpdateCompanyRecord(ctx, params)
	return Version(row), err
}

func deleteCompany(ctx context.Context, q *sqlc.Queries, target sqlc.LockCompanyForDeletionParams, out *CompanyRecord) (Version, error) {
	rows, err := q.LockCompanyForDeletion(ctx, target)
	if err != nil {
		return Version{}, err
	}
	if len(rows) == 0 {
		return Version{}, ErrEditConflict
	}
	ids := make([]int64, len(rows))
	keys := make([]string, len(rows))
	for i, r := range rows {
		ids[i], keys[i] = r.ID, number(r.ID)
		if r.ID == target.ID {
			*out = CompanyRecord{ID: keys[i], Parent: number(target.Parent), Name: r.Name, Revision: number(target.Revision)}
		}
	}
	referenced, err := q.CompanyHasOrders(ctx, keys)
	if err != nil {
		return Version{}, err
	}
	if referenced {
		return Version{}, ErrReferenceInUse
	}
	if err := q.DeleteCompanyRecords(ctx, ids); err != nil {
		return Version{}, err
	}
	return Version{ID: target.ID, Revision: target.Revision}, nil
}
