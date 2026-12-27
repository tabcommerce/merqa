package orders

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/platformevents"
)

// Shipments are the order's fulfilments (commerce.order_fulfillments): which
// units of which lines left, from where, with what tracking. A shipment never
// ships more than a line still has pending, and it is written with the order's
// version in one transaction behind the order's lock.

var (
	// ErrShipmentNotFound: no such shipment on the order, or one the caller did not create.
	ErrShipmentNotFound = errors.New("shipment not found")
	// ErrShipmentsUnavailable is kept for the API's error catalog; the store always records shipments.
	ErrShipmentsUnavailable = errors.New("this store cannot record shipments")
)

// Shipment is one fulfilment of the order.
type Shipment struct {
	ID             int64          `json:"id"`
	Status         string         `json:"status" doc:"fulfilled"`
	Items          []ShipmentItem `json:"items"`
	Carrier        string         `json:"carrier"`
	TrackingNumber string         `json:"tracking_number"`
	TrackingURL    string         `json:"tracking_url"`
	ShippedAt      string         `json:"shipped_at" doc:"GMT"`
	LocationID     *int64         `json:"location_id,omitempty" doc:"Location it ships from (0 = Unassigned); absent when none is recorded"`
}

type ShipmentItem struct {
	LineItemID int64 `json:"line_item_id" minimum:"1"`
	Quantity   int   `json:"quantity" minimum:"1"`
}

// ShipmentInput describes the desired shipment. Tracking-only edits keep
// its identity. A change to the units or location creates a new shipment.
type ShipmentInput struct {
	Items          []ShipmentItem `json:"items" minItems:"1" maxItems:"100"`
	Carrier        string         `json:"carrier" maxLength:"100"`
	TrackingNumber string         `json:"tracking_number" maxLength:"100"`
	TrackingURL    string         `json:"tracking_url" maxLength:"500" pattern:"^(https?://.*)?$"`
	// NotifyCustomer records that the customer should hear of this shipment.
	NotifyCustomer bool `json:"notify_customer"`
	// MarkCompleted also moves the order to completed, in the shipment's transaction.
	MarkCompleted bool `json:"mark_completed,omitempty"`
	// LocationID is where the items ship from. Omitted, the store implies it when every
	// shipped item is planned at one location; on update, the recorded one stays.
	LocationID *int64 `json:"location_id,omitempty" minimum:"0" doc:"0 = Unassigned"`
	// IdempotencyKey binds one shipment create or replacement. A repeat with the same key returns the
	// first shipment instead of shipping twice.
	IdempotencyKey string `json:"idempotency_key,omitempty" pattern:"^[A-Za-z0-9_-]{16,100}$"`
}

func safeTrackingURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	return u.String()
}

// shippable refuses a shipment on an order that cannot ship now.
func shippable(o *record) error {
	switch o.OrderState {
	case "cancelled", "failed", "refunded", "checkout-draft":
		return refuse(409, "order_closed", "An order that is "+o.OrderState+" cannot be shipped.")
	}
	if len(o.FulfillmentHolds) > 0 {
		return refuse(409, "fulfillment_held", "This order's fulfilment is on hold ("+strings.Join(o.FulfillmentHolds, ", ")+"). Resolve the hold before shipping.")
	}
	return nil
}

// planned is the shipment as it will be stored: its items and where it ships from.
type planned struct {
	items    []byte
	location pgtype.Int8
	units    int
}

// plan checks a shipment against the order behind its lock. except is the shipment being replaced:
// its own units count as pending again.
func (o *record) plan(ctx context.Context, q *sqlc.Queries, in ShipmentInput, except *sqlc.AdminOrderFulfillmentsRow) (planned, error) {
	var out planned
	if err := shippable(o); err != nil {
		return out, err
	}
	if len(in.Items) < 1 || len(in.Items) > 100 {
		return out, refuse(422, "shipment_invalid", "A shipment has 1–100 different items.")
	}
	skip := uuid.Nil
	if except != nil {
		skip = except.ID
	}
	pending := o.pending(o.facts(), skip)
	items := make([]shippedItem, 0, len(in.Items))
	for _, it := range in.Items {
		if it.Quantity < 1 || slices.ContainsFunc(items, func(s shippedItem) bool { return s.LineID == it.LineItemID }) {
			return out, refuse(422, "shipment_invalid", "A shipment has 1–100 different items.")
		}
		line := o.line(it.LineItemID)
		if line == nil {
			return out, refuse(422, "unknown_line", "An item of this shipment is not on the order.")
		}
		if it.Quantity > pending[line.ID] {
			return out, refuse(422, "quantity_unavailable", fmt.Sprintf("%s has %d left to ship.", lineName(*line), pending[line.ID]))
		}
		items = append(items, shippedItem{LineID: it.LineItemID, Quantity: it.Quantity})
		out.units += it.Quantity
	}
	rows, err := q.AdminOrderPlan(ctx, o.ID)
	if err != nil {
		return out, err
	}
	// Where the shipped lines are planned: a line without a plan (untracked stock) ships from anywhere.
	at := map[int64][]int64{}
	for _, p := range rows {
		if !p.Backorder && p.OwnerID > 0 && p.LocationID > 0 && !slices.Contains(at[p.LineID], p.LocationID) {
			at[p.LineID] = append(at[p.LineID], p.LocationID)
		}
	}
	switch {
	case in.LocationID != nil:
		for _, it := range items {
			if places := at[it.LineID]; len(places) > 0 && !slices.Contains(places, *in.LocationID) {
				return out, refuse(422, "location_mismatch", "An item of this shipment is not planned at that location.")
			}
		}
		out.location = pgtype.Int8{Int64: *in.LocationID, Valid: true}
	case except != nil:
		out.location = except.LocationID
	default:
		var implied []int64
		for _, it := range items {
			for _, place := range at[it.LineID] {
				if !slices.Contains(implied, place) {
					implied = append(implied, place)
				}
			}
		}
		if len(implied) > 1 {
			return out, refuse(422, "location_required", "These items are planned at more than one location. Choose the location this shipment leaves from.")
		}
		if len(implied) == 1 {
			out.location = pgtype.Int8{Int64: implied[0], Valid: true}
		}
	}
	// A shipment leaves one location: it cannot take the units another location still has to ship.
	if out.location.Valid {
		others := make([]sqlc.AdminOrderFulfillmentsRow, 0, len(o.fulfillments))
		for _, f := range o.fulfillments {
			if f.ID != skip {
				others = append(others, f)
			}
		}
		elsewhere := map[int64]int{}
		for _, place := range locations(rows, others, pending) {
			for _, l := range place.Lines {
				if place.LocationID > 0 && place.LocationID != out.location.Int64 && !l.Backorder {
					elsewhere[l.ItemID] += l.Unfulfilled
				}
			}
		}
		for _, it := range items {
			if it.Quantity > pending[it.LineID]-elsewhere[it.LineID] {
				return out, refuse(422, "location_mismatch", "This shipment has more of an item than that location has to ship.")
			}
		}
	}
	out.items, err = json.Marshal(items)
	return out, err
}

func shipmentNote(verb string, p planned, in ShipmentInput) string {
	body := fmt.Sprintf("Shipment %s: %d item(s)", verb, p.units)
	if in.Carrier != "" {
		body += " with " + in.Carrier
	}
	if in.TrackingNumber != "" {
		body += ", tracking " + in.TrackingNumber
	}
	return body + "."
}

// ship writes one new shipment behind the order's lock and answers its id.
func (s *Service) ship(ctx context.Context, tx pgx.Tx, q *sqlc.Queries, o *record, in ShipmentInput) (uuid.UUID, error) {
	p, err := o.plan(ctx, q, in, nil)
	if err != nil {
		return uuid.Nil, err
	}
	return s.insertShipment(ctx, tx, q, o, in, p)
}

func (s *Service) insertShipment(ctx context.Context, tx pgx.Tx, q *sqlc.Queries, o *record, in ShipmentInput, p planned) (uuid.UUID, error) {
	now := stamp(s.now())
	id, err := q.AdminInsertFulfillment(ctx, sqlc.AdminInsertFulfillmentParams{OrderID: o.ID, LocationID: p.location, TrackingCompany: in.Carrier,
		TrackingNumber: in.TrackingNumber, TrackingUrl: safeTrackingURL(in.TrackingURL), Items: p.items, NotifyCustomer: in.NotifyCustomer, At: now})
	if err != nil {
		return uuid.Nil, err
	}
	if in.NotifyCustomer {
		if err := platformevents.PublishShipment(ctx, tx, o.ID, id); err != nil {
			return uuid.Nil, err
		}
	}
	if err := s.afterShipment(ctx, tx, q, o, in.MarkCompleted); err != nil {
		return uuid.Nil, err
	}
	_, err = systemNote(ctx, q, o.ID, in.NotifyCustomer, shipmentNote("created", p, in), "", "shipment_created", map[string]string{"count": fmt.Sprint(p.units), "carrier": in.Carrier, "tracking": in.TrackingNumber})
	return id, err
}

// afterShipment moves the order's version with its shipments, completing the order when asked.
func (s *Service) afterShipment(ctx context.Context, tx pgx.Tx, q *sqlc.Queries, o *record, complete bool) error {
	now := stamp(s.now())
	if complete && o.OrderState != "completed" {
		if !allowed(o.OrderState, "completed") {
			return refuse(409, "status_transition_refused", "An order that is "+o.OrderState+" cannot be completed.")
		}
		_, err := q.AdminSetOrderState(ctx, sqlc.AdminSetOrderStateParams{OrderState: "completed", StockState: o.StockState, At: now, ID: o.ID})
		if err != nil {
			return err
		}
		if o.offline() {
			return platformevents.Publish(ctx, tx, "order.fulfilled", 0, o.ID)
		}
		return nil
	}
	_, err := q.AdminTouchOrder(ctx, sqlc.AdminTouchOrderParams{At: now, ID: o.ID})
	return err
}

type shipmentReceipt struct {
	FulfillmentID  uuid.UUID `json:"fulfillment_id"`
	ShipmentID     int64     `json:"shipment_id"`
	InstallationID string    `json:"installation_id,omitempty"`
}

// CreateShipment ships the given quantities, then optionally completes the order.
func (s *Service) CreateShipment(ctx context.Context, actor audit.Actor, orderID int64, in ShipmentInput) (Order, error) {
	var made shipmentReceipt
	err := s.lockedTx(ctx, actor.StoreID, orderID, func(tx pgx.Tx, q *sqlc.Queries, o *record) error {
		key, want := commandKey("order.shipment", orderID, in.IdempotencyKey), digest(in)
		if in.IdempotencyKey != "" {
			row, found, err := replayed(ctx, q, actor.StoreID, key, "order.shipment", want)
			if err != nil || found {
				_ = json.Unmarshal(row.Response, &made)
				return err
			}
		}
		id, err := s.ship(ctx, tx, q, o, in)
		if err != nil {
			return err
		}
		made = shipmentReceipt{FulfillmentID: id, ShipmentID: shipmentID(id)}
		if in.IdempotencyKey == "" {
			return nil
		}
		return receipt(ctx, q, actor.StoreID, orderID, key, "order.shipment", want, "completed", made)
	})
	s.audit(ctx, actor, audit.Write{
		Action: "order.create_shipment", ResourceType: "order", ResourceID: ref(orderID), Request: in, After: map[string]any{"shipment_id": made.ShipmentID},
	}, err)
	if err != nil {
		return Order{}, err
	}
	return s.readAfterWrite(ctx, actor.StoreID, orderID)
}

// A reordered payload is still a tracking edit if all quantities match.
func sameShipmentLines(a, b []byte) bool {
	units := func(raw []byte) map[int64]int {
		out := map[int64]int{}
		for _, item := range shippedItems(raw) {
			out[item.LineID] = item.Quantity
		}
		return out
	}
	return maps.Equal(units(a), units(b))
}

// UpdateShipment preserves the original shipment facts on correction.
func (s *Service) UpdateShipment(ctx context.Context, actor audit.Actor, orderID, shipment int64, in ShipmentInput) (Order, error) {
	err := s.lockedTx(ctx, actor.StoreID, orderID, func(tx pgx.Tx, q *sqlc.Queries, o *record) error {
		key, want := commandKey("order.shipment_edit", orderID, in.IdempotencyKey), digest(map[string]any{"shipment_id": shipment, "shipment": in})
		if in.IdempotencyKey != "" {
			if _, found, err := replayed(ctx, q, actor.StoreID, key, "order.shipment_edit", want); err != nil || found {
				return err
			}
		}
		current := o.fulfillment(shipment)
		if current == nil {
			return ErrShipmentNotFound
		}
		p, err := o.plan(ctx, q, in, current)
		if err != nil {
			return err
		}
		id := current.ID
		if p.location != current.LocationID || !sameShipmentLines(current.Items, p.items) {
			if err := o.checkReturnCoverage(current.ID, p.items); err != nil {
				return err
			}
			at := s.now().UTC()
			if err := markReversed(ctx, q, orderID, current.ID, at); err != nil {
				return err
			}
			id, err = s.insertShipment(ctx, tx, q, o, in, p)
			if err != nil {
				return err
			}
			reason := "items_corrected"
			if p.location != current.LocationID {
				reason = "location_corrected"
			}
			if err = recordReversal(ctx, q, actor, orderID, current.ID, id, uuid.Nil, at, reason); err != nil {
				return err
			}
		} else {
			n, err := q.AdminUpdateShipmentTracking(ctx, sqlc.AdminUpdateShipmentTrackingParams{TrackingCompany: in.Carrier, TrackingNumber: in.TrackingNumber,
				TrackingUrl: safeTrackingURL(in.TrackingURL), NotifyCustomer: in.NotifyCustomer, At: stamp(s.now()), OrderID: orderID, ID: current.ID})
			if err != nil {
				return err
			}
			if n != 1 {
				return ErrShipmentNotFound
			}
			if err := s.afterShipment(ctx, tx, q, o, in.MarkCompleted); err != nil {
				return err
			}
			if _, err := systemNote(ctx, q, orderID, in.NotifyCustomer, shipmentNote("updated", p, in), "", "shipment_updated", map[string]string{"count": fmt.Sprint(p.units), "carrier": in.Carrier, "tracking": in.TrackingNumber}); err != nil {
				return err
			}
		}
		if in.IdempotencyKey == "" {
			return nil
		}
		return receipt(ctx, q, actor.StoreID, orderID, key, "order.shipment_edit", want, "completed", shipmentReceipt{FulfillmentID: id, ShipmentID: shipmentID(id)})
	})
	s.audit(ctx, actor, audit.Write{
		Action: "order.update_shipment", ResourceType: "order", ResourceID: ref(orderID), Request: map[string]any{"shipment_id": shipment, "shipment": in},
	}, err)
	if err != nil {
		return Order{}, err
	}
	return s.readAfterWrite(ctx, actor.StoreID, orderID)
}

func markReversed(ctx context.Context, q *sqlc.Queries, order int64, id uuid.UUID, at time.Time) error {
	n, err := q.AdminReverseFulfillment(ctx, sqlc.AdminReverseFulfillmentParams{OrderID: order, ID: id, At: stamp(at)})
	if err != nil {
		return err
	}
	if n != 1 {
		return refuse(409, "shipment_linked", "A shipment linked to a return or an active shipping label cannot be reversed.")
	}
	return nil
}

// The UUID keys the permanent receipt. The private timeline carries the
// same facts, including the correction target, through store export.
func recordReversal(ctx context.Context, q *sqlc.Queries, actor audit.Actor, order int64, original, replacement, installation uuid.UUID, at time.Time, reason string) error {
	const action = "order.shipment_reverse"
	key := commandKey(action, order, original.String())
	params := map[string]string{"fulfillment_id": original.String(), "reason": reason, "reversed_at": at.Format(time.RFC3339Nano)}
	switch {
	case actor.IntegrationID != uuid.Nil:
		params["integration_id"] = actor.IntegrationID.String()
	case installation != uuid.Nil:
		params["installation_id"] = installation.String()
	case actor.SupportName != "":
		params["support_name"] = actor.SupportName
	default:
		params["user_id"] = actor.UserID.String()
	}
	body := fmt.Sprintf("Shipment %d reversed.", shipmentID(original))
	if replacement != uuid.Nil {
		params["replacement_id"] = replacement.String()
		body = fmt.Sprintf("Shipment %d corrected by shipment %d.", shipmentID(original), shipmentID(replacement))
	}
	if err := receipt(ctx, q, actor.StoreID, order, key, action, digest(params), "completed", params); err != nil {
		return err
	}
	_, err := systemNote(ctx, q, order, false, body, key.String(), "shipment_reversed", params)
	return err
}

func (s *Service) unship(ctx context.Context, q *sqlc.Queries, o *record, id uuid.UUID, actor audit.Actor, installation uuid.UUID) error {
	if err := o.checkReturnCoverage(id, nil); err != nil {
		return err
	}
	at := s.now().UTC()
	if err := markReversed(ctx, q, o.ID, id, at); err != nil {
		return err
	}
	if _, err := q.AdminTouchOrder(ctx, sqlc.AdminTouchOrderParams{At: stamp(at), ID: o.ID}); err != nil {
		return err
	}
	reason := "admin_reversal"
	if installation != uuid.Nil {
		reason = "app_reversal"
	}
	return recordReversal(ctx, q, actor, o.ID, id, uuid.Nil, installation, at, reason)
}

// DeleteShipment reverses the shipment so its units become pending again.
func (s *Service) DeleteShipment(ctx context.Context, actor audit.Actor, orderID, shipment int64) (Order, error) {
	err := s.lockedTx(ctx, actor.StoreID, orderID, func(tx pgx.Tx, q *sqlc.Queries, o *record) error {
		current := o.fulfillment(shipment)
		if current == nil {
			return ErrShipmentNotFound
		}
		return s.unship(ctx, q, o, current.ID, actor, uuid.Nil)
	})
	s.audit(ctx, actor, audit.Write{
		Action: "order.delete_shipment", ResourceType: "order", ResourceID: ref(orderID), Request: map[string]any{"shipment_id": shipment},
	}, err)
	if err != nil {
		return Order{}, err
	}
	return s.readAfterWrite(ctx, actor.StoreID, orderID)
}

// App shipments are shipments an app installation creates through the
// restricted shipments.write scope (public-admin-api.md "Order shipments").
// They are ordinary shipments; a receipt names the installation and its
// idempotency key, so a repeat finds the shipment and only its maker may delete it.

// AppShipmentInput is one shipment an app asks for, under its own idempotency key.
type AppShipmentInput struct {
	IdempotencyKey string
	Items          []ShipmentItem
	Carrier        string
	TrackingNumber string
	TrackingURL    string
	NotifyCustomer bool
	// LocationID follows inventory-operations.md "Shipment location"; nil lets the store imply it.
	LocationID *int64
}

const appShipment = "order.app_shipment"

// appKey binds an app's key to its installation and the order: two apps choosing the same key
// never meet, and one key reused on another order is another shipment.
func appKey(installation uuid.UUID, order int64, key string) uuid.UUID {
	return uuid.NewSHA1(keySpace, []byte(appShipment+"\x00"+installation.String()+"\x00"+ref(order)+"\x00"+key))
}

// CreateAppShipment ships lines for an installation once per idempotency key.
// It answers the shipment and whether this call created it.
func (s *Service) CreateAppShipment(ctx context.Context, actor audit.Actor, installation uuid.UUID, orderID int64, in AppShipmentInput) (Shipment, bool, error) {
	var out Shipment
	created := false
	input := ShipmentInput{Items: in.Items, Carrier: in.Carrier, TrackingNumber: in.TrackingNumber, TrackingURL: in.TrackingURL, NotifyCustomer: in.NotifyCustomer, LocationID: in.LocationID}
	key := appKey(installation, orderID, in.IdempotencyKey)
	err := s.lockedTx(ctx, actor.StoreID, orderID, func(tx pgx.Tx, q *sqlc.Queries, o *record) error {
		row, found, err := replayed(ctx, q, actor.StoreID, key, appShipment, digest(input))
		if err != nil {
			return err
		}
		if found {
			var made shipmentReceipt
			if err := json.Unmarshal(row.Response, &made); err != nil {
				return err
			}
			if current := o.fulfillment(made.ShipmentID); current != nil && current.ID == made.FulfillmentID {
				out = shipment(*current)
				return nil
			}
			return refuse(409, "shipment_reversed", "This shipment was reversed. Use a new key to ship again.")
		}
		id, err := s.ship(ctx, tx, q, o, input)
		if err != nil {
			return err
		}
		made, err := q.AdminOrderFulfillments(ctx, []int64{orderID})
		if err != nil {
			return err
		}
		for _, f := range made {
			if f.ID == id {
				out, created = shipment(f), true
			}
		}
		return receipt(ctx, q, actor.StoreID, orderID, key, appShipment, digest(input), "completed",
			shipmentReceipt{FulfillmentID: id, ShipmentID: shipmentID(id), InstallationID: installation.String()})
	})
	if created || err != nil {
		s.audit(ctx, actor, audit.Write{
			Action: "order.create_shipment", ResourceType: "order", ResourceID: ref(orderID),
			Request: map[string]any{"items": in.Items, "carrier": in.Carrier, "notify_customer": in.NotifyCustomer, "installation_id": installation, "location_id": in.LocationID},
			After:   map[string]any{"shipment_id": out.ID},
		}, err)
	}
	return out, created, err
}

// DeleteAppShipment reverses a shipment the installation created; any other is not found.
func (s *Service) DeleteAppShipment(ctx context.Context, actor audit.Actor, installation uuid.UUID, orderID, shipment int64) error {
	err := s.lockedTx(ctx, actor.StoreID, orderID, func(tx pgx.Tx, q *sqlc.Queries, o *record) error {
		current := o.fulfillment(shipment)
		if current == nil {
			return ErrShipmentNotFound
		}
		_, err := q.AdminAppShipmentReceipt(ctx, sqlc.AdminAppShipmentReceiptParams{OrderID: orderID, FulfillmentID: current.ID.String(), InstallationID: installation.String()})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrShipmentNotFound
		}
		if err != nil {
			return err
		}
		return s.unship(ctx, q, o, current.ID, actor, installation)
	})
	if errors.Is(err, ErrNotFound) {
		err = ErrShipmentNotFound
	}
	if !errors.Is(err, ErrShipmentNotFound) {
		s.audit(ctx, actor, audit.Write{
			Action: "order.delete_shipment", ResourceType: "order", ResourceID: ref(orderID),
			Request: map[string]any{"shipment_id": shipment, "installation_id": installation},
		}, err)
	}
	return err
}

// LineWeights reads each line's unit weight, in the store's weight unit, from
// its variant or product (a variant without one inherits its product's).
// A line whose product has none is absent.
func (s *Service) LineWeights(ctx context.Context, storeID uuid.UUID, lines []LineItem) (map[int64]string, error) {
	out := map[int64]string{}
	type item struct {
		ProductID int64 `json:"product_id"`
		VariantID int64 `json:"variant_id"`
	}
	var wanted []item
	for _, l := range lines {
		if it := (item{l.ProductID, l.VariationID}); l.ProductID > 0 && !slices.Contains(wanted, it) {
			wanted = append(wanted, it)
		}
	}
	if len(wanted) == 0 {
		return out, nil
	}
	raw, err := json.Marshal(wanted)
	if err != nil {
		return out, err
	}
	rows, err := sqlc.New(s.deps.DB).AdminOrderLineWeights(ctx, raw)
	if err != nil {
		return out, err
	}
	weights := map[item]string{}
	for _, r := range rows {
		weights[item{r.ProductID, r.VariantID}] = strings.TrimSpace(r.Weight)
	}
	for _, l := range lines {
		if w := weights[item{l.ProductID, l.VariationID}]; w != "" && rat(w).Sign() > 0 {
			out[l.ID] = strings.TrimRight(strings.TrimRight(rat(w).FloatString(6), "0"), ".")
		}
	}
	return out, nil
}

var ErrBatchShipmentInvalid = errors.New("choose 1–25 different orders with reviewed versions and valid quantities")

type ShipmentPreviewItem struct {
	LineItemID int64  `json:"line_item_id"`
	Name       string `json:"name"`
	Quantity   int    `json:"quantity"`
}
type ShipmentPreviewRow struct {
	ID       int64                 `json:"id"`
	Number   string                `json:"number"`
	Version  string                `json:"version"`
	Eligible bool                  `json:"eligible"`
	Message  string                `json:"message"`
	Items    []ShipmentPreviewItem `json:"items"`
}
type ShipmentPreview struct {
	Rows []ShipmentPreviewRow `json:"rows"`
}
type BatchShipmentItem struct {
	ID              int64         `json:"id" minimum:"1"`
	ExpectedVersion string        `json:"expected_version" minLength:"64" maxLength:"64"`
	Shipment        ShipmentInput `json:"shipment"`
}
type BatchShipmentInput struct {
	Key   string              `json:"key" format:"uuid"`
	Items []BatchShipmentItem `json:"items" minItems:"1" maxItems:"25"`
}
type BatchShipmentOutcome struct {
	ID         int64  `json:"id"`
	ShipmentID int64  `json:"shipment_id"`
	Status     string `json:"status" enum:"saved,failed,unknown"`
	Message    string `json:"message"`
}
type BatchShipmentResult struct {
	Rows []BatchShipmentOutcome `json:"rows"`
}

func validShipmentIDs(ids []int64) bool {
	if len(ids) < 1 || len(ids) > 25 {
		return false
	}
	seen := map[int64]bool{}
	for _, id := range ids {
		if id < 1 || seen[id] {
			return false
		}
		seen[id] = true
	}
	return true
}

// PreviewShipments says, for each chosen order, what one shipment of everything still pending would hold.
func (s *Service) PreviewShipments(ctx context.Context, store uuid.UUID, ids []int64) (ShipmentPreview, error) {
	if !validShipmentIDs(ids) {
		return ShipmentPreview{}, ErrBatchShipmentInvalid
	}
	found, err := loadMany(ctx, sqlc.New(s.deps.DB), store, ids)
	if err != nil {
		return ShipmentPreview{}, err
	}
	out := ShipmentPreview{Rows: make([]ShipmentPreviewRow, 0, len(ids))}
	for _, id := range ids {
		o := found[id]
		if o == nil {
			out.Rows = append(out.Rows, ShipmentPreviewRow{ID: id, Message: "This order was not found.", Items: []ShipmentPreviewItem{}})
			continue
		}
		row := ShipmentPreviewRow{ID: id, Number: o.Number, Version: o.token(), Items: []ShipmentPreviewItem{}}
		pending := o.pending(o.facts(), uuid.Nil)
		for _, l := range o.lines {
			if pending[l.ID] > 0 {
				row.Items = append(row.Items, ShipmentPreviewItem{LineItemID: l.ID, Name: lineName(l), Quantity: pending[l.ID]})
			}
		}
		var refusal *Refusal
		switch err := shippable(o); {
		case errors.As(err, &refusal):
			row.Message = refusal.Message
		case len(row.Items) == 0:
			row.Message = "Nothing is left to ship."
		default:
			row.Eligible = true
		}
		out.Rows = append(out.Rows, row)
	}
	return out, nil
}

// batchShip ships one order of a batch in its own transaction: every order answers for itself.
func (s *Service) batchShip(ctx context.Context, store uuid.UUID, batch string, item BatchShipmentItem) BatchShipmentOutcome {
	out := BatchShipmentOutcome{ID: item.ID, Status: "saved"}
	err := s.lockedTx(ctx, store, item.ID, func(tx pgx.Tx, q *sqlc.Queries, o *record) error {
		key, want := commandKey("order.batch_shipment", item.ID, batch), digest(item.Shipment)
		row, found, err := replayed(ctx, q, store, key, "order.batch_shipment", want)
		if err != nil || found {
			var made shipmentReceipt
			_ = json.Unmarshal(row.Response, &made)
			out.ShipmentID = made.ShipmentID
			return err
		}
		if o.token() != item.ExpectedVersion {
			return errStale()
		}
		id, err := s.ship(ctx, tx, q, o, item.Shipment)
		if err != nil {
			return err
		}
		out.ShipmentID = shipmentID(id)
		return receipt(ctx, q, store, item.ID, key, "order.batch_shipment", want, "completed", shipmentReceipt{FulfillmentID: id, ShipmentID: out.ShipmentID})
	})
	var refusal *Refusal
	switch {
	case err == nil:
	case errors.As(err, &refusal):
		out = BatchShipmentOutcome{ID: item.ID, Status: "failed", Message: refusal.Message}
	case errors.Is(err, ErrNotFound):
		out = BatchShipmentOutcome{ID: item.ID, Status: "failed", Message: "This order was not found."}
	default:
		out = BatchShipmentOutcome{ID: item.ID, Status: "unknown", Message: "The store did not confirm this shipment. Recheck the same operation."}
	}
	return out
}

// BatchShipments ships up to 25 orders, each under its own lock and reviewed version. A repeat of
// the same key answers each order's first result.
func (s *Service) BatchShipments(ctx context.Context, actor audit.Actor, in BatchShipmentInput) (BatchShipmentResult, error) {
	if _, err := uuid.Parse(in.Key); err != nil {
		return BatchShipmentResult{}, ErrBatchShipmentInvalid
	}
	ids := make([]int64, len(in.Items))
	for i, row := range in.Items {
		ids[i] = row.ID
		if len(row.ExpectedVersion) != 64 || len(row.Shipment.Items) < 1 || len(row.Shipment.Items) > 100 || row.Shipment.MarkCompleted {
			return BatchShipmentResult{}, ErrBatchShipmentInvalid
		}
		seen := map[int64]bool{}
		for _, line := range row.Shipment.Items {
			if line.LineItemID < 1 || seen[line.LineItemID] || line.Quantity < 1 || line.Quantity > 10000 {
				return BatchShipmentResult{}, ErrBatchShipmentInvalid
			}
			seen[line.LineItemID] = true
		}
		if row.Shipment.TrackingURL != "" && !strings.HasPrefix(row.Shipment.TrackingURL, "https://") && !strings.HasPrefix(row.Shipment.TrackingURL, "http://") {
			return BatchShipmentResult{}, ErrBatchShipmentInvalid
		}
	}
	if !validShipmentIDs(ids) {
		return BatchShipmentResult{}, ErrBatchShipmentInvalid
	}
	out := BatchShipmentResult{Rows: make([]BatchShipmentOutcome, len(in.Items))}
	var auditErr error
	for i, item := range in.Items {
		out.Rows[i] = s.batchShip(ctx, actor.StoreID, in.Key, item)
		if out.Rows[i].Status != "saved" && auditErr == nil {
			auditErr = errors.New("some shipments were not saved")
		}
	}
	s.audit(ctx, actor, audit.Write{Action: "order.batch_shipments", ResourceType: "order", Request: map[string]any{"operation_key": in.Key, "ids": ids}, After: out}, auditErr)
	return out, nil
}
