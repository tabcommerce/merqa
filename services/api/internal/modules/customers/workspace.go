package customers

import (
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"tabcommerce.io/domain/platformevents"
	"unicode"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

type ProfileFields struct {
	FirstName       string          `json:"first_name" maxLength:"120"`
	LastName        string          `json:"last_name" maxLength:"120"`
	Phone           string          `json:"phone" maxLength:"60"`
	BillingAddress  CustomerAddress `json:"billing_address"`
	ShippingAddress CustomerAddress `json:"shipping_address"`
}
type Consent struct {
	State          string `json:"state"`
	RequestedAt    int64  `json:"requested_at"`
	ConfirmedAt    int64  `json:"confirmed_at"`
	UnsubscribedAt int64  `json:"unsubscribed_at"`
}
type Profile struct {
	Profile  ProfileFields `json:"profile"`
	Consent  Consent       `json:"consent"`
	Version  string        `json:"version"`
	Editable bool          `json:"editable"`
}
type ProfileInput struct {
	Profile         ProfileFields `json:"profile"`
	ExpectedVersion string        `json:"expected_version" pattern:"^[a-f0-9]{64}$"`
}
type CustomerFilters struct {
	Q               string `json:"q,omitempty" maxLength:"200"`
	Country         string `json:"country,omitempty" pattern:"^[A-Z]{2}$"`
	Registered      string `json:"registered,omitempty" enum:"account,guest"`
	Consent         string `json:"consent,omitempty" enum:"not_subscribed,pending,subscribed,unsubscribed"`
	Tag             string `json:"tag,omitempty" maxLength:"40"`
	MinOrders       string `json:"min_orders,omitempty" pattern:"^\\d{1,9}$"`
	MinSpent        string `json:"min_spent,omitempty" pattern:"^\\d{1,12}(\\.\\d{1,4})?$"`
	LastOrderBefore string `json:"last_order_before,omitempty" pattern:"^\\d{4}-\\d{2}-\\d{2}$"`
}
type WorkspaceQuery struct {
	OrderBy, Order string
	CustomerFilters
	Page    int `json:"page"`
	PerPage int `json:"per_page"`
}
type WorkspaceCustomer struct {
	CustomerSummary
	Consent string   `json:"consent"`
	Tags    []string `json:"tags"`
	Version string   `json:"version"`
}
type WorkspaceResult struct {
	Items []WorkspaceCustomer `json:"items"`
	Total int                 `json:"total"`
}
type CustomerSegment struct {
	ID      string          `json:"id" format:"uuid"`
	Name    string          `json:"name" minLength:"1" maxLength:"60"`
	Filters CustomerFilters `json:"filters"`
}
type CustomerSegments struct {
	Segments []CustomerSegment `json:"segments"`
	Version  string            `json:"version"`
}
type SegmentsInput struct {
	Segments        []CustomerSegment `json:"segments" maxItems:"20"`
	ExpectedVersion string            `json:"expected_version" pattern:"^[a-f0-9]{64}$"`
}
type CustomerSelection struct {
	ID              string `json:"id" minLength:"4" maxLength:"400"`
	ExpectedVersion string `json:"expected_version" pattern:"^[a-f0-9]{64}$"`
}
type BulkTagsInput struct {
	Customers []CustomerSelection `json:"customers" minItems:"1" maxItems:"100"`
	Add       []string            `json:"add" maxItems:"20"`
	Remove    []string            `json:"remove" maxItems:"20"`
}
type CustomerOutcome struct {
	ID     string `json:"id"`
	Status string `json:"status" enum:"applied,conflict,not_found,rejected,unknown"`
}
type BulkTagsResult struct {
	Items []CustomerOutcome `json:"items"`
}
type ExportInput struct {
	IDs []string `json:"ids" minItems:"1" maxItems:"100"`
}
type CustomerExport struct {
	Filename string `json:"filename"`
	CSV      string `json:"csv"`
	Count    int    `json:"count"`
}

// Profile is the customer's current profile and email consent. A guest's profile is what their newest
// order says and cannot be edited; a customer row can.
func (s *Service) Profile(ctx context.Context, store uuid.UUID, email string) (Profile, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	rows, _, err := s.directory(ctx, store, WorkspaceQuery{Page: 1, PerPage: 1}, []string{email})
	if err != nil {
		return Profile{}, err
	}
	if len(rows) == 0 {
		return Profile{}, ErrNotFound
	}
	c := rows[0]
	first, last := c.BillingAddress.FirstName, c.BillingAddress.LastName
	editable, err := s.customerRow(ctx, store, email, &first, &last)
	if err != nil {
		return Profile{}, err
	}
	return Profile{Profile: ProfileFields{FirstName: first, LastName: last, Phone: c.Phone, BillingAddress: *c.BillingAddress, ShippingAddress: *c.ShippingAddress},
		Consent: Consent{State: c.Consent}, Version: c.Version, Editable: editable}, nil
}

// customerRow reports whether the email has a customer row, and replaces the names with the row's.
func (s *Service) customerRow(ctx context.Context, store uuid.UUID, email string, first, last *string) (bool, error) {
	row, err := sqlc.New(s.deps.DB).NativeCustomerName(ctx, email)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	*first, *last = row.FirstName, row.LastName
	return true, nil
}

// SaveProfile conditionally replaces the profile of a customer row: names, phone and the default billing
// and shipping addresses. Orders already placed keep the addresses they were placed with.
func (s *Service) SaveProfile(ctx context.Context, actor audit.Actor, email string, in ProfileInput) (Profile, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	err := pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := q.LockNativeCustomers(ctx); err != nil {
			return err
		}
		rows, err := q.LockNativeCustomerStates(ctx, []string{email})
		if err != nil {
			return err
		}
		if len(rows) == 0 || rows[0].CustomerID == 0 && !rows[0].HasOrders {
			return ErrNotFound
		}
		state := rows[0]
		if current := version(actor.StoreID, email, state.Version); current != in.ExpectedVersion {
			return &adminerr.ConflictError{CurrentVersion: current}
		}
		if state.CustomerID == 0 {
			return &adminerr.Error{Status: http.StatusConflict, Code: "customer_profile_not_editable", Message: "A guest's details come from their orders and cannot be edited."}
		}
		address := func(kind string, id int64, a CustomerAddress) (int64, error) {
			return q.SaveNativeCustomerAddress(ctx, sqlc.SaveNativeCustomerAddressParams{CustomerID: state.CustomerID, AddressID: id, Kind: kind,
				FirstName: a.FirstName, LastName: a.LastName, Company: a.Company, Address1: a.Address1, Address2: a.Address2, City: a.City, State: a.State,
				Postcode: a.Postcode, CountryCode: strings.ToUpper(a.Country)})
		}
		billing, err := address("billing", state.BillingID, in.Profile.BillingAddress)
		if err != nil {
			return err
		}
		// One address row cannot be both defaults: editing one would silently edit the other.
		shippingID := state.ShippingID
		if shippingID == state.BillingID {
			shippingID = 0
		}
		shipping, err := address("shipping", shippingID, in.Profile.ShippingAddress)
		if err != nil {
			return err
		}
		n, err := q.SaveNativeCustomerProfile(ctx, sqlc.SaveNativeCustomerProfileParams{ID: state.CustomerID, ExpectedVersion: state.Version,
			FirstName: in.Profile.FirstName, LastName: in.Profile.LastName, Phone: in.Profile.Phone, BillingID: billing, ShippingID: shipping})
		if err == nil && n != 1 {
			err = &adminerr.ConflictError{}
		}
		if err != nil {
			return err
		}
		return platformevents.PublishCustomers(ctx, tx, actor.StoreID, "customer.updated", s.deps.CustomerHook, state.CustomerID)
	})
	s.deps.Audit.Record(ctx, actor, audit.Write{Action: "customer.profile_save", ResourceType: "customer", ResourceID: s.ID(email)}, err)
	if err != nil {
		return Profile{}, err
	}
	return s.Profile(ctx, actor.StoreID, email)
}

// Workspace is one page of the customers matching the filters, in the requested order.
func (s *Service) Workspace(ctx context.Context, store uuid.UUID, in WorkspaceQuery) (WorkspaceResult, error) {
	rows, total, err := s.directory(ctx, store, in, nil)
	if err != nil {
		return WorkspaceResult{}, err
	}
	out := WorkspaceResult{Items: make([]WorkspaceCustomer, len(rows)), Total: total}
	for i, c := range rows {
		out.Items[i] = WorkspaceCustomer{CustomerSummary: c.CustomerSummary, Consent: c.Consent, Tags: c.Tags, Version: c.Version}
	}
	return out, nil
}

// segmentsVersion is the version of a stored segments document.
func segmentsVersion(store uuid.UUID, stored []byte) string {
	sum := sha256.Sum256(append([]byte("customer-segments/v1\x00"+store.String()+"\x00"), stored...))
	return hex.EncodeToString(sum[:])
}

// Segments is the merchant's saved customer segments.
func (s *Service) Segments(ctx context.Context, store uuid.UUID) (CustomerSegments, error) {
	stored, err := sqlc.New(s.deps.DB).NativeCustomerSegments(ctx)
	if err != nil {
		return CustomerSegments{}, err
	}
	out := CustomerSegments{Segments: []CustomerSegment{}, Version: segmentsVersion(store, stored)}
	return out, json.Unmarshal(stored, &out.Segments)
}

// SaveSegments conditionally replaces the saved segments. A segment without an id gets one.
func (s *Service) SaveSegments(ctx context.Context, actor audit.Actor, in SegmentsInput) (CustomerSegments, error) {
	err := func() error {
		q := sqlc.New(s.deps.DB)
		stored, err := q.NativeCustomerSegments(ctx)
		if err != nil {
			return err
		}
		if current := segmentsVersion(actor.StoreID, stored); current != in.ExpectedVersion {
			return &adminerr.ConflictError{CurrentVersion: current}
		}
		segments := make([]CustomerSegment, len(in.Segments))
		seen := map[string]bool{}
		for i, segment := range in.Segments {
			segment.Name = strings.TrimSpace(segment.Name)
			if segment.ID == "" {
				segment.ID = uuid.NewString()
			}
			if _, err := uuid.Parse(segment.ID); err != nil || segment.Name == "" || seen[segment.ID] {
				return &adminerr.Error{Status: http.StatusUnprocessableEntity, Code: "invalid_customer_segment", Message: "Each segment needs a name and its own id."}
			}
			seen[segment.ID] = true
			segments[i] = segment
		}
		next, err := json.Marshal(segments)
		if err != nil {
			return err
		}
		// The stored document must still be the one the version was checked against.
		n, err := q.SaveNativeCustomerSegments(ctx, sqlc.SaveNativeCustomerSegmentsParams{Segments: next, Expected: stored})
		if err == nil && n != 1 {
			err = &adminerr.ConflictError{}
		}
		return err
	}()
	s.deps.Audit.Record(ctx, actor, audit.Write{Action: "customers.segments_save", ResourceType: "customer_segment", Request: map[string]any{"count": len(in.Segments)}}, err)
	if err != nil {
		return CustomerSegments{}, err
	}
	return s.Segments(ctx, actor.StoreID)
}

// BulkTags adds and removes tags on up to 100 customers, each under its own version: one outcome per
// customer, and a customer whose version is stale, who is unknown, or who would end up with too many tags
// is left unchanged.
func (s *Service) BulkTags(ctx context.Context, actor audit.Actor, in BulkTagsInput) (BulkTagsResult, error) {
	add, err := NormalizeTags(in.Add)
	if err != nil {
		return BulkTagsResult{}, err
	}
	remove, err := NormalizeTags(in.Remove)
	if err != nil {
		return BulkTagsResult{}, err
	}
	expected, emails := map[string]string{}, make([]string, 0, len(in.Customers))
	for _, row := range in.Customers {
		email, ok := s.Email(row.ID)
		if !ok {
			return BulkTagsResult{}, ErrNotFound
		}
		if _, repeated := expected[email]; !repeated {
			emails = append(emails, email)
		}
		expected[email] = row.ExpectedVersion
	}
	out := BulkTagsResult{Items: []CustomerOutcome{}}
	err = s.write(ctx, actor.StoreID, emails, func(state customerState) (*annotation, string) {
		switch {
		case !state.exists():
			return nil, "not_found"
		case state.version != expected[state.email]:
			return nil, "conflict"
		}
		tags := slices.DeleteFunc(slices.Clone(state.tags), func(t string) bool { return slices.Contains(remove, t) })
		for _, t := range add {
			if !slices.Contains(tags, t) {
				tags = append(tags, t)
			}
		}
		if len(tags) > MaxTags {
			return nil, "rejected"
		}
		if slices.Equal(tags, state.tags) {
			// Nothing to write: the customer already has exactly these tags.
			return nil, "applied"
		}
		return &annotation{tags: tags}, "applied"
	}, func(email, status string) {
		out.Items = append(out.Items, CustomerOutcome{ID: s.ID(email), Status: status})
	})
	s.deps.Audit.Record(ctx, actor, audit.Write{Action: "customers.bulk_tags", ResourceType: "customer", Request: map[string]any{"count": len(in.Customers)}}, err)
	if err != nil {
		return BulkTagsResult{Items: []CustomerOutcome{}}, err
	}
	return out, nil
}

// Export is the selected customers as CSV.
func (s *Service) Export(ctx context.Context, store uuid.UUID, in ExportInput) (CustomerExport, error) {
	emails := []string{}
	for _, id := range in.IDs {
		email, ok := s.Email(id)
		if !ok {
			return CustomerExport{}, ErrNotFound
		}
		emails = append(emails, email)
	}
	rows, _, err := s.directory(ctx, store, WorkspaceQuery{Page: 1, PerPage: 100}, emails)
	if err != nil {
		return CustomerExport{}, err
	}
	items := make([]WorkspaceCustomer, len(rows))
	for i, c := range rows {
		items[i] = WorkspaceCustomer{CustomerSummary: c.CustomerSummary, Consent: c.Consent, Tags: c.Tags, Version: c.Version}
	}
	csv, err := customerCSV(items)
	return CustomerExport{Filename: "customers.csv", CSV: csv, Count: len(items)}, err
}
func customerCSV(rows []WorkspaceCustomer) (string, error) {
	var b strings.Builder
	w := csv.NewWriter(&b)
	records := [][]string{{"Email", "Name", "Country", "Orders", "Amount spent", "Last order", "Email consent", "Tags"}}
	for _, r := range rows {
		row := []string{r.Email, r.Name, r.Country, strconv.Itoa(r.OrdersCount), r.TotalSpent, r.LastOrderAt, r.Consent, strings.Join(r.Tags, ", ")}
		for i, v := range row {
			lead := strings.TrimLeftFunc(v, unicode.IsSpace)
			if len(lead) > 0 && strings.ContainsRune("=+-@", rune(lead[0])) || strings.HasPrefix(v, "\t") || strings.HasPrefix(v, "\r") {
				row[i] = "'" + v
			}
		}
		records = append(records, row)
	}
	if err := w.WriteAll(records); err != nil {
		return "", err
	}
	return b.String(), nil
}
