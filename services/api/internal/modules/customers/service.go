// Package customers is the Admin's view of a store's customers, guests included, read from and written to
// the store's own rows (PRD FR-05). A customer is an email address: the customer master row
// (commerce.customers) when there is one, joined with the orders placed by that customer or, for guests,
// under that billing email. The merchant's note and tags live on the customer master row; annotating a
// guest creates that row, and Storefront finds it by email when the person later signs in.
package customers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"tabcommerce.io/domain/platformevents"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/commerce/nativesource"
)

var (
	ErrNotFound    = errors.New("customer not found")
	ErrTagTooLong  = errors.New("a tag is at most 40 characters")
	ErrTooManyTags = errors.New("a customer has at most 50 tags")
	// ErrEmailTaken: another customer was created with the address while this write ran. Retrying finds it.
	ErrEmailTaken = errors.New("another customer already uses this email address")
	// ErrImportEmailTaken: an imported customer's address belongs to another customer of the store. Nothing
	// was written; the import skips the record.
	ErrImportEmailTaken = errors.New("customer email already belongs to another customer")
)

// EmailTaken: customers_email_key refused the write. The index holds every writer to one customer per
// address, compared without case.
func EmailTaken(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "23505" && pg.ConstraintName == "customers_email_key"
}

type Deps struct {
	CustomerHook platformevents.CustomerHook
	Audit        auditRecorder
	IDs          *IDs
	DB           *pgxpool.Pool
}

type auditRecorder interface {
	Record(context.Context, audit.Actor, audit.Write, error)
}

type Service struct {
	deps Deps
}

func New(deps Deps) *Service {
	return &Service{deps: deps}
}

// ID is the customer's id in URLs and audit rows (IDs): a guest has no customer row to name.
func (s *Service) ID(email string) string { return s.deps.IDs.ID(email) }

// Email opens an id from a URL or a request body.
func (s *Service) Email(id string) (string, bool) { return s.deps.IDs.Email(id) }

type CustomerSummary struct {
	ID          string `json:"id"`
	Email       string `json:"email"`
	Name        string `json:"name"`
	OrdersCount int    `json:"orders_count"`
	// PaidOrdersCount is the orders TotalSpent counts, for averages.
	PaidOrdersCount int    `json:"paid_orders_count"`
	TotalSpent      string `json:"total_spent" doc:"Paid orders net of refunds, decimal in the shop currency"`
	LastOrderAt     string `json:"last_order_at,omitempty"`
	Registered      bool   `json:"registered" doc:"Has signed in to a customer account; false for guests"`
	UserID          int64  `json:"user_id,omitempty"`
	City            string `json:"city"`
	Country         string `json:"country"`
}

type CustomerAddress struct {
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
	Company   string `json:"company"`
	Address1  string `json:"address_1"`
	Address2  string `json:"address_2"`
	City      string `json:"city"`
	State     string `json:"state"`
	Postcode  string `json:"postcode"`
	Country   string `json:"country"`
}

type CustomerOrder struct {
	ID         int64  `json:"id"`
	Number     string `json:"number"`
	Status     string `json:"status"`
	CreatedAt  string `json:"created_at"`
	Total      string `json:"total"`
	Currency   string `json:"currency"`
	ItemsCount int    `json:"items_count"`
}

type Customer struct {
	MetafieldOwnerID string `json:"metafield_owner_id,omitempty"`
	profileID        int64
	CustomerSummary
	Consent         string           `json:"consent"`
	Phone           string           `json:"phone"`
	RegisteredAt    string           `json:"registered_at,omitempty"`
	BillingAddress  *CustomerAddress `json:"billing_address,omitempty"`
	ShippingAddress *CustomerAddress `json:"shipping_address,omitempty"`
	Version         string           `json:"version"`
	Note            string           `json:"note"`
	Tags            []string         `json:"tags"`
	Orders          []CustomerOrder  `json:"orders" doc:"The 20 newest orders"`
}

// version is the customer's edit version as the API shows it: opaque, and different after every change of
// the customer row. A guest (no row yet) has the version of row version 0.
func version(store uuid.UUID, email string, row int64) string {
	sum := sha256.Sum256([]byte("customer/v1\x00" + store.String() + "\x00" + strings.ToLower(email) + "\x00" + strconv.FormatInt(row, 10)))
	return hex.EncodeToString(sum[:])
}

// directory reads one page of the store's customers. emails, when not nil, restricts it to those addresses.
func (s *Service) directory(ctx context.Context, store uuid.UUID, in WorkspaceQuery, emails []string) ([]Customer, int, error) {
	q := sqlc.New(s.deps.DB)
	shop, err := q.NativeShopFacts(ctx)
	if err != nil {
		return nil, 0, err
	}
	params := sqlc.NativeCustomerDirectoryParams{SourceID: nativesource.ID(store), Currency: shop.Currency, PriceDecimals: shop.PriceDecimals,
		OnlyEmails: emails != nil, Emails: emails, Search: strings.ToLower(strings.TrimSpace(in.Q)), Country: in.Country, Consent: in.Consent, Registered: in.Registered,
		MinSpent: in.MinSpent, OrderBy: in.OrderBy, Ascending: in.Order == "asc", PageSize: int32(in.PerPage), StartAt: int32((max(1, in.Page) - 1) * in.PerPage)}
	if emails == nil {
		params.Emails = []string{}
	}
	if in.Tag != "" {
		tags, err := NormalizeTags([]string{in.Tag})
		if err != nil || len(tags) != 1 {
			// No customer carries a tag that cannot be stored.
			return []Customer{}, 0, nil
		}
		params.Tag = tags[0]
	}
	if in.MinOrders != "" {
		n, err := strconv.ParseInt(in.MinOrders, 10, 32)
		if err != nil {
			return nil, 0, err
		}
		params.MinOrders = int32(n)
	}
	if in.LastOrderBefore != "" {
		zone, err := time.LoadLocation(shop.Timezone)
		if err != nil {
			return nil, 0, err
		}
		day, err := time.ParseInLocation(time.DateOnly, in.LastOrderBefore, zone)
		if err != nil {
			return nil, 0, err
		}
		// "Before" a day includes that whole day in the shop's timezone.
		params.LastOrderBefore = pgtype.Timestamptz{Time: day.AddDate(0, 0, 1), Valid: true}
	}
	rows, err := q.NativeCustomerDirectory(ctx, params)
	if err != nil {
		return nil, 0, err
	}
	out, total := make([]Customer, len(rows)), 0
	for i, r := range rows {
		total = int(r.Total)
		c := Customer{profileID: r.CustomerID, CustomerSummary: CustomerSummary{ID: s.ID(r.Email), Email: r.Email, Name: r.Name, OrdersCount: int(r.OrdersCount), PaidOrdersCount: int(r.PaidOrdersCount),
			TotalSpent: r.TotalSpent, Registered: r.Registered}, Consent: r.Consent, Phone: r.Phone, Version: version(store, r.Email, r.Version), Note: r.Note, Tags: []string{}}
		if r.LastOrderAt.Valid {
			c.LastOrderAt = r.LastOrderAt.Time.UTC().Format(time.RFC3339)
		}
		if r.Registered {
			c.UserID = r.CustomerID
			if r.CustomerSince.Valid {
				c.RegisteredAt = r.CustomerSince.Time.UTC().Format(time.RFC3339)
			}
		}
		if err := json.Unmarshal(r.Tags, &c.Tags); err != nil {
			return nil, 0, err
		}
		c.BillingAddress, c.ShippingAddress = &CustomerAddress{}, &CustomerAddress{}
		if err := json.Unmarshal(r.Billing, c.BillingAddress); err != nil {
			return nil, 0, err
		}
		if err := json.Unmarshal(r.Shipping, c.ShippingAddress); err != nil {
			return nil, 0, err
		}
		c.BillingAddress.Country, c.ShippingAddress.Country = strings.ToUpper(c.BillingAddress.Country), strings.ToUpper(c.ShippingAddress.Country)
		c.City, c.Country = c.BillingAddress.City, c.BillingAddress.Country
		out[i] = c
	}
	return out, total, nil
}

// List returns one page and the number of customers matching.
func (s *Service) List(ctx context.Context, storeID uuid.UUID, query string, page, perPage int) ([]CustomerSummary, int, error) {
	pageRows, err := s.Workspace(ctx, storeID, WorkspaceQuery{CustomerFilters: CustomerFilters{Q: query}, Page: page, PerPage: perPage})
	rows := make([]CustomerSummary, len(pageRows.Items))
	for i, row := range pageRows.Items {
		rows[i] = row.CustomerSummary
	}
	return rows, pageRows.Total, err
}

// ReviewCustomer is the customer id of a product review's author, for opening it from the
// Reviews app without the email leaving the platform. ErrNotFound when the review has none.
func (s *Service) ReviewCustomer(ctx context.Context, storeID uuid.UUID, reviewID int64) (string, error) {
	email, err := sqlc.New(s.deps.DB).NativeReviewCustomerEmail(ctx, sqlc.NativeReviewCustomerEmailParams{SourceID: nativesource.ID(storeID), ID: reviewID})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	if !strings.Contains(email, "@") {
		return "", ErrNotFound
	}
	return s.ID(email), nil
}

// Get is one customer with addresses, note, tags and the 20 newest orders.
func (s *Service) Get(ctx context.Context, storeID uuid.UUID, email string) (Customer, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	rows, _, err := s.directory(ctx, storeID, WorkspaceQuery{Page: 1, PerPage: 1}, []string{email})
	if err != nil {
		return Customer{}, err
	}
	if len(rows) == 0 {
		return Customer{}, ErrNotFound
	}
	c := rows[0]
	if c.profileID > 0 {
		c.MetafieldOwnerID = strconv.FormatInt(c.profileID, 10)
	}
	orders, err := sqlc.New(s.deps.DB).NativeCustomerOrders(ctx, sqlc.NativeCustomerOrdersParams{Email: email, PageSize: 20})
	if err != nil {
		return Customer{}, err
	}
	c.Orders = make([]CustomerOrder, len(orders))
	for i, o := range orders {
		c.Orders[i] = CustomerOrder{ID: o.ID, Number: o.Number, Status: o.OrderState, CreatedAt: o.CreatedAt.UTC().Format(time.RFC3339), Total: o.Total, Currency: o.Currency, ItemsCount: int(o.ItemsCount)}
	}
	return c, nil
}

// Annotate conditionally replaces notes and tags; audit records counts only.
func (s *Service) Annotate(ctx context.Context, actor audit.Actor, email, note string, tags []string, expected string) (Customer, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	normalized, err := NormalizeTags(tags)
	if err != nil {
		return Customer{}, err
	}
	var status, current string
	err = s.write(ctx, actor.StoreID, []string{email}, func(state customerState) (*annotation, string) {
		switch {
		case !state.exists():
			return nil, "not_found"
		case state.version != expected:
			current = state.version
			return nil, "conflict"
		}
		return &annotation{tags: normalized, note: note, setNote: true}, "applied"
	}, func(_, got string) { status = got })
	if err == nil {
		switch status {
		case "not_found":
			err = ErrNotFound
		case "conflict":
			err = &adminerr.ConflictError{CurrentVersion: current}
		}
	}
	s.deps.Audit.Record(ctx, actor, audit.Write{
		Action: "customer.annotate", ResourceType: "customer", ResourceID: s.ID(email),
		Request: map[string]any{"tag_count": len(tags)},
	}, err)
	if err != nil {
		return Customer{}, err
	}
	return s.Get(ctx, actor.StoreID, email)
}
