package customdata

import (
	"context"
	"encoding/json"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"strings"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

// Companies and their locations have separate identities. A location always has
// a company parent. Renaming a record cannot move it or change its field owner.
type CompanyRecord struct {
	ID       string `json:"id"`
	Parent   string `json:"parent"`
	Name     string `json:"name"`
	Revision string `json:"revision"`
}
type CompanyPage struct {
	Nodes   []CompanyRecord `json:"nodes"`
	HasMore bool            `json:"has_more"`
}
type CompanyQuery struct {
	Parent string `query:"parent" default:"0" pattern:"^(0|[1-9][0-9]{0,18})$"`
	OnlyID string `query:"id" default:"0" pattern:"^(0|[1-9][0-9]{0,18})$"`
	After  string `query:"after" default:"0" pattern:"^(0|[1-9][0-9]{0,18})$"`
	Query  string `query:"q" maxLength:"160"`
}
type CompanyChange struct {
	ID                     string `json:"id" pattern:"^(0|[1-9][0-9]{0,18})$"`
	Parent                 string `json:"parent" pattern:"^(0|[1-9][0-9]{0,18})$"`
	Name                   string `json:"name" minLength:"1" maxLength:"160"`
	ExpectedRevision       string `json:"expected_revision" pattern:"^(0|[1-9][0-9]{0,18})$"`
	ExpectedSchemaRevision string `json:"expected_schema_revision" pattern:"^(0|[1-9][0-9]{0,18})$"`
	Key                    string `json:"idempotency_key" minLength:"1" maxLength:"100"`
}

func companyRecords(ctx context.Context, q *sqlc.Queries, in CompanyQuery) (CompanyPage, error) {
	p := sqlc.ListCompanyRecordsParams{Parent: decimal(in.Parent), OnlyID: decimal(in.OnlyID), AfterID: decimal(in.After), Query: in.Query}
	if p.Parent < 0 || p.OnlyID < 0 || p.AfterID < 0 {
		return CompanyPage{}, ErrInvalidEntry
	}
	rows, err := q.ListCompanyRecords(ctx, p)
	out := CompanyPage{Nodes: []CompanyRecord{}, HasMore: len(rows) > 50}
	for _, r := range rows[:min(50, len(rows))] {
		out.Nodes = append(out.Nodes, CompanyRecord{ID: number(r.ID), Parent: number(r.Parent), Revision: number(r.Revision), Name: r.Name})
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
		if id == 0 {
			r, e := q.CreateCompanyRecord(ctx, sqlc.CreateCompanyRecordParams{Parent: parent, Name: name})
			return Version(r), e
		}
		r, e := q.RenameCompanyRecord(ctx, sqlc.RenameCompanyRecordParams{ID: id, Name: name, Revision: revision})
		if e == pgx.ErrNoRows {
			return Version{}, ErrEditConflict
		}
		return Version(r), e
	})
	return err
}
