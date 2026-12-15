// Package stores owns the stores an account works in: creating one (with its platform domain and starter
// theme), renaming it, and what the store says about itself — its shop facts, storefront password,
// inventory switch, payment readiness, configuration export and exit. Everything is read from and written
// to the store's own rows in PostgreSQL.
package stores

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/text/currency"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/sealedbox"
)

var (
	ErrStoreLimit = errors.New("this instance already has a store owner")
	ErrNotFound   = errors.New("store not found")
)

// RoleOwner is the only core membership role.
const RoleOwner = "owner"

type MemberStores func(context.Context, uuid.UUID) ([]Summary, error)

// ConnectionGuard checks edition-owned routing under the same store transaction.
type ConnectionGuard func(context.Context, pgx.Tx, uuid.UUID) error

type Deps struct {
	ExitGuard            ExitGuard
	ExitOriginGuard      ConnectionGuard // refuses an exit under the store lock while edition routing needs the store
	PasswordSubscription func(context.Context, uuid.UUID) (bool, error)

	PrepareThemeExport   func(context.Context, uuid.UUID) (ThemeArchive, error)
	IncludeServicePauses bool
	MemberStores         MemberStores
	DB                   *pgxpool.Pool
	// AdminKey opens the store's sealed notification settings, for the order email check.
	AdminKey *sealedbox.PrivateKey
	// InstallTheme gives a new store its first, live theme.
	InstallTheme func(ctx context.Context, storeID uuid.UUID) error
	// Origin builds platform hosts and storefront URLs.
	Origin Origin
}

type Service struct {
	deps Deps
}

func New(deps Deps) *Service { return &Service{deps: deps} }

// Summary is one entry of an account's store list.
type Summary struct {
	SetupCompleted bool
	ID             uuid.UUID
	Name           string
	Role           string
	StorefrontURL  string
	CreatedAt      time.Time
}

type Domain struct {
	Host string
	Kind string
	URL  string
	// Primary is the domain shoppers and generated links use; the others redirect to it unless
	// ServesMarket (custom-domains.md "Primary domain").
	Primary      bool
	ServesMarket bool
}

type Store struct {
	OrderEmail LaunchCheck
	ID         uuid.UUID
	Name       string
	CreatedAt  time.Time
	Domains    []Domain
}

// SupportSummary identifies this instance without looking up any membership.
func (s *Service) SupportSummary(ctx context.Context) (Summary, error) {
	row, err := sqlc.New(s.deps.DB).GetStore(ctx)
	return Summary{ID: row.ID, Name: row.Name, CreatedAt: row.CreatedAt, Role: "support"}, err
}

func (s *Service) List(ctx context.Context, userID uuid.UUID) ([]Summary, error) {
	rows, err := sqlc.New(s.deps.DB).ListUserStores(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]Summary, 0, len(rows))
	for _, r := range rows {
		out = append(out, Summary{SetupCompleted: r.SetupCompleted, ID: r.ID, Name: r.Name, Role: r.Role, StorefrontURL: s.deps.Origin.StorefrontURL(r.PrimaryHost, r.PrimaryPlatform), CreatedAt: r.CreatedAt})
	}
	if s.deps.MemberStores != nil {
		extra, err := s.deps.MemberStores(ctx, userID)
		if err != nil {
			return nil, err
		}
		out = append(out, extra...)
	}
	return out, nil
}

// Create makes a store owned by userID, on a free platform host, with the starter theme. The store needs
// nothing else to work: its commerce data lives in its own rows.
func (s *Service) Create(ctx context.Context, userID uuid.UUID, name string) (Store, error) {
	name = strings.TrimSpace(name)
	candidates, err := s.deps.Origin.candidateHosts(name)
	if err != nil {
		return Store{}, err
	}

	var storeID uuid.UUID
	var claimedHost, previousName string
	err = s.inTx(ctx, func(q *sqlc.Queries) error {
		if err := q.LockStoreCreation(ctx); err != nil {
			return err
		}
		count, err := q.CountOwners(ctx)
		if err != nil {
			return err
		}
		if count > 0 {
			return ErrStoreLimit
		}
		if err := q.LockSetup(ctx); err != nil {
			return err
		}
		settings, err := q.ReadSetup(ctx)
		if err != nil {
			return err
		}
		if settings.ThemeVersion != "" && !validSetupField("theme_version", settings.ThemeVersion) {
			return fmt.Errorf("%w: theme_version", ErrSetupInput)
		}
		previousName = settings.Name
		_, err = q.RenameStore(ctx, name)
		if err != nil {
			return err
		}
		storeID, err = q.InstanceID(ctx)
		if err != nil {
			return err
		}
		if err := q.CreateMembership(ctx, sqlc.CreateMembershipParams{UserID: userID, Role: RoleOwner}); err != nil {
			return err
		}
		if settings.PrimaryDomain != "" {
			return nil
		}
		taken, err := q.TakenHosts(ctx, candidates)
		if err != nil {
			return err
		}
		if firstFree(candidates, taken) == "" {
			return errors.New("no free platform host; try another store name")
		}
		// A store created with the same name at the same moment may take a free host first.
		free := slices.DeleteFunc(slices.Clone(candidates), func(host string) bool { return slices.Contains(taken, host) })
		claimed, attempts := false, 0
		for !claimed && attempts < 3 {
			attempts++
			host, err := q.ClaimPlatformDomain(ctx, free)
			if err == nil {
				claimedHost = host
				claimed = true
			} else if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
		}
		if !claimed {
			return errors.New("no free platform host; try another store name")
		}
		return nil
	})
	if err != nil {
		return Store{}, err
	}
	// The theme lives in its own transaction; undo the store rather than
	// leave one the merchant cannot render.
	if err := s.deps.InstallTheme(ctx, storeID); err != nil {
		cleanupCtx := context.WithoutCancel(ctx)
		cleanupErr := s.inTx(cleanupCtx, func(q *sqlc.Queries) error {
			if _, err := q.RestoreSetupName(cleanupCtx, sqlc.RestoreSetupNameParams{PreviousName: previousName, ClaimedName: name}); err != nil {
				return err
			}
			if claimedHost != "" {
				if err := q.ReleaseSetupDomain(cleanupCtx, claimedHost); err != nil {
					return err
				}
			}
			return q.ReleaseSetupOwner(cleanupCtx, userID)
		})
		if cleanupErr != nil {
			return Store{}, errors.Join(err, cleanupErr)
		}
		return Store{}, fmt.Errorf("install starter theme: %w", err)
	}
	return s.Get(ctx, storeID)
}

// LiveStorefrontURL is the storefront base URL shoppers reach (its primary
// domain, as the launch uses), or "" while the store is paused.
func (s *Service) LiveStorefrontURL(ctx context.Context, storeID uuid.UUID) (string, error) {
	q := sqlc.New(s.deps.DB)
	row, err := q.GetStore(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil || row.EdgePaused {
		return "", err
	}
	domains, err := q.ListDomains(ctx)
	if err != nil {
		return "", err
	}
	for _, d := range domains {
		if d.IsPrimary {
			return s.deps.Origin.StorefrontURL(d.Host, d.Kind == "platform"), nil
		}
	}
	return "", nil
}

func (s *Service) Get(ctx context.Context, storeID uuid.UUID) (Store, error) {
	q := sqlc.New(s.deps.DB)
	row, err := q.GetStore(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return Store{}, ErrNotFound
	}
	if err != nil {
		return Store{}, err
	}
	domains, err := q.ListDomains(ctx)
	if err != nil {
		return Store{}, err
	}
	store := Store{ID: row.ID, Name: row.Name, CreatedAt: row.CreatedAt, Domains: make([]Domain, 0, len(domains))}
	for _, d := range domains {
		u := "https://" + d.Host
		if d.Kind == "platform" {
			u = s.deps.Origin.URL(d.Host)
		}
		store.Domains = append(store.Domains, Domain{Host: d.Host, Kind: d.Kind, URL: u, Primary: d.IsPrimary, ServesMarket: d.ServesMarket})
	}
	store.OrderEmail = OrderEmailCheck(ctx, q, s.deps.AdminKey, row.ID)
	return store, nil
}

func (s *Service) Rename(ctx context.Context, storeID uuid.UUID, name string) (Store, error) {
	if _, err := sqlc.New(s.deps.DB).RenameStore(ctx, strings.TrimSpace(name)); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Store{}, ErrNotFound
		}
		return Store{}, err
	}
	return s.Get(ctx, storeID)
}

// InventoryPolicy is the merchant's restriction on inventory writes.
type InventoryPolicy struct {
	ReadOnly bool
}

// Shop is the store's commerce settings as its settings rows hold them now.
type Shop struct {
	Inventory      InventoryPolicy
	Name           string
	Currency       string
	CurrencySymbol string
	PriceDecimals  int
	WeightUnit     string
	DimensionUnit  string
	// Timezone is the store's IANA zone or UTC offset.
	Timezone string
}

func (s *Service) Shop(ctx context.Context, storeID uuid.UUID) (Shop, error) {
	q := sqlc.New(s.deps.DB)
	facts, err := q.NativeShopFacts(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return Shop{}, ErrNotFound
	}
	if err != nil {
		return Shop{}, err
	}
	rest, err := q.StoreShopSettings(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return Shop{}, ErrNotFound
	}
	if err != nil {
		return Shop{}, err
	}
	return Shop{
		Inventory: InventoryPolicy{ReadOnly: rest.InventoryLocked},
		Name:      facts.Name, Currency: facts.Currency, CurrencySymbol: currencySymbol(facts.Currency), PriceDecimals: int(facts.PriceDecimals),
		WeightUnit: facts.WeightUnit, DimensionUnit: rest.DimensionUnit, Timezone: facts.Timezone,
	}, nil
}

// currencySymbol is the sign prices are written with ($, €, ¥), or the ISO code where there is none.
func currencySymbol(code string) string {
	unit, err := currency.ParseISO(code)
	if err != nil {
		return code
	}
	return fmt.Sprint(currency.NarrowSymbol(unit))
}

// UpdateInventorySettings saves whether the merchant prevents inventory updates; stock writes are refused
// while it is on.
func (s *Service) UpdateInventorySettings(ctx context.Context, storeID uuid.UUID, readOnly bool) (InventoryPolicy, error) {
	locked, err := sqlc.New(s.deps.DB).SaveStoreInventoryLock(ctx, readOnly)
	if err != nil {
		return InventoryPolicy{}, err
	}
	return InventoryPolicy{ReadOnly: locked}, nil
}

// PublicShop is what the store tells an integration about itself (public-admin-api.md "Shop and
// capabilities"): nothing that identifies the store's administration or its owner.
type PublicShop struct {
	Name string
	// Email is the store's sender email; empty, because the settings that hold it are sealed for the
	// notifications module.
	Email         string
	Currency      string
	PriceDecimals int
	// Timezone is the store's IANA zone or UTC offset.
	Timezone string
	// WeightUnit is the store's weight unit (kg, g, lbs, oz).
	WeightUnit string
	// Country is the store address country; empty until the merchant saves one.
	Country string
	// ShipFromCountry is where parcels ship from (the first online-fulfilling location's country); empty without one.
	ShipFromCountry string
	// DiscountVersions: discount writes are versioned.
	DiscountVersions bool
}

// shopCountry keeps a country only when it is an ISO 3166-1 alpha-2 code.
func shopCountry(c string) string {
	if len(c) != 2 || c[0] < 'A' || c[0] > 'Z' || c[1] < 'A' || c[1] > 'Z' {
		return ""
	}
	return c
}

// PublicShop reads the store's public facts from its settings and stock locations.
func (s *Service) PublicShop(ctx context.Context, storeID uuid.UUID) (PublicShop, error) {
	q := sqlc.New(s.deps.DB)
	facts, err := q.NativeShopFacts(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return PublicShop{}, ErrNotFound
	}
	if err != nil {
		return PublicShop{}, err
	}
	shipFrom, err := q.DiscountShopShipFrom(ctx)
	if err != nil {
		return PublicShop{}, err
	}
	return PublicShop{Name: facts.Name, Currency: facts.Currency, PriceDecimals: int(facts.PriceDecimals), Timezone: facts.Timezone, WeightUnit: facts.WeightUnit,
		Country: shopCountry(facts.BaseCountry), ShipFromCountry: shopCountry(shipFrom)}, nil
}

func (s *Service) inTx(ctx context.Context, fn func(q *sqlc.Queries) error) error {
	return s.inTxConnection(ctx, func(tx pgx.Tx) error { return fn(sqlc.New(tx)) })
}

func (s *Service) inTxConnection(ctx context.Context, fn func(pgx.Tx) error) error {
	tx, err := s.deps.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
