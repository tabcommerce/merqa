package customdata

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"strings"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/commerce/business"
	"tabcommerce.io/domain/commerce/catalogstock"
)

// Companies and their locations have separate identities. A location always has
// a company parent. Renaming a record cannot move it or change its field owner.
type CompanyRecord struct {
	BuyerNames map[string]string           `json:"buyer_names,omitempty"`
	Purchasing *business.CompanyPurchasing `json:"purchasing,omitempty"`
	ID         string                      `json:"id"`
	Parent     string                      `json:"parent"`
	Name       string                      `json:"name"`
	Revision   string                      `json:"revision"`
}
type CompanyPage struct {
	Nodes   []CompanyRecord `json:"nodes"`
	HasMore bool            `json:"has_more"`
}
type CompanyQuery struct {
	Buyer  string `query:"buyer" default:"0" pattern:"^(0|[1-9][0-9]{0,18})$"`
	Parent string `query:"parent" default:"0" pattern:"^(0|[1-9][0-9]{0,18})$"`
	OnlyID string `query:"id" default:"0" pattern:"^(0|[1-9][0-9]{0,18})$"`
	After  string `query:"after" default:"0" pattern:"^(0|[1-9][0-9]{0,18})$"`
	Query  string `query:"q" maxLength:"160"`
}
type CompanyChange struct {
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
	out := CompanyPage{Nodes: []CompanyRecord{}, HasMore: len(rows) > 50}
	for _, r := range rows[:min(50, len(rows))] {
		var names map[string]string
		if err := json.Unmarshal(r.BuyerNames, &names); err != nil {
			return CompanyPage{}, err
		}
		var policy *business.CompanyPurchasing
		if r.Parent > 0 && string(r.Purchasing) != "{}" {
			if err := json.Unmarshal(r.Purchasing, &policy); err != nil {
				return CompanyPage{}, err
			}
		}
		out.Nodes = append(out.Nodes, CompanyRecord{BuyerNames: names, Purchasing: policy, ID: number(r.ID), Parent: number(r.Parent), Revision: number(r.Revision), Name: r.Name})
	}
	return out, err
}
func (w Metaobjects) saveCompany(ctx context.Context, store uuid.UUID, body json.RawMessage) error {
	var c CompanyChange
	if json.Unmarshal(body, &c) != nil || !validName(c.Name) {
		return ErrInvalidEntry
	}
	name := strings.TrimSpace(c.Name)
	id, parent, revision := decimal(c.ID), decimal(c.Parent), decimal(c.ExpectedRevision)
	if id < 0 || parent < 0 || revision < 0 || (id == 0) != (revision == 0) {
		return ErrInvalidEntry
	}
	_, err := w.command(ctx, store, "company.save", c.Key, nil, func(_ pgx.Tx, q *sqlc.Queries) (Version, error) {
		var raw []byte
		if c.Purchasing != nil {
			ids, valid := c.Purchasing.Validate()
			if parent == 0 || !valid {
				return Version{}, ErrInvalidEntry
			}
			count, e := q.CheckCompanyBuyers(ctx, ids)
			if e != nil {
				return Version{}, e
			}
			if count != int64(len(ids)) {
				return Version{}, ErrInvalidEntry
			}
			if c.Purchasing.Catalog != "" {
				catalog := q.CatalogStock()
				shop, e := catalog.NativeShop(ctx)
				if e != nil {
					return Version{}, e
				}
				if _, _, e = catalogstock.LoadBuyerMarket(ctx, catalog, shop, "", nil, c.Purchasing.Catalog); e != nil {
					return Version{}, ErrInvalidEntry
				}
			}
			raw, _ = json.Marshal(c.Purchasing)
		}
		if id == 0 {
			r, e := q.CreateCompanyRecord(ctx, sqlc.CreateCompanyRecordParams{Purchasing: raw, Parent: parent, Name: name})
			return Version(r), e
		}
		r, e := q.RenameCompanyRecord(ctx, sqlc.RenameCompanyRecordParams{Purchasing: raw, Parent: parent, ID: id, Name: name, Revision: revision})
		if e == pgx.ErrNoRows {
			return Version{}, ErrEditConflict
		}
		return Version(r), e
	})
	var fk *pgconn.PgError
	if errors.As(err, &fk) && fk.ConstraintName == "location_catalog" {
		return ErrEditConflict
	}
	return err
}
