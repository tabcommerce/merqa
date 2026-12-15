// Package discounts manages platform pricing rules for code and automatic discounts.
package discounts

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/modules/audit"
)

var (
	ErrWritesUnavailable = errors.New("Discount editing is currently unavailable.")
	ErrNotFound          = errors.New("discount not found")
	ErrCodeTaken         = errors.New("a discount with this code already exists")
	// ErrUsed: a discount that was ever redeemed is ended, not deleted (versioned.go).
	ErrUsed = errors.New("this discount has been used; end it instead of deleting it")
	// ErrLockUnavailable: the store's database refused the conditional-write lock; nothing was written.
	ErrLockUnavailable = errors.New("the store's database cannot serialize this discount write right now")
	// ErrCondition: a versioned write without its idempotency key or expected version.
	ErrCondition = errors.New("a versioned discount write needs its idempotency key or expected version")
)

type Deps struct {
	DB              *pgxpool.Pool
	MarketDiscounts bool

	Audit *audit.Log
}

type Service struct {
	deps Deps
}

var ErrMarketDiscounts = errors.New("market discounts require the Markets edition")

func (s *Service) authorize(ctx context.Context, store uuid.UUID, id int64, scope *[]string) error {
	if s.deps.MarketDiscounts {
		return nil
	}
	if scope != nil && len(*scope) > 0 {
		return ErrMarketDiscounts
	}
	if id != 0 {
		existing, err := s.Get(ctx, store, id)
		if err != nil {
			return err
		}
		if len(existing.MarketIDs) > 0 {
			return ErrMarketDiscounts
		}
	}
	return nil
}

// ErrCategoryRule refuses a stored rule that names a product category. Categories do not exist
// (catalog-collections.md): no rule may carry one, and one that does is not served or priced.
var ErrCategoryRule = errors.New("discount rule names a product category; categories no longer exist, use collections")

// categoryRule reports whether a stored configuration carries any category reference.
func categoryRule(config []byte) bool {
	var v struct {
		Included []json.RawMessage `json:"product_categories"`
		Excluded []json.RawMessage `json:"excluded_product_categories"`
		Rules    struct {
			Conditions *DiscountCondition `json:"conditions"`
		} `json:"rules"`
	}
	if json.Unmarshal(config, &v) != nil {
		return false
	}
	return len(v.Included)+len(v.Excluded) > 0 || categoryScope(v.Rules.Conditions)
}

func categoryScope(c *DiscountCondition) bool {
	if c == nil {
		return false
	}
	if c.Scope == "categories" {
		return true
	}
	if c.Children != nil {
		for i := range *c.Children {
			if categoryScope(&(*c.Children)[i]) {
				return true
			}
		}
	}
	return false
}

func conditions(r *DiscountRules) *DiscountCondition {
	if r == nil {
		return nil
	}
	return r.Conditions
}

func New(deps Deps) *Service {
	return &Service{deps: deps}
}

// DiscountCondition is evaluated by Woo, including on native checkout.
type DiscountCondition struct {
	Kind        string               `json:"kind" enum:"all,any,subtotal,quantity"`
	Children    *[]DiscountCondition `json:"children,omitempty" maxItems:"50"`
	Operator    string               `json:"operator,omitempty" enum:"gte,gt,lte,lt,eq"`
	Value       string               `json:"value,omitempty" pattern:"^\\d+(\\.\\d{1,4})?$"`
	Scope       string               `json:"scope,omitempty" enum:"all,products,collections,eligible"`
	ResourceIDs []int64              `json:"resource_ids,omitempty" maxItems:"200"`
}

// DiscountRules is replaced as a whole when present; omission preserves stored rules.
type DiscountRules struct {
	Conditions      *DiscountCondition `json:"conditions,omitempty"`
	Benefit         string             `json:"benefit" enum:"discount,free_shipping,free_gift,buy_x_get_y" default:"discount"`
	MinimumQuantity int                `json:"minimum_quantity" minimum:"0" maximum:"999"`
	GiftProductID   int64              `json:"gift_product_id" minimum:"0"`
	GiftQuantity    int                `json:"gift_quantity" minimum:"1" maximum:"100" default:"1"`
	Priority        int                `json:"priority" minimum:"0" maximum:"1000"`
	StartsAt        *string            `json:"starts_at,omitempty" pattern:"^(\\d{4}-\\d{2}-\\d{2}(T\\d{2}:\\d{2}(:\\d{2})?)?)?$" doc:"First active instant in store wall time. Write YYYY-MM-DDTHH:mm or a date (midnight), empty for immediate. Reads include seconds. A missing local minute is refused, a repeated one uses the earlier instant. Overrides starts_on."`
	StartsOn        string             `json:"starts_on" pattern:"^(\\d{4}-\\d{2}-\\d{2})?$" doc:"First active day in the store time zone; empty means now"`
	// Inside the rules so that an older Bridge refuses them instead of saving an unrestricted discount.
	CollectionIDs         []int64 `json:"collection_ids,omitempty" maxItems:"200" uniqueItems:"true" doc:"Only products in these collections are eligible; empty means no collection restriction"`
	ExcludedCollectionIDs []int64 `json:"excluded_collection_ids,omitempty" maxItems:"200" uniqueItems:"true" doc:"Products in these collections are never eligible"`
	// Promotion rules (contracts README "Discounts"). Absent means today's behaviour; the API never forwards a default,
	// so an unchanged discount still saves through an older Bridge, while a new rule is refused there.
	Tiers               *DiscountTiers    `json:"tiers,omitempty" doc:"Steps for benefit discount; absent means the single amount"`
	BuyXGetY            *DiscountBuyXGetY `json:"buy_x_get_y,omitempty" doc:"Required with, and only with, benefit buy_x_get_y"`
	CustomerEligibility string            `json:"customer_eligibility,omitempty" enum:"all,first_order" doc:"Absent means all"`
}

// DiscountTiers replaces the discount's single amount by steps measured on the eligible, non-gift lines before
// discounts. The reached step's amount is read as the discount_type says (percent, fixed_cart, fixed_product).
type DiscountTiers struct {
	Basis  string             `json:"basis" enum:"subtotal,quantity" doc:"Eligible subtotal (display tax basis, shop currency converted per market) or eligible units"`
	Repeat bool               `json:"repeat" required:"false" doc:"Every minimum, the amount again: one step and discount_type fixed_cart only"`
	Steps  []DiscountTierStep `json:"steps" minItems:"1" maxItems:"10" doc:"Strictly increasing minimums"`
}

type DiscountTierStep struct {
	Minimum string `json:"minimum" pattern:"^\\d+(\\.\\d{1,4})?$" doc:"Greater than 0; a whole number for basis quantity"`
	Amount  string `json:"amount" pattern:"^\\d+(\\.\\d{1,4})?$" doc:"Greater than 0; at most 100 for percent"`
}

// DiscountBuyXGetY: the discount's scope is what the customer buys; get names what they get at percent off. The
// customer adds the get products themselves; the cheapest get units are discounted.
type DiscountBuyXGetY struct {
	BuyQuantity      int     `json:"buy_quantity" minimum:"1" maximum:"100"`
	GetQuantity      int     `json:"get_quantity" minimum:"1" maximum:"100"`
	Get              string  `json:"get" enum:"same,products,collections"`
	GetProductIDs    []int64 `json:"get_product_ids" required:"false" maxItems:"200" uniqueItems:"true" doc:"With get products: 1-200 products (a variation's parent counts)"`
	GetCollectionIDs []int64 `json:"get_collection_ids" required:"false" maxItems:"200" uniqueItems:"true" doc:"With get collections: 1-200 existing collections"`
	Percent          int     `json:"percent" minimum:"1" maximum:"100" doc:"Off the get units: 100 is free, 50 is half price"`
	MaxUsesPerOrder  int     `json:"max_uses_per_order" required:"false" minimum:"0" maximum:"1000" doc:"0 means no limit"`
}

// RequiresAmount: a create needs an amount unless the benefit has no amount of its own (free shipping, a gift,
// buy X get Y) or tiers carry it.
func RequiresAmount(in DiscountInput) bool {
	return in.Rules == nil || (in.Rules.Benefit == "discount" && in.Rules.Tiers == nil)
}

type PriorPriceImpact struct {
	Qualifies        bool `json:"qualifies"`
	StoreWide        bool `json:"store_wide"`
	AffectedProducts *int `json:"affected_products" nullable:"true" minimum:"0" doc:"Distinct published products in currently eligible storefront offers; null when exact scope is unavailable."`
	LookbackDays     int  `json:"lookback_days"`
}

type Discount struct {
	PriorPriceImpact   *PriorPriceImpact `json:"prior_price_impact,omitempty" doc:"Effect of an automatic discount on prior-price sale claims."`
	Combinations       *[]string         `json:"combinations,omitempty"`
	MarketIDs          []string          `json:"market_ids"`
	Rules              DiscountRules     `json:"rules"`
	Method             string            `json:"method" enum:"code,automatic"`
	Title              string            `json:"title"`
	ID                 int64             `json:"id"`
	Code               string            `json:"code"`
	Status             string            `json:"status" enum:"publish,draft,pending,private,future,trash"`
	State              string            `json:"state,omitempty" enum:"draft,expired,used_up,scheduled,active" doc:"Rule state in the verified store timezone, evaluated before pagination."`
	DiscountType       string            `json:"discount_type" enum:"percent,fixed_cart,fixed_product"`
	Amount             string            `json:"amount"`
	Description        string            `json:"description"`
	ExpiresAt          string            `json:"expires_at,omitempty" doc:"Last active instant in store wall time. Write YYYY-MM-DDTHH:mm or a date (23:59:59), empty for no expiry. Reads include seconds. A missing local minute is refused, a repeated one uses the earlier instant. Overrides date_expires."`
	DateExpires        string            `json:"date_expires,omitempty" doc:"YYYY-MM-DD in the store's time zone"`
	UsageCount         int               `json:"usage_count"`
	UsageLimit         *int              `json:"usage_limit" nullable:"true"`
	UsageLimitPerUser  *int              `json:"usage_limit_per_user" nullable:"true"`
	IndividualUse      bool              `json:"individual_use"`
	FreeShipping       bool              `json:"free_shipping"`
	ExcludeSaleItems   bool              `json:"exclude_sale_items"`
	MinimumAmount      string            `json:"minimum_amount"`
	MaximumAmount      string            `json:"maximum_amount"`
	ProductIDs         []int64           `json:"product_ids"`
	ExcludedProductIDs []int64           `json:"excluded_product_ids"`
	EmailRestrictions  []string          `json:"email_restrictions"`
	DateModified       string            `json:"date_modified" doc:"date_modified_gmt, for display"`
	// Version identifies the native rule revision returned by the public API.
	Version string `json:"-"`
}

// DiscountInput is a create or a partial update: omitted fields are left as they are.
type DiscountInput struct {
	Combinations       *[]string      `json:"combinations,omitempty" maxItems:"3" uniqueItems:"true"`
	MarketIDs          *[]string      `json:"market_ids,omitempty" maxItems:"50" uniqueItems:"true" doc:"Eligible markets and their descendants; empty means all markets; omission preserves scope"`
	Rules              *DiscountRules `json:"rules,omitempty" doc:"Complete rule replacement; omit to preserve"`
	Method             *string        `json:"method,omitempty" enum:"code,automatic" doc:"Immutable after creation; defaults to code"`
	Title              *string        `json:"title,omitempty" maxLength:"100" doc:"Required for automatic discounts"`
	Code               *string        `json:"code,omitempty" minLength:"1" maxLength:"100"`
	Status             *string        `json:"status,omitempty" enum:"publish,draft"`
	DiscountType       *string        `json:"discount_type,omitempty" enum:"percent,fixed_cart,fixed_product"`
	Amount             *string        `json:"amount,omitempty" pattern:"^\\d+(\\.\\d{1,4})?$"`
	Description        *string        `json:"description,omitempty" maxLength:"1000"`
	ExpiresAt          *string        `json:"expires_at,omitempty" pattern:"^(\\d{4}-\\d{2}-\\d{2}(T\\d{2}:\\d{2}(:\\d{2})?)?)?$" doc:"Last active instant in store wall time. Write YYYY-MM-DDTHH:mm or a date (23:59:59), empty for no expiry. Reads include seconds. A missing local minute is refused, a repeated one uses the earlier instant. Overrides date_expires."`
	DateExpires        *string        `json:"date_expires,omitempty" pattern:"^(\\d{4}-\\d{2}-\\d{2})?$" doc:"Empty removes the expiry"`
	UsageLimit         *int           `json:"usage_limit,omitempty" minimum:"0" doc:"0 removes the limit"`
	UsageLimitPerUser  *int           `json:"usage_limit_per_user,omitempty" minimum:"0" doc:"0 removes the limit"`
	IndividualUse      *bool          `json:"individual_use,omitempty"`
	FreeShipping       *bool          `json:"free_shipping,omitempty"`
	ExcludeSaleItems   *bool          `json:"exclude_sale_items,omitempty"`
	MinimumAmount      *string        `json:"minimum_amount,omitempty" pattern:"^(\\d+(\\.\\d{1,4})?)?$"`
	MaximumAmount      *string        `json:"maximum_amount,omitempty" pattern:"^(\\d+(\\.\\d{1,4})?)?$"`
	ProductIDs         *[]int64       `json:"product_ids,omitempty" maxItems:"200"`
	ExcludedProductIDs *[]int64       `json:"excluded_product_ids,omitempty" maxItems:"200"`
	EmailRestrictions  *[]string      `json:"email_restrictions,omitempty" maxItems:"100"`
}

// ListQuery narrows the coupon list. State is one of active, scheduled, expired (ended: past the end
// or used up) or draft; empty lists every discount.
type ListQuery struct {
	Search, State string
	Page, PerPage int
}

func (s *Service) List(ctx context.Context, storeID uuid.UUID, q ListQuery) ([]Discount, adminerr.Result, error) {
	return s.listRules(ctx, storeID, q)
}

func (s *Service) Create(ctx context.Context, actor audit.Actor, in DiscountInput) (Discount, error) {
	return Discount{}, ErrWritesUnavailable
}

func (s *Service) Update(ctx context.Context, actor audit.Actor, id int64, in DiscountInput) (Discount, error) {
	return Discount{}, ErrWritesUnavailable
}

func (s *Service) Delete(ctx context.Context, actor audit.Actor, id int64) error {
	return ErrWritesUnavailable
}

// ScheduleError identifies the precise control even when a legacy day supplied the boundary.
type ScheduleError struct{ Field, Message string }

func (e *ScheduleError) Error() string { return e.Message }
