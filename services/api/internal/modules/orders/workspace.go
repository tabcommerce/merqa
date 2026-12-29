package orders

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/jackc/pgx/v5/pgtype"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/storefront/data"
)

// The order workspace is the Admin's order list: each order with its payment and fulfilment state,
// filtered and paged in one statement. Saved views and customer requests have no records in this store yet: their filters match nothing, their reads
// are empty and their writes are refused, never silently dropped.

var (
	ErrBulkAnnotationInvalid = errors.New("choose 1–100 different orders and at least one change; tags are 1–40 characters and cannot be both added and removed")
	ErrPackingSlipsInvalid   = errors.New("choose 1–50 different orders")
)

type WorkspaceFilters struct {
	Q           string `json:"q,omitempty" maxLength:"200"`
	Payment     string `json:"payment,omitempty" enum:"unpaid,pending,partially_paid,paid,partially_refunded,refunded,failed"`
	Fulfillment string `json:"fulfillment,omitempty" enum:"unfulfilled,partially_fulfilled,fulfilled,not_required,unavailable"`
	Service     string `json:"service,omitempty" enum:"none,requested,approved,completed,declined"`
	Tag         string `json:"tag,omitempty" maxLength:"40"`
	After       string `json:"after,omitempty" pattern:"^\\d{4}-\\d{2}-\\d{2}$"`
	Before      string `json:"before,omitempty" pattern:"^\\d{4}-\\d{2}-\\d{2}$"`
	Archived    string `json:"archived,omitempty" enum:"all,open,archived"`
	Attention   string `json:"attention,omitempty" enum:"payment,clear" doc:"payment: orders needing a payment decision; clear: no fulfillment hold or open payment dispute"`
}
type WorkspaceQuery struct {
	CompanyID                   int64  `json:"-"`
	CompanyLocationID           int64  `json:"-"`
	IncludeUnmatchedWithdrawals bool   `json:"-"`
	IncludePaymentAttention     bool   `json:"-"`
	Page                        int    `json:"page"`
	PerPage                     int    `json:"per_page"`
	Q                           string `json:"q,omitempty"`
	Payment                     string `json:"payment,omitempty"`
	Fulfillment                 string `json:"fulfillment,omitempty"`
	Service                     string `json:"service,omitempty"`
	Tag                         string `json:"tag,omitempty"`
	After                       string `json:"after,omitempty"`
	Before                      string `json:"before,omitempty"`
	Archived                    string `json:"archived,omitempty"`
	Attention                   string `json:"attention,omitempty"`
}
type WorkspaceOrder struct {
	OrderSummary
	Payment     string   `json:"payment"`
	Fulfillment string   `json:"fulfillment"`
	Service     string   `json:"service"`
	Lifecycle   string   `json:"lifecycle"`
	Tags        []string `json:"tags"`
	Archived    bool     `json:"archived"`
	Version     string   `json:"version"`
	Attention   []string `json:"attention,omitempty" doc:"Open payment situation codes (payment-attention.md); omitted when none"`
}

// PaymentAttentionOrder is one of the newest orders needing a payment decision, as Home names them.
type PaymentAttentionOrder struct {
	ID     int64    `json:"id"`
	Number string   `json:"number" doc:"The order's display number"`
	Codes  []string `json:"codes"`
	Since  string   `json:"since" doc:"UTC time of the order's newest open situation"`
}

// PaymentAttentionSummary is Home's count of orders needing a payment decision.
type PaymentAttentionSummary struct {
	Count  int                     `json:"count" doc:"Orders with an open payment situation"`
	Orders []PaymentAttentionOrder `json:"orders" maxItems:"5" doc:"The newest of them, newest first"`
}

type WorkspaceResult struct {
	UnmatchedWithdrawals *int                     `json:"unmatched_withdrawals,omitempty" doc:"Open unmatched statements; absent when not requested or unknown"`
	PaymentAttention     *PaymentAttentionSummary `json:"payment_attention,omitempty" doc:"Orders needing a payment decision; absent when not requested or unknown (payment-attention.md)"`
	Items                []WorkspaceOrder         `json:"items"`
	Total                int                      `json:"total" doc:"Orders the query matches; a lower bound when total_more is set"`
	TotalMore            bool                     `json:"total_more" doc:"More orders match than total says: the count stops 10,000 orders past the page"`
}
type Withdrawal struct {
	Name           string `json:"name"`
	OrderReference string `json:"order_reference"`
	Email          string `json:"email"`
	Part           string `json:"part"`
	ReceivedAt     string `json:"received_at"`
}
type OrderAcknowledgement struct {
	ID       string        `json:"id"`
	Text     string        `json:"text"`
	Required bool          `json:"required"`
	Links    []data.Policy `json:"links"`
	Proof    string        `json:"proof"`
	Market   string        `json:"market"`
	// MarketName is the market's name at placement; absent on receipts recorded before it was kept.
	MarketName string `json:"market_name,omitempty"`
	Locale     string `json:"locale"`
	AcceptedAt string `json:"accepted_at"`
}

type OrderAnnotations struct {
	Acknowledgements []OrderAcknowledgement `json:"acknowledgements,omitempty"`
	Withdrawals      []Withdrawal           `json:"withdrawals,omitempty"`
	Payment          string                 `json:"payment,omitempty"`
	Fulfillment      string                 `json:"fulfillment,omitempty"`
	Service          string                 `json:"service,omitempty"`
	Lifecycle        string                 `json:"lifecycle,omitempty"`
	Tags             []string               `json:"tags" maxItems:"20"`
	Archived         bool                   `json:"archived"`
	Version          string                 `json:"version"`
}
type AnnotationInput struct {
	ExpectedVersion string   `json:"expected_version" pattern:"^[a-f0-9]{64}$"`
	Tags            []string `json:"tags" maxItems:"20"`
	Archived        bool     `json:"archived"`
}
type OrderView struct {
	ID      string           `json:"id" format:"uuid"`
	Name    string           `json:"name" minLength:"1" maxLength:"60"`
	Filters WorkspaceFilters `json:"filters"`
}
type OrderViews struct {
	Views   []OrderView `json:"views"`
	Version string      `json:"version"`
}
type OrderViewsInput struct {
	Views           []OrderView `json:"views" maxItems:"20"`
	ExpectedVersion string      `json:"expected_version" pattern:"^[a-f0-9]{64}$"`
}

func lifecycle(state string, archived bool) string {
	if state == "cancelled" {
		return "cancelled"
	}
	if archived {
		return "archived"
	}
	return "open"
}

// day reads a filter's calendar day (UTC); ok is false for anything else.
func day(v string) (time.Time, bool) {
	t, err := time.Parse("2006-01-02", v)
	return t, err == nil
}

func codes(holds []string) []string {
	if slices.Contains(holds, "dispute") {
		return []string{"dispute_open"}
	}
	return nil
}

func (s *Service) Workspace(ctx context.Context, store uuid.UUID, q WorkspaceQuery) (WorkspaceResult, error) {
	out := WorkspaceResult{Items: []WorkspaceOrder{}}
	f := filter{
		company: q.CompanyID, companyLocation: q.CompanyLocationID,
		service: q.Service, archive: q.Archived, tag: q.Tag, page: q.Page, perPage: q.PerPage, search: q.Q, payment: q.Payment, fulfilment: q.Fulfillment, disputed: q.Attention == "payment", clear: q.Attention == "clear",
	}
	if q.After != "" {
		if from, ok := day(q.After); ok {
			f.from = &from
		}
	}
	if q.Before != "" {
		// The day named is included.
		if last, ok := day(q.Before); ok {
			before := last.AddDate(0, 0, 1)
			f.before = &before
		}
	}
	// What the store keeps no records of matches no order.
	nothing := q.Fulfillment == "unavailable"
	if !nothing {
		rows, total, more, err := s.page(ctx, store, f)
		if err != nil {
			return out, err
		}
		out.Total, out.TotalMore = total, more
		for _, r := range rows {
			out.Items = append(out.Items, WorkspaceOrder{OrderSummary: summary(r), Payment: r.Payment, Fulfillment: r.Fulfillment, Service: r.Service, Lifecycle: lifecycle(r.OrderState, r.Archived),
				Tags: r.Tags, Archived: r.Archived, Version: versionToken(r.ID, r.Version), Attention: codes(r.FulfillmentHolds)})
		}
	}
	if q.IncludeUnmatchedWithdrawals {
		count, err := sqlc.New(s.deps.DB).CountOpenWithdrawals(ctx)
		if err != nil {
			return out, err
		}
		n := int(count)
		out.UnmatchedWithdrawals = &n
	}
	if q.IncludePaymentAttention {
		rows, err := sqlc.New(s.deps.DB).AdminDisputedOrders(ctx, 5)
		if err != nil {
			return out, err
		}
		summary := PaymentAttentionSummary{Orders: []PaymentAttentionOrder{}}
		for _, r := range rows {
			summary.Count = int(r.Total)
			summary.Orders = append(summary.Orders, PaymentAttentionOrder{ID: r.ID, Number: r.Number, Codes: []string{"dispute_open"}, Since: r.UpdatedAt.UTC().Format(time.RFC3339)})
		}
		out.PaymentAttention = &summary
	}
	return out, nil
}

// viewsVersion is the version of the store's saved views: there are none to change.
func viewsVersion() string {
	sum := sha256.Sum256([]byte("order-views\x000"))
	return hex.EncodeToString(sum[:])
}

func (s *Service) Views(_ context.Context, _ uuid.UUID) (OrderViews, error) {
	return OrderViews{Views: []OrderView{}, Version: viewsVersion()}, nil
}

func (s *Service) SaveViews(ctx context.Context, actor audit.Actor, in OrderViewsInput) (OrderViews, error) {
	err := unavailable("Saved order views are not available for this store yet.")
	s.audit(ctx, actor, audit.Write{Action: "orders.views_save", ResourceType: "order_view", Request: map[string]any{"count": len(in.Views)}}, err)
	return OrderViews{}, err
}

func (s *Service) AnnotateOrder(ctx context.Context, actor audit.Actor, id int64, in AnnotationInput) (OrderAnnotations, error) {
	tags, ok := bulkTags(in.Tags)
	if !ok || len(tags) > 20 || !operationVersion.MatchString(in.ExpectedVersion) {
		return OrderAnnotations{}, ErrBulkAnnotationInvalid
	}
	out, err := s.changeAnnotations(ctx, actor, id, in.ExpectedVersion, &in.Archived, func([]string) []string { return tags })
	s.audit(ctx, actor, audit.Write{Action: "order.annotate", ResourceType: "order", ResourceID: ref(id), Request: map[string]any{"tag_count": len(in.Tags), "archived": in.Archived}}, err)
	return out, err
}

func (s *Service) changeAnnotations(ctx context.Context, actor audit.Actor, id int64, version string, archive *bool, change func([]string) []string) (OrderAnnotations, error) {
	var out OrderAnnotations
	err := s.locked(ctx, actor.StoreID, id, func(q *sqlc.Queries, o *record) error {
		archived := o.Archived
		if archive != nil {
			archived = *archive
		}
		if archived != o.Archived && actor.SupportName != "" {
			return refuse(403, "support_forbidden", "Support cannot change the archive.")
		}
		tags := change(o.Tags)
		if archived != o.Archived || !slices.Equal(tags, o.Tags) {
			if o.token() != version {
				return errStale()
			}
			if len(tags) > 20 {
				return ErrBulkAnnotationInvalid
			}
			if err := q.AdminSetOrderAnnotations(ctx, sqlc.AdminSetOrderAnnotationsParams{ID: id, Tags: tags, Archived: archived}); err != nil {
				return err
			}
			o.Version++
		}
		out = OrderAnnotations{Archived: archived, Tags: tags, Version: o.token(), Lifecycle: lifecycle(o.OrderState, archived)}
		return nil
	})
	return out, err
}

// paymentState is the order's payment as the workspace names it.
func paymentState(o *record) string {
	switch {
	case o.OrderState == "failed":
		return "failed"
	case o.FundsState == "paid" || o.FundsState == "captured":
		return "paid"
	case o.FundsState == "partially_refunded" || o.FundsState == "refunded":
		return o.FundsState
	case o.paymentActions().held:
		return "partially_paid"
	case o.OrderState == "on-hold":
		return "pending"
	}
	return "unpaid"
}

// fulfilmentState is the order's fulfilment as the workspace names it.
func fulfilmentState(o *record) string {
	f := o.facts()
	for _, line := range o.lines {
		if !line.Virtual && int(line.Quantity) > f.refunded[line.ID] {
			if len(o.fulfillments) == 0 {
				return "unfulfilled"
			}
			return fulfillmentStatus(o)
		}
	}
	return "not_required"
}

// Annotations reads the order's workspace state and any linked withdrawal declarations.
func (s *Service) Annotations(ctx context.Context, store uuid.UUID, id int64) (OrderAnnotations, error) {
	o, err := load(ctx, sqlc.New(s.deps.DB), store, id)
	if err != nil {
		return OrderAnnotations{}, err
	}
	rows, err := sqlc.New(s.deps.DB).OrderWithdrawals(ctx, pgtype.Int8{Int64: id, Valid: true})
	if err != nil {
		return OrderAnnotations{}, err
	}
	var declarations []Withdrawal
	for _, row := range rows {
		var w Withdrawal
		if err := json.Unmarshal(row.Statement, &w); err != nil {
			return OrderAnnotations{}, err
		}
		w.ReceivedAt = row.ReceivedAt.UTC().Format(time.RFC3339Nano)
		declarations = append(declarations, w)
	}
	return OrderAnnotations{Withdrawals: declarations, Payment: paymentState(o), Fulfillment: fulfilmentState(o), Service: o.returnState(), Lifecycle: lifecycle(o.OrderState, o.Archived), Tags: o.Tags, Archived: o.Archived, Version: o.token()}, nil
}

type BulkAnnotationSelection struct {
	ID              int64  `json:"id" minimum:"1"`
	ExpectedVersion string `json:"expected_version" pattern:"^[a-f0-9]{64}$" doc:"The order row's version"`
}
type BulkAnnotationInput struct {
	Orders   []BulkAnnotationSelection `json:"orders" minItems:"1" maxItems:"100"`
	Add      []string                  `json:"add" maxItems:"20" doc:"Tags to add (1–40 characters); other tags stay"`
	Remove   []string                  `json:"remove" maxItems:"20" doc:"Tags to remove"`
	Archived *bool                     `json:"archived,omitempty" doc:"Archive or unarchive; omit to keep each order's archive state"`
}
type BulkAnnotationOutcome struct {
	ID     int64  `json:"id"`
	Status string `json:"status" enum:"applied,conflict,not_found,rejected,unknown" doc:"rejected: the order would exceed 20 tags; unknown: read the order before retrying"`
}
type BulkAnnotationResult struct {
	Items []BulkAnnotationOutcome `json:"items" doc:"One outcome per requested order, in request order"`
}

func bulkTags(in []string) ([]string, bool) {
	out := []string{}
	for _, tag := range in {
		tag = strings.TrimSpace(tag)
		if tag == "" || utf8.RuneCountInString(tag) > 40 {
			return nil, false
		}
		if !slices.Contains(out, tag) {
			out = append(out, tag)
		}
	}
	return out, true
}

func (s *Service) BulkAnnotate(ctx context.Context, actor audit.Actor, in BulkAnnotationInput) (BulkAnnotationResult, error) {
	add, okAdd := bulkTags(in.Add)
	remove, okRemove := bulkTags(in.Remove)
	if len(in.Add) > 20 || len(in.Remove) > 20 || !okAdd || !okRemove || len(in.Orders) < 1 || len(in.Orders) > 100 || len(add) == 0 && len(remove) == 0 && in.Archived == nil {
		return BulkAnnotationResult{}, ErrBulkAnnotationInvalid
	}
	for _, tag := range add {
		if slices.Contains(remove, tag) {
			return BulkAnnotationResult{}, ErrBulkAnnotationInvalid
		}
	}
	seen := map[int64]bool{}
	for _, o := range in.Orders {
		if o.ID < 1 || seen[o.ID] || !operationVersion.MatchString(o.ExpectedVersion) {
			return BulkAnnotationResult{}, ErrBulkAnnotationInvalid
		}
		seen[o.ID] = true
	}
	if actor.SupportName != "" && in.Archived != nil {
		return BulkAnnotationResult{}, refuse(403, "support_forbidden", "Support cannot change the archive.")
	}
	out := BulkAnnotationResult{}
	change := func(tags []string) []string {
		next := []string{}
		for _, tag := range tags {
			if !slices.Contains(remove, tag) {
				next = append(next, tag)
			}
		}
		for _, tag := range add {
			if !slices.Contains(next, tag) {
				next = append(next, tag)
			}
		}
		return next
	}
	for _, o := range in.Orders {
		_, err := s.changeAnnotations(ctx, actor, o.ID, o.ExpectedVersion, in.Archived, change)
		status := "applied"
		var refusal *Refusal
		switch {
		case errors.Is(err, ErrNotFound):
			status = "not_found"
		case errors.Is(err, ErrBulkAnnotationInvalid):
			status = "rejected"
		case errors.As(err, &refusal) && refusal.Code == "edit_conflict":
			status = "conflict"
		case err != nil:
			status = "unknown"
		}
		out.Items = append(out.Items, BulkAnnotationOutcome{ID: o.ID, Status: status})
	}
	s.audit(ctx, actor, audit.Write{Action: "orders.bulk_annotate", ResourceType: "order", Request: map[string]any{"count": len(in.Orders), "archived": in.Archived}, After: out}, nil)
	return out, nil
}

// PackingSlipLogo is the Brand logo (commerce-settings.md "Brand"), the merchant's own image URL.
type PackingSlipLogo struct {
	Src    string `json:"src"`
	Alt    string `json:"alt"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}
type PackingSlipStore struct {
	Logo     *PackingSlipLogo `json:"logo,omitempty" doc:"Brand logo; omitted without one"`
	Name     string           `json:"name"`
	Address1 string           `json:"address_1"`
	Address2 string           `json:"address_2"`
	City     string           `json:"city"`
	State    string           `json:"state"`
	Postcode string           `json:"postcode"`
	Country  string           `json:"country"`
}
type PackingSlipLine struct {
	Name     string         `json:"name"`
	SKU      string         `json:"sku"`
	Quantity int            `json:"quantity" doc:"Ordered less refunded"`
	Meta     []LineItemMeta `json:"meta" doc:"Shown options, e.g. Size: M"`
}
type PackingSlip struct {
	PickupPoint    *PickupPoint      `json:"pickup_point,omitempty"`
	ID             int64             `json:"id"`
	Number         string            `json:"number"`
	DateCreated    string            `json:"date_created" doc:"GMT"`
	ShippingMethod string            `json:"shipping_method"`
	CustomerNote   string            `json:"customer_note"`
	Shipping       OrderAddress      `json:"shipping"`
	Billing        OrderAddress      `json:"billing"`
	Items          []PackingSlipLine `json:"items"`
}
type PackingSlips struct {
	Store   PackingSlipStore `json:"store"`
	Slips   []PackingSlip    `json:"slips" doc:"Found orders, in request order. No prices."`
	Missing []int64          `json:"missing" doc:"Requested IDs that are not orders"`
}

// PackingSlips reads the store address and the requested orders.
func (s *Service) PackingSlips(ctx context.Context, store uuid.UUID, ids []int64) (PackingSlips, error) {
	seen := map[int64]bool{}
	for _, id := range ids {
		if id < 1 || seen[id] {
			return PackingSlips{}, ErrPackingSlipsInvalid
		}
		seen[id] = true
	}
	if len(ids) < 1 || len(ids) > 50 {
		return PackingSlips{}, ErrPackingSlipsInvalid
	}
	q := sqlc.New(s.deps.DB)
	settings, err := q.AdminOrderSettings(ctx)
	if err != nil {
		return PackingSlips{}, err
	}
	found, err := loadMany(ctx, q, store, ids)
	if err != nil {
		return PackingSlips{}, err
	}
	out := PackingSlips{Store: PackingSlipStore{Name: settings.Name, Address1: settings.BaseAddress, City: settings.BaseCity, State: settings.BaseState,
		Postcode: settings.BasePostcode, Country: settings.BaseCountry}, Slips: []PackingSlip{}, Missing: []int64{}}
	for _, id := range ids {
		o := found[id]
		if o == nil {
			out.Missing = append(out.Missing, id)
			continue
		}
		slip := PackingSlip{PickupPoint: pickupPoint(o.PickupPoint), ID: o.ID, Number: o.Number, DateCreated: gmt(o.CreatedAt), CustomerNote: o.CustomerNote, Shipping: address(o.ShippingAddress),
			Billing: address(o.BillingAddress), Items: []PackingSlipLine{}}
		methods := make([]string, 0, len(o.shipping))
		for _, l := range o.shipping {
			methods = append(methods, l.MethodTitle)
		}
		slip.ShippingMethod = strings.Join(methods, ", ")
		f := o.facts()
		for _, l := range o.lines {
			if left := int(l.Quantity) - f.refunded[l.ID]; left > 0 {
				slip.Items = append(slip.Items, PackingSlipLine{Name: lineName(l), SKU: l.Sku, Quantity: left, Meta: []LineItemMeta{}})
			}
		}
		out.Slips = append(out.Slips, slip)
	}
	return out, nil
}
