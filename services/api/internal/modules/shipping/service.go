// Package shipping owns a store's shipping options (shipping.md): they are
// stored in PostgreSQL and changed under the store's runtime revision, which
// the runtime module applies after each change. The facts the options refer to
// (markets, locations, currency, where the store ships) are the store's own
// rows too (facts.go).
package shipping

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/runtime"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

// State is a state or province of a country (Admin address forms and tax
// rates read them from the shipping snapshot).
type State struct {
	Code string `json:"code"`
	Name string `json:"name"`
}
type Country struct {
	Code   string  `json:"code"`
	Name   string  `json:"name"`
	States []State `json:"states"`
}

// Market is a market as shipping sees it: Shipping is its own policy
// (custom|inherit) and SourceID the market whose options it quotes.
type Market struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Primary      bool     `json:"primary"`
	Active       bool     `json:"active"`
	Countries    []string `json:"countries"`
	ParentID     string   `json:"parent_id"`
	StorefrontID string   `json:"storefront_id"`
	Shipping     string   `json:"shipping"`
	SourceID     string   `json:"source_id"`
}

// Band is one range of an amount or weight rate: minimum inclusive, maximum
// exclusive, blank maximum unbounded.
type Band struct {
	Minimum string `json:"minimum"`
	Maximum string `json:"maximum"`
	Cost    string `json:"cost"`
}

// Transit is a rate's transit time in business days (1 to 99, minimum not
// above maximum).
type Transit struct {
	Minimum int `json:"minimum"`
	Maximum int `json:"maximum"`
}

// Rate is one price of an option (shipping.md "Option"): Collections is
// Applies to (empty: all products), Locations is Ships from (empty: all
// locations). An option prices one way: its rates share one Type; the first is
// the option's price and each further one names collections or locations.
// There are no state or postcode conditions: a state's own shipping is a
// sub-region market. Its JSON is the stored and the
// delivered form: every key present, lists never null.
type Rate struct {
	ID              string   `json:"id"`
	Type            string   `json:"type"`
	Cost            string   `json:"cost"`
	Bands           []Band   `json:"bands"`
	TransitTime     *Transit `json:"transit_time"`
	DeliveryDetails string   `json:"delivery_details"`
	Collections     []int64  `json:"collections"`
	Locations       []int64  `json:"locations"`
}

// Option is one shipping option of a market. The platform assigns its ID
// (never reused), its place in the market's list and whether it is offered.
type Option struct {
	ID       int64  `json:"id"`
	MarketID string `json:"market_id"`
	Enabled  bool   `json:"enabled"`
	Title    string `json:"title"`
	FreeOver string `json:"free_over"`
	Rates    []Rate `json:"rates"`
	// Only address options are visible. Stored pickup options remain dormant.
	Delivery string   `json:"delivery"`
	Carriers []string `json:"carriers"`
	// PickupStatus says whether a pickup option is offered and else why (pickup-points.md "Admin"); empty
	// for an address option. Computed for the snapshot, never stored.
	PickupStatus string `json:"pickup_status,omitempty"`
}

// Delivery kinds of an option.
const (
	DeliveryAddress     = "address"
	DeliveryPickupPoint = "pickup_point"
)

// Snapshot states retained for existing API clients.
const (
	PickupNotInstalled = "not_installed"
	PickupNoCarriers   = "no_carriers"
	PickupReady        = "ready"
)

// PickupCarrier lists countries served by a carrier.
type PickupCarrier struct {
	Code      string   `json:"code"`
	Name      string   `json:"name"`
	Countries []string `json:"countries"`
}

// Pickup is the store's pickup state: whether pickup options can be offered, and with which carriers.
type Pickup struct {
	State string `json:"state"`
	// Reason identifies why no carriers are available.
	Reason       string          `json:"reason"`
	ProviderName string          `json:"provider_name"`
	Carriers     []PickupCarrier `json:"carriers"`
	// LimitsNarrowed: a reported weight limit was measured with a sample parcel and may be lower than the carrier's.
	LimitsNarrowed bool `json:"limits_narrowed"`
	// StateTaxCountries are the countries where the store offers no pickup point because its tax there depends
	// on a state no point's postcode tells (pickup-points.md "Tax"), from its own tax rates; sorted, never nil.
	StateTaxCountries []string `json:"state_tax_countries"`
	// StateTaxAnywhere: they are blocked by a tax rate with a state and no country (it applies in every country).
	StateTaxAnywhere bool `json:"state_tax_anywhere"`
}

// PickupReader is absent while carrier pickup is dormant.
type PickupReader func(context.Context, uuid.UUID) (Pickup, error)

// Location is an inventory location, for ships-from. The pickup fields are
// dormant (shipping.md "Pickup in store").
type Location struct {
	ID                 int64  `json:"id"`
	Name               string `json:"name"`
	CountryCode        string `json:"country_code"`
	State              string `json:"state"`
	City               string `json:"city"`
	Postcode           string `json:"postcode"`
	Address            string `json:"address"`
	Phone              string `json:"phone"`
	Active             bool   `json:"active"`
	FulfillsOnline     bool   `json:"fulfills_online"`
	PickupEnabled      bool   `json:"pickup_enabled"`
	PickupTime         string `json:"pickup_time"`
	PickupInstructions string `json:"pickup_instructions"`
}

// Snapshot is what Admin reads: the store's options, the state of its runtime
// and the facts the options refer to, all from PostgreSQL. Version is the
// runtime revision; Pending says the newest revision is not applied yet.
// BaseCountry (the store address) and ShippingCountries (where the store ships)
// let Admin suggest transit times.
type Snapshot struct {
	Version           string
	Pending           bool
	Currency          string
	Decimals          int
	WeightUnit        string
	Countries         []Country
	BaseCountry       string
	ShippingCountries []string
	Markets           []Market
	Options           []Option
	Locations         []Location
	Pickup            Pickup
}

// Mutation is the union of every action's fields: save-option reads MarketID,
// ID (0 creates), Enabled, Title, FreeOver and Rates; delete-option MarketID
// and ID; reorder-options MarketID and IDs; set-policy MarketID and Mode.
type Mutation struct {
	Version  string
	Key      string
	MarketID string
	ID       int64
	Enabled  *bool
	Title    string
	FreeOver string
	Rates    []Rate
	IDs      []int64
	Mode     string
	// Delivery and Carriers: nil keeps a stored option's (address on a new one).
	Delivery *string
	Carriers []string
}

var (
	// ErrConflict: the store's shipping changed since the client read it.
	ErrConflict = errors.New("Shipping was changed elsewhere since you opened it. Reload to see the latest version, then make your change again.")
	// ErrIdempotency: the idempotency key was last used for another change.
	ErrIdempotency = errors.New("This save was already used for different changes. Reload shipping and save again.")
	// ErrMarketNotFound and ErrOptionNotFound: the change names something the store does not have.
	ErrMarketNotFound = errors.New("This market no longer exists.")
	ErrOptionNotFound = errors.New("This shipping option no longer exists.")
)

// PickupUnavailableError refuses saving a pickup option while the store cannot offer pickup points: State
// says why (pickup-points.md "Admin").
type PickupUnavailableError struct{ State string }

func (e *PickupUnavailableError) Error() string {
	return "Carrier pickup points are unavailable."
}

// RefusedError is a change the store's current setup does not allow: options
// of a market that follows another's shipping, or a policy for Store default.
type RefusedError struct{ Message string }

func (e *RefusedError) Error() string { return e.Message }

type Deps struct {
	DB *pgxpool.Pool
	// Runtime applies the store's runtime revision after a change.
	Runtime *runtime.Service
	Record  func(context.Context, audit.Actor, audit.Write, error)
	Logger  *slog.Logger
	// Pickup is nil for address-only shipping.
	Pickup PickupReader
}
type Service struct{ deps Deps }

func New(d Deps) *Service { return &Service{deps: d} }

// state is what Postgres holds for a store: its runtime revision, the
// revision last applied, the last applied intent, its options ordered by
// market then position, and its market rows (none for a store without a
// markets document), as one read.
type state struct {
	revision   int64
	delivered  int64
	lastIntent string
	options    []Option
	marketRows json.RawMessage
}

func (st state) market(id string) []Option {
	out := []Option{}
	for _, o := range st.options {
		if o.MarketID == id {
			out = append(out, o)
		}
	}
	return out
}

func (s *Service) state(ctx context.Context, store uuid.UUID) (state, error) {
	row, err := sqlc.New(s.deps.DB).GetShippingState(ctx)
	if err != nil {
		return state{}, err
	}
	out := state{revision: row.Revision, delivered: row.DeliveredRevision, lastIntent: row.LastIntent, marketRows: row.MarketRows}
	return out, json.Unmarshal(row.Options, &out.options)
}

// pickup is the store's pickup state, with the countries where its tax by state stops pickup points.
func (s *Service) pickup(ctx context.Context, store uuid.UUID, f facts) (Pickup, error) {
	out := Pickup{State: PickupNotInstalled, Carriers: []PickupCarrier{}}
	if s.deps.Pickup != nil {
		p, err := s.deps.Pickup(ctx, store)
		if err != nil {
			return Pickup{}, err
		}
		out = p
	}
	out.StateTaxCountries = append([]string{}, f.PickupStateTax...)
	out.StateTaxAnywhere = f.PickupStateTaxAnywhere
	return out, nil
}

func snapshot(f facts, st state, p Pickup) Snapshot {
	return Snapshot{Version: strconv.FormatInt(st.revision, 10), Pending: st.delivered < st.revision,
		Currency: f.Currency, Decimals: f.Decimals, WeightUnit: f.WeightUnit, Countries: f.Countries, BaseCountry: f.BaseCountry,
		ShippingCountries: f.ShippingCountries, Markets: f.Markets, Options: st.options, Locations: f.Locations, Pickup: p}
}

// Get is the store's shipping. A change made elsewhere (the hourly FX sync advances the revision without
// applying it) may have left the runtime pending: it is applied first, so the snapshot is pending only when
// that failed.
func (s *Service) Get(ctx context.Context, store uuid.UUID) (Snapshot, error) {
	_, _ = s.deps.Runtime.Settle(ctx, store)
	st, err := s.state(ctx, store)
	if err != nil {
		return Snapshot{}, err
	}
	f, err := s.facts(ctx, store, st)
	if err != nil {
		return Snapshot{}, err
	}
	p, err := s.pickup(ctx, store, f)
	if err != nil {
		return Snapshot{}, err
	}
	return snapshot(f, st, p), nil
}

// Change applies one action under the store's runtime revision and audits
// the attempt, refused or not. The change is saved when Postgres has it: the
// runtime module then applies the new revision, and a failure there leaves the
// snapshot pending until the next read or change applies it.
func (s *Service) Change(ctx context.Context, actor audit.Actor, action string, in Mutation) (Snapshot, error) {
	out, err := s.change(ctx, actor.StoreID, action, in)
	request := map[string]any{"market_id": in.MarketID, "id": in.ID, "title": in.Title, "mode": in.Mode}
	s.deps.Record(ctx, actor, audit.Write{Action: "shipping." + strings.ReplaceAll(action, "-", "_"), ResourceType: "shipping", Request: request, After: map[string]any{"version": out.Version}}, err)
	return out, err
}

func (s *Service) change(ctx context.Context, store uuid.UUID, action string, raw Mutation) (Snapshot, error) {
	in, err := clean(action, raw)
	if err != nil {
		return Snapshot{}, err
	}
	st, err := s.state(ctx, store)
	if err != nil {
		return Snapshot{}, err
	}
	intent := intentOf(action, in)
	switch {
	case st.lastIntent == intent:
		// The store's last applied request, repeated: nothing is applied again.
		return s.Get(ctx, store)
	case strings.HasPrefix(st.lastIntent, in.Key+":"):
		return Snapshot{}, ErrIdempotency
	}
	// The compare-and-set in the transaction decides; this answers a stale
	// request before the store's facts are read.
	expected, err := strconv.ParseInt(in.Version, 10, 64)
	if err != nil || expected != st.revision {
		return Snapshot{}, ErrConflict
	}
	f, err := s.facts(ctx, store, st)
	if err != nil {
		return Snapshot{}, err
	}
	p, err := s.pickup(ctx, store, f)
	if err != nil {
		return Snapshot{}, err
	}
	write, err := plan(action, in, f, st)
	if err != nil {
		return Snapshot{}, err
	}
	// Everything plan checked was read at revision `expected`: the transaction
	// applies the change only if the store is still there.
	err = pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if _, err := q.AdvanceStoreRuntime(ctx, sqlc.AdvanceStoreRuntimeParams{ExpectedRevision: expected, LastIntent: intent}); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrConflict
			}
			return err
		}
		return write(ctx, q, store)
	})
	if err != nil {
		return Snapshot{}, err
	}
	_ = s.deps.Runtime.Deliver(ctx, store)
	if action == ActionSetPolicy {
		// The policy changed the markets' sources.
		return s.Get(ctx, store)
	}
	if st, err = s.state(ctx, store); err != nil {
		return Snapshot{}, err
	}
	return snapshot(f, st, p), nil
}

// intentOf identifies a request: its idempotency key, then a digest of its
// action and body. store_runtime.last_intent holds the last applied one.
func intentOf(action string, in Mutation) string {
	body := in
	body.Key = ""
	raw, _ := json.Marshal(body)
	sum := sha256.Sum256(append([]byte(action+"\n"), raw...))
	return in.Key + ":" + hex.EncodeToString(sum[:])
}

// write applies a checked change inside the transaction that moved the revision.
type write func(ctx context.Context, q *sqlc.Queries, store uuid.UUID) error

// affects fails a write that did not touch the rows plan saw: the revision
// did not move since, so this is a bug, not a conflict.
func affects(want int) func(int64, error) error {
	return func(got int64, err error) error {
		if err == nil && got != int64(want) {
			err = fmt.Errorf("shipping options changed without a revision: %d rows, expected %d", got, want)
		}
		return err
	}
}

// plan checks what a change refers to against the store's facts and stored
// options (both of the revision the change was made on) and returns the write.
func plan(action string, in Mutation, f facts, st state) (write, error) {
	market, ok := f.market(in.MarketID)
	if !ok {
		return nil, ErrMarketNotFound
	}
	own := st.market(market.ID)
	if action == ActionSetPolicy {
		if market.Primary {
			return nil, &RefusedError{Message: market.Name + " always has its own shipping."}
		}
		// A market starting to customize gets copies of its source's options
		// when it has none of its own; following keeps its own, dormant.
		source := []Option{}
		if in.Mode == "custom" && len(own) == 0 && market.SourceID != market.ID {
			source = st.market(market.SourceID)
		}
		if len(st.options)+len(source) > maxOptions {
			return nil, invalid("market_id", "A store can have up to %d shipping options; delete some before giving this market its own.", maxOptions)
		}
		// The copies and the policy are one transaction, ordered by the runtime
		// revision. The policy is written in the market's row of the markets
		// document without moving that document's version: the version is the
		// market form's, and a policy change must not make an open form stale.
		return func(ctx context.Context, q *sqlc.Queries, store uuid.UUID) error {
			if len(source) > 0 {
				if err := affects(len(source))(q.CopyShippingOptions(ctx, sqlc.CopyShippingOptionsParams{MarketID: market.ID, SourceID: market.SourceID})); err != nil {
					return err
				}
			}
			written, err := q.SetMarketShippingPolicy(ctx, sqlc.SetMarketShippingPolicyParams{MarketID: market.ID, Mode: in.Mode})
			if err == nil && written != 1 {
				// The facts named a market the document does not hold.
				err = ErrMarketNotFound
			}
			return err
		}, nil
	}
	if market.Shipping != "custom" {
		return nil, &RefusedError{Message: market.Name + " uses another market's shipping options. Give it its own shipping to change them here."}
	}
	stored := slices.IndexFunc(own, func(o Option) bool { return o.ID == in.ID })
	switch action {
	case ActionDeleteOption:
		if stored < 0 {
			return nil, ErrOptionNotFound
		}
		return func(ctx context.Context, q *sqlc.Queries, store uuid.UUID) error {
			return affects(1)(q.DeleteShippingOption(ctx, sqlc.DeleteShippingOptionParams{MarketID: market.ID, ID: in.ID}))
		}, nil
	case ActionReorderOptions:
		if len(in.IDs) != len(own) || slices.ContainsFunc(own, func(o Option) bool { return !slices.Contains(in.IDs, o.ID) }) {
			return nil, invalid("ids", "List every shipping option of the market once.")
		}
		return func(ctx context.Context, q *sqlc.Queries, store uuid.UUID) error {
			return affects(len(own))(q.ReorderShippingOptions(ctx, sqlc.ReorderShippingOptionsParams{MarketID: market.ID, Ids: in.IDs}))
		}, nil
	}
	// save-option
	if err := amounts(in, f.Decimals); err != nil {
		return nil, err
	}
	known := map[int64]bool{}
	if in.ID > 0 {
		if stored < 0 {
			return nil, ErrOptionNotFound
		}
		for _, r := range own[stored].Rates {
			for _, id := range r.Locations {
				known[id] = true
			}
		}
	} else if len(st.options) >= maxOptions {
		return nil, invalid("market_id", "A store can have up to %d shipping options.", maxOptions)
	}
	// A location named anew must be an active one; a kept reference to one that
	// stopped being active simply ships nothing. Collections are not checked: a
	// deleted collection matches no product.
	for i, r := range in.Rates {
		for j, id := range r.Locations {
			if !known[id] && !slices.ContainsFunc(f.Locations, func(l Location) bool { return l.ID == id && l.Active }) {
				return nil, invalid(fmt.Sprintf("rates[%d].locations[%d]", i, j), "Choose active ship-from locations.")
			}
		}
	}
	rates, err := json.Marshal(in.Rates)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, q *sqlc.Queries, store uuid.UUID) error {
		if in.ID > 0 {
			return affects(1)(q.UpdateShippingOption(ctx, sqlc.UpdateShippingOptionParams{MarketID: market.ID, ID: in.ID, Enabled: *in.Enabled, Title: in.Title, FreeOver: in.FreeOver, Rates: rates, Delivery: DeliveryAddress, Carriers: []string{}}))
		}
		_, err := q.CreateShippingOption(ctx, sqlc.CreateShippingOptionParams{MarketID: market.ID, Enabled: *in.Enabled, Title: in.Title, FreeOver: in.FreeOver, Rates: rates, Delivery: DeliveryAddress, Carriers: []string{}})
		return err
	}, nil
}
