package recovery

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/commerce/nativesource"
)

func (s *Service) BindCommerce(db *pgxpool.Pool) { s.db = db }

// storedLine is one cart line of a recovery. It names its item by product and variation, or by the cart's
// concrete item id (a variant's id, else a product's); the name and picture come from the store's products
// when the line does not carry them.
type storedLine struct {
	RecoveryItem
	ID         int64 `json:"id"`
	Properties []struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	} `json:"properties"`
}

func (l storedLine) concrete() int64 {
	if l.VariationID > 0 {
		return l.VariationID
	}
	if l.ProductID > 0 {
		return l.ProductID
	}
	return l.ID
}

func (s *Service) commerceRows(ctx context.Context, store uuid.UUID, id int64, in Query) (Page, []sqlc.NativeCheckoutRecoveriesRow, error) {
	in.Page = max(in.Page, 1)
	if in.PerPage < 1 {
		in.PerPage = 20
	}
	in.PerPage = min(in.PerPage, 50)
	if in.State == "all" {
		in.State = ""
	}
	out := Page{Items: []Entry{}, Page: in.Page, PerPage: in.PerPage}
	q := sqlc.New(s.db)
	rows, err := q.NativeCheckoutRecoveries(ctx, sqlc.NativeCheckoutRecoveriesParams{SourceID: nativesource.ID(store), ResourceID: id, StateFilter: in.State, Search: strings.TrimSpace(in.Q), SkipRows: int64(in.Page-1) * int64(in.PerPage), PageSize: int32(in.PerPage)})
	if err != nil {
		return out, nil, err
	}
	now := time.Now()
	for _, r := range rows {
		e := Entry{ID: r.ResourceID, Email: r.Email, State: r.State, Version: strconv.FormatInt(r.Version, 10), CreatedAt: r.CreatedAt.Unix(), UpdatedAt: r.MutatedAt.Unix(), Currency: r.Currency, Consent: "not_subscribed", OrderID: r.OrderID}
		if r.Confirmed {
			e.Consent = "subscribed"
		}
		if r.TokenUntil.Valid && r.State == "abandoned" && now.Before(r.TokenUntil.Time) {
			e.LinkActive = true
			e.LinkExpiresAt = r.TokenUntil.Time.Unix()
		}
		if r.LeaseUntil.Valid {
			e.RestoreUntil = r.LeaseUntil.Time.Unix()
		}
		if r.Total != "" {
			scale, err := strconv.Atoi(r.Decimals)
			if err != nil || scale < 0 || scale > 8 {
				return out, nil, errUnavailable
			}
			n, err := strconv.ParseUint(r.Total, 10, 63)
			if err != nil {
				return out, nil, errUnavailable
			}
			digits := fmt.Sprintf("%0*d", scale+1, n)
			e.Total = digits
			if scale > 0 {
				e.Total = digits[:len(digits)-scale] + "." + digits[len(digits)-scale:]
			}
		}
		var lines []storedLine
		if err := json.Unmarshal(r.Lines, &lines); err != nil {
			return out, nil, err
		}
		for _, l := range lines {
			e.ItemCount += l.Quantity
		}
		if id != 0 {
			if e.Items, err = lineItems(ctx, q, store, lines); err != nil {
				return out, nil, err
			}
		}
		out.Items = append(out.Items, e)
		out.Total = int(r.TotalCount)
	}
	return out, rows, nil
}

// lineItems names the lines of one recovery from the store's products.
func lineItems(ctx context.Context, q *sqlc.Queries, store uuid.UUID, lines []storedLine) ([]RecoveryItem, error) {
	ids := make([]int64, 0, len(lines))
	for _, l := range lines {
		if id := l.concrete(); id > 0 {
			ids = append(ids, id)
		}
	}
	found := map[int64]sqlc.RecoveryLineItemsRow{}
	if len(ids) > 0 {
		rows, err := q.RecoveryLineItems(ctx, ids)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			found[r.ID] = r
		}
	}
	items := make([]RecoveryItem, 0, len(lines))
	for _, l := range lines {
		item := l.RecoveryItem
		if p, ok := found[l.concrete()]; ok {
			if item.ProductID == 0 {
				item.ProductID, item.VariationID = p.ProductID, p.VariantID
			}
			if item.Name == "" {
				item.Name = p.Title
				if p.VariantTitle != "" {
					item.Name += " - " + p.VariantTitle
				}
			}
			if item.ImageURL == "" {
				item.ImageURL = p.ImageUrl
			}
		}
		if item.Customization == nil {
			item.Customization = make([]RecoveryCustomization, 0, len(l.Properties))
			for _, prop := range l.Properties {
				item.Customization = append(item.Customization, RecoveryCustomization{Key: prop.Name, Label: prop.Name, Value: prop.Value})
			}
		}
		items = append(items, item)
	}
	return items, nil
}

func (s *Service) original(ctx context.Context, store uuid.UUID, id int64) (Entry, generationRef, error) {
	if id < 1 {
		return Entry{}, generationRef{}, errUnavailable
	}
	page, rows, err := s.commerceRows(ctx, store, id, Query{PerPage: 1})
	if err != nil {
		return Entry{}, generationRef{}, err
	}
	if len(rows) != 1 {
		return Entry{}, generationRef{}, pgx.ErrNoRows
	}
	return page.Items[0], generationRef{store, nativesource.ID(store), rows[0].ID}, nil
}
func (s *Service) originalVersion(ctx context.Context, store uuid.UUID, in Mutation) (generationRef, int64, error) {
	e, r, err := s.original(ctx, store, in.ID)
	if err != nil {
		return r, 0, err
	}
	if e.Version != in.ExpectedVersion {
		return r, 0, &adminerr.ConflictError{CurrentVersion: e.Version}
	}
	v, err := strconv.ParseInt(e.Version, 10, 64)
	return r, v, err
}
func (s *Service) issueCommitted(ctx context.Context, store uuid.UUID, in Mutation, base url.URL) (Link, error) {
	ref, v, err := s.originalVersion(ctx, store, in)
	if err != nil {
		return Link{}, err
	}
	l := lifecycle{db: s.db, now: time.Now}
	token, err := l.issue(ctx, ref, v)
	if err != nil {
		return Link{}, err
	}
	e, _, err := s.original(ctx, store, in.ID)
	if err != nil || !e.LinkActive {
		return Link{}, ErrLink
	}
	base.Path = "/checkouts/recover/" + strconv.FormatInt(in.ID, 10)
	base.Fragment = "token=" + hex.EncodeToString(token[:])
	return Link{URL: base.String(), ExpiresAt: e.LinkExpiresAt}, nil
}
func (s *Service) changeCommitted(ctx context.Context, store uuid.UUID, action string, in Mutation) (Entry, error) {
	ref, v, err := s.originalVersion(ctx, store, in)
	if err != nil {
		return Entry{}, err
	}
	l := lifecycle{db: s.db, now: time.Now}
	if action == "revoke-link" {
		err = l.revoke(ctx, ref, v)
	} else {
		err = l.locked(ctx, ref, func(q *sqlc.Queries, r sqlc.LockRecoveryCapabilityRow, _ time.Time) error {
			if r.Version != v || r.State != "active" && r.State != "abandoned" {
				return errUnavailable
			}
			return q.CloseRecoveryCapture(ctx, sqlc.CloseRecoveryCaptureParams{SourceID: ref.source, ID: ref.id, State: "dismissed"})
		})
	}
	if err != nil {
		return Entry{}, err
	}
	e, _, err := s.original(ctx, store, in.ID)
	return e, err
}
