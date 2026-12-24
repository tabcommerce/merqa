// Package publicapi registers an explicit commerce allowlist under independent bearer identity.
package publicapi

import (
	"context"
	"crypto/rand"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/wooerr"
	"tabcommerce.io/api/internal/modules/analytics"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/content"
	"tabcommerce.io/api/internal/modules/customdata"
	"tabcommerce.io/api/internal/modules/customers"
	"tabcommerce.io/api/internal/modules/discounts"
	"tabcommerce.io/api/internal/modules/forms"
	"tabcommerce.io/api/internal/modules/integrations"
	"tabcommerce.io/api/internal/modules/orders"
	"tabcommerce.io/api/internal/modules/products"
	"tabcommerce.io/api/internal/modules/purchases"
	"tabcommerce.io/api/internal/modules/recovery"
	"tabcommerce.io/api/internal/modules/reviews"
	"tabcommerce.io/api/internal/modules/stores"
	"tabcommerce.io/api/internal/modules/subscriptions"
	"tabcommerce.io/domain/support"
	"tabcommerce.io/domain/supportwake"
	platformhttp "tabcommerce.io/platform/http"
)

// ShopReader reads the store's public facts from its Bridge (stores.Service.PublicShop).
type ShopReader func(ctx context.Context, store uuid.UUID) (stores.PublicShop, error)

type Handler struct {
	support   *support.Service
	wake      *supportwake.Service
	analytics *analytics.Service
	forms     *forms.Service
	fields    *customdata.Service
	cursorKey [32]byte
	tokens    *integrations.Service
	products  *products.Service
	content   *content.Service
	discounts *discounts.Service
	shop      ShopReader
	scopes    map[string]string
	// markets reads the store's markets (an edition with Markets wires it); nil answers markets_unavailable.
	markets MarketsReader
	// orders and recoveries back the orders, shipments and recoveries scopes; reviews the review scopes
	// an app installation holds.
	orders     *orders.Service
	recoveries *recovery.Service
	reviews    *reviews.Service
	// Physical purchases and newsletter consent have independent scopes.
	purchases     *purchases.Service
	subscriptions *subscriptions.Service
	// customers backs the customers.read scope (a customer's summary).
	customers *customers.Service
	// feature checks the store's plan (cloud, billing.md "Plan features"); nil allows.
	feature func(context.Context, uuid.UUID, string) error
}

// MarketsReader reads the store's markets for GET /markets.
type MarketsReader func(ctx context.Context, store uuid.UUID) ([]Market, error)

// WithMarkets wires the edition's markets reader.
func (h *Handler) WithMarkets(read MarketsReader) *Handler {
	h.markets = read
	return h
}

// WithFeatureCheck refuses requests whose store's plan lacks the public API (api_access).
func (h *Handler) WithFeatureCheck(check func(context.Context, uuid.UUID, string) error) *Handler {
	h.feature = check
	return h
}

func NewHandler(t *integrations.Service, p *products.Service, c *content.Service, d *discounts.Service, shop ShopReader) *Handler {
	var key [32]byte
	rand.Read(key[:])
	return &Handler{cursorKey: key, tokens: t, products: p, content: c, discounts: d, shop: shop, scopes: map[string]string{}}
}

type admissionKey struct{}

func admission(ctx context.Context) integrations.Admission {
	a, _ := ctx.Value(admissionKey{}).(integrations.Admission)
	return a
}
func actor(ctx context.Context) audit.Actor {
	a := admission(ctx)
	return audit.Actor{StoreID: a.StoreID, UserID: a.UserID, IntegrationID: a.ID}
}
func (h *Handler) operation(id, method, path, scope, summary string) huma.Operation {
	h.scopes[id] = scope
	return huma.Operation{OperationID: id, Method: method, Path: "/api/public/v1" + path, Summary: summary, Tags: []string{"integrations"}, Security: []map[string][]string{{"integrationToken": {}}}, Errors: []int{401, 402, 403, 404, 409, 422, 429, 503, 504}, MaxBodyBytes: 1 << 20}
}
func (h *Handler) Register(api huma.API) {
	// The owner order status and timeline commands only have an MCP transport.
	h.scopes["mcpWriteOrder"] = "orders.write"
	api.UseMiddleware(func(c huma.Context, next func(huma.Context)) {
		c.SetHeader("Cache-Control", "private, no-store")
		request := uuid.New()
		c.SetHeader("X-Request-ID", request.String())
		if c.Header("X-Merqa-Store") != "" || c.Query("store_id") != "" {
			writeError(api, c, platformhttp.NewHumaError(422, "store_from_credential", "store is fixed by the credential"))
			return
		}
		scope, known := h.scopes[c.Operation().OperationID]
		if !known {
			writeError(api, c, platformhttp.NewHumaError(403, "operation_not_open", "operation is not available to integrations"))
			return
		}
		auth := c.Header("Authorization")
		if !strings.HasPrefix(auth, "Bearer ") || strings.ContainsAny(strings.TrimPrefix(auth, "Bearer "), " \t\r\n") {
			writeError(api, c, mapError(integrations.ErrUnauthorized))
			return
		}
		ctx, cancel := context.WithTimeout(c.Context(), integrations.RequestTimeout)
		defer cancel()
		a, e := h.tokens.Begin(ctx, strings.TrimPrefix(auth, "Bearer "), scope, c.Operation().OperationID, request)
		if e != nil {
			var rate *integrations.RateError
			if errors.As(e, &rate) {
				c.SetHeader("Retry-After", strconv.Itoa(rate.RetryAfter))
			}
			writeError(api, c, mapError(e))
			return
		}
		defer func() { h.tokens.Finish(ctx, a, c.Status()) }()
		if h.feature != nil {
			if e := h.feature(ctx, a.StoreID, "api_access"); e != nil {
				if !platformhttp.WriteEnvelope(c, e) {
					writeError(api, c, e)
				}
				return
			}
		}
		next(huma.WithContext(c, context.WithValue(ctx, admissionKey{}, a)))
	})
	h.registerAppWebhooks(api)
	h.registerAppFields(api)
	huma.Register(api, h.operation("integrationIdentity", "GET", "/identity", "", "Read this credential's store and scopes"), h.identity)
	huma.Register(api, h.operation("integrationShop", "GET", "/shop", "", "Read the store's name, currency, time zone and API capabilities"), h.shopFacts)
	huma.Register(api, h.operation("integrationListProducts", "GET", "/products", "products.read", "List products, or look up to 100 by ID"), h.listProducts)
	op := h.operation("integrationCreateProduct", "POST", "/products", "products.write", "Create a product; do not retry ambiguous outcomes automatically")
	op.DefaultStatus = 201
	huma.Register(api, op, h.createProduct)
	huma.Register(api, h.operation("integrationGetProduct", "GET", "/products/{product_id}", "products.read", "Read a product"), h.getProduct)
	huma.Register(api, h.operation("integrationUpdateProduct", "PATCH", "/products/{product_id}", "products.write", "Partial update; later write wins, stock quantity is not editable"), h.updateProduct)
	huma.Register(api, h.operation("integrationListVariations", "GET", "/products/{product_id}/variations", "products.read", "Read product variations"), h.variations)
	huma.Register(api, h.operation("integrationUpdateVariations", "PATCH", "/products/{product_id}/variations", "products.write", "Update up to 100 variations; partial failures are explicit"), h.updateVariations)
	huma.Register(api, h.operation("integrationListInventory", "GET", "/inventory", "inventory.read", "List live inventory owners"), h.inventory)
	huma.Register(api, h.operation("integrationSetInventory", "POST", "/inventory/{product_id}", "inventory.write", "Compare and set native stock quantity; ambiguous results require reconciliation"), h.setInventory)
	huma.Register(api, h.operation("integrationListCollections", "GET", "/collections", "collections.read", "List native collections"), h.collections)
	huma.Register(api, h.operation("integrationGetCollection", "GET", "/collections/{collection_id}", "collections.read", "Read a collection with version"), h.collection)
	op = h.operation("integrationCreateCollection", "POST", "/collections", "collections.write", "Create a collection with a native idempotency key")
	op.DefaultStatus = 201
	huma.Register(api, op, h.createCollection)
	huma.Register(api, h.operation("integrationUpdateCollection", "PATCH", "/collections/{collection_id}", "collections.write", "Update a collection only at the expected version"), h.updateCollection)
	huma.Register(api, h.operation("integrationProductCollections", "GET", "/products/{product_id}/collections", "collections.read", "Read product memberships"), h.memberships)
	huma.Register(api, h.operation("integrationSetProductCollection", "PUT", "/products/{product_id}/collections/{collection_id}", "collections.write", "Compare and set manual collection membership"), h.setMembership)
	h.registerDiscounts(api)
	huma.Register(api, h.operation("integrationListMarkets", "GET", "/markets", "markets.read", "List the store's markets"), h.listMarkets)
	h.registerOrders(api)
	h.registerRecoveries(api)
	h.registerSubscriptions(api)
	h.registerCustomers(api)
	h.registerReviews(api)
	h.registerSupport(api)
}
func writeError(api huma.API, c huma.Context, e error) {
	status := 503
	var se huma.StatusError
	if errors.As(e, &se) {
		status = se.GetStatus()
	}
	// Preserve the single invalid_credential response for both bearer kinds.
	if status == 401 && platformhttp.WriteEnvelope(c, e) {
		return
	}
	_ = huma.WriteErr(api, c, status, e.Error(), e)
}
func mapError(e error) error {
	if e == nil {
		return nil
	}
	switch {
	case errors.Is(e, integrations.ErrUnauthorized):
		return platformhttp.NewHumaError(401, "invalid_credential", e.Error())
	case errors.Is(e, integrations.ErrScope):
		return platformhttp.NewHumaError(403, "insufficient_scope", e.Error())
	case errors.Is(e, integrations.ErrRate):
		return platformhttp.NewHumaError(429, "integration_limit", e.Error())
	case errors.Is(e, products.ErrNotFound):
		return platformhttp.NewHumaError(404, "product_not_found", e.Error())
	case errors.Is(e, products.ErrStockOnUpdate):
		return platformhttp.NewHumaError(422, "stock_quantity_not_editable", e.Error())
	case errors.Is(e, products.ErrNotEditable), errors.Is(e, products.ErrTypeChange):
		return platformhttp.NewHumaError(422, "product_not_editable", e.Error())
	case errors.Is(e, discounts.ErrWritesUnavailable):
		return platformhttp.NewHumaError(503, "discount_writes_unavailable", discounts.ErrWritesUnavailable.Error())
	case errors.Is(e, discounts.ErrNotFound):
		return platformhttp.NewHumaError(404, "discount_not_found", e.Error())
	case errors.Is(e, discounts.ErrCodeTaken):
		return platformhttp.NewHumaError(409, "discount_exists", e.Error())
	case errors.Is(e, discounts.ErrUsed):
		return platformhttp.NewHumaError(409, "discount_in_use", e.Error())
	case errors.Is(e, discounts.ErrMarketDiscounts):
		return platformhttp.NewHumaError(403, "market_discounts_unavailable", e.Error())
	case errors.Is(e, discounts.ErrLockUnavailable):
		return platformhttp.NewHumaError(503, "discount_lock_unavailable", e.Error())
	case errors.Is(e, discounts.ErrCondition):
		return platformhttp.NewHumaError(422, "condition_required", e.Error())
	case errors.Is(e, discounts.ErrCategoryRule):
		return platformhttp.NewHumaError(422, "category_rule_refused", e.Error())
	}
	var problem *discounts.ScheduleError
	if errors.As(e, &problem) {
		return platformhttp.NewHumaError(422, "woo_rejected", problem.Message,
			platformhttp.ErrorDetail{Field: "body.discount." + problem.Field, Message: problem.Message})
	}
	var partial *products.PartialError
	if errors.As(e, &partial) {
		return platformhttp.NewHumaError(422, "variants_partly_saved", partial.Error())
	}
	return wooerr.Map(e)
}
func stockScope(ctx context.Context, needed bool) error {
	if needed && !slices.Contains(admission(ctx).Scopes, "inventory.write") {
		return mapError(integrations.ErrScope)
	}
	return nil
}

type Identity struct {
	InstallationID *uuid.UUID `json:"installation_id" nullable:"true"`
	ClientID       *string    `json:"client_id" nullable:"true"`
	ID             uuid.UUID  `json:"id"`
	StoreID        uuid.UUID  `json:"store_id"`
	Scopes         []string   `json:"scopes"`
	ExpiresAt      string     `json:"expires_at" format:"date-time"`
}

// Market is one of the store's markets, as far as an app needs it to label and scope its own settings.
type Market struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Currency  string   `json:"currency" doc:"ISO 4217"`
	Languages []string `json:"languages" doc:"WordPress locales, the market's default first"`
	Primary   bool     `json:"primary"`
}
type marketsOutput struct {
	Body platformhttp.Envelope[[]Market]
}

func (h *Handler) listMarkets(ctx context.Context, _ *struct{}) (*marketsOutput, error) {
	if h.markets == nil {
		return nil, platformhttp.NewHumaError(404, "markets_unavailable", "this edition has no markets")
	}
	rows, e := h.markets(ctx, admission(ctx).StoreID)
	if e != nil {
		return nil, mapError(e)
	}
	if rows == nil {
		rows = []Market{}
	}
	return &marketsOutput{Body: platformhttp.Data(rows)}, nil
}

type identityOutput struct {
	Body platformhttp.Envelope[Identity]
}

func (h *Handler) identity(ctx context.Context, _ *struct{}) (*identityOutput, error) {
	a := admission(ctx)
	out := Identity{InstallationID: a.InstallationID, ClientID: a.ClientID, ID: a.ID, StoreID: a.StoreID, Scopes: a.Scopes, ExpiresAt: a.ExpiresAt.Format("2006-01-02T15:04:05Z07:00")}
	return &identityOutput{Body: platformhttp.Data(out)}, nil
}

// Route-owned models intentionally enumerate exposed operations, while reusing
// existing normalized value objects rather than raw Woo fields.
type Product products.Product
type ProductInput products.ProductInput

// File assignment is confined to individual Admin product writes.
func (ProductInput) TransformSchema(_ huma.Registry, s *huma.Schema) *huma.Schema {
	delete(s.Properties, "digital")
	return s
}

type ProductSummary products.ProductSummary
type Variation products.Variation
type VariationInput products.VariationInput
type productPath struct {
	ID int64 `path:"product_id" minimum:"1"`
}
type listProductsInput struct {
	Page      int    `query:"page" minimum:"1" maximum:"100000" default:"1"`
	PerPage   int    `query:"per_page" minimum:"1" maximum:"100" default:"25"`
	Q         string `query:"q" maxLength:"200"`
	Lifecycle string `query:"lifecycle" enum:"active,draft,archived"`
	IDs       string `query:"ids" maxLength:"2000" pattern:"^[1-9][0-9]*(,[1-9][0-9]*)*$" doc:"1–100 product IDs, comma separated; duplicates are ignored and unknown IDs are simply absent. The selection is returned on one page; q and lifecycle still narrow it."`
}

// productIDs parses ids= into distinct IDs in the order given; nil when the parameter is absent.
func productIDs(raw string) (*[]int64, error) {
	if raw == "" {
		return nil, nil
	}
	ids := []int64{}
	for _, part := range strings.Split(raw, ",") {
		id, e := strconv.ParseInt(part, 10, 64)
		if e != nil || id < 1 {
			return nil, platformhttp.NewHumaError(422, "invalid_ids", "ids must be positive product IDs separated by commas")
		}
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	if len(ids) > 100 {
		return nil, platformhttp.NewHumaError(422, "too_many_ids", "look up at most 100 products at once")
	}
	return &ids, nil
}

type listProductsOutput struct {
	Body platformhttp.Envelope[platformhttp.Connection[ProductSummary]]
}
type productOutput struct {
	Body platformhttp.Envelope[Product]
}
type createProductInput struct{ Body ProductInput }
type updateProductInput struct {
	ID   int64 `path:"product_id" minimum:"1"`
	Body struct {
		Product ProductInput `json:"product"`
	}
}

func (h *Handler) listProducts(ctx context.Context, in *listProductsInput) (*listProductsOutput, error) {
	ids, e := productIDs(in.IDs)
	if e != nil {
		return nil, e
	}
	if ids != nil {
		// A lookup answers for the whole selection at once.
		in.Page, in.PerPage = 1, 100
	}
	rows, res, e := h.products.List(ctx, admission(ctx).StoreID, products.ListQuery{Page: in.Page, PerPage: in.PerPage, Search: in.Q, Lifecycle: in.Lifecycle, IncludeIDs: ids})
	if e != nil {
		return nil, mapError(e)
	}
	out := make([]ProductSummary, 0, len(rows))
	for _, r := range rows {
		out = append(out, ProductSummary(r))
	}
	return &listProductsOutput{Body: platformhttp.List(out, wooerr.PageInfo(in.Page, res))}, nil
}
func (h *Handler) getProduct(ctx context.Context, in *productPath) (*productOutput, error) {
	r, e := h.products.Get(ctx, admission(ctx).StoreID, in.ID)
	if e != nil {
		return nil, mapError(e)
	}
	return &productOutput{Body: platformhttp.Data(Product(r))}, nil
}
func inventoryFields(p ProductInput) bool {
	return p.ManageStock != nil || p.StockQuantity != nil || p.StockStatus != nil || p.Backorders != nil
}
func (h *Handler) createProduct(ctx context.Context, in *createProductInput) (*productOutput, error) {
	if in.Body.Digital != nil {
		return nil, platformhttp.NewHumaError(403, "permission_required", "Use the product editor for private files.")
	}
	if in.Body.Name == nil {
		return nil, platformhttp.NewHumaError(422, "name_required", "product name is required")
	}
	if e := stockScope(ctx, inventoryFields(in.Body)); e != nil {
		return nil, e
	}
	r, e := h.products.Create(ctx, actor(ctx), products.ProductInput(in.Body))
	if e != nil {
		return nil, mapError(e)
	}
	return &productOutput{Body: platformhttp.Data(Product(r))}, nil
}
func (h *Handler) updateProduct(ctx context.Context, in *updateProductInput) (*productOutput, error) {
	if in.Body.Product.Digital != nil {
		return nil, platformhttp.NewHumaError(403, "permission_required", "Use the product editor for private files.")
	}
	if e := stockScope(ctx, inventoryFields(in.Body.Product)); e != nil {
		return nil, e
	}
	r, e := h.products.Update(ctx, actor(ctx), in.ID, products.ProductInput(in.Body.Product))
	if e != nil {
		return nil, mapError(e)
	}
	return &productOutput{Body: platformhttp.Data(Product(r))}, nil
}

type variationsOutput struct {
	Body platformhttp.Envelope[[]Variation]
}
type updateVariationsInput struct {
	ID   int64 `path:"product_id" minimum:"1"`
	Body struct {
		Variations []VariationInput `json:"variations" minItems:"1" maxItems:"100"`
	}
}

func variationOutput(rows []products.Variation, e error) (*variationsOutput, error) {
	if e != nil {
		return nil, mapError(e)
	}
	out := make([]Variation, 0, len(rows))
	for _, r := range rows {
		out = append(out, Variation(r))
	}
	return &variationsOutput{Body: platformhttp.Data(out)}, nil
}
func (h *Handler) variations(ctx context.Context, in *productPath) (*variationsOutput, error) {
	return variationOutput(h.products.Variations(ctx, admission(ctx).StoreID, in.ID))
}
func (h *Handler) updateVariations(ctx context.Context, in *updateVariationsInput) (*variationsOutput, error) {
	rows := make([]products.VariationInput, 0, len(in.Body.Variations))
	for _, v := range in.Body.Variations {
		if v.ID <= 0 {
			return nil, platformhttp.NewHumaError(422, "invalid_variation", "positive variation ID required")
		}
		if e := stockScope(ctx, v.ManageStock != nil || v.StockStatus != nil || v.Backorders != nil); e != nil {
			return nil, e
		}
		rows = append(rows, products.VariationInput(v))
	}
	return variationOutput(h.products.UpdateVariations(ctx, actor(ctx), in.ID, rows))
}
