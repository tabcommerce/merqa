package publicapi

import (
	"context"
	"errors"
	"time"

	"tabcommerce.io/api/internal/modules/discounts"
	"tabcommerce.io/domain/commerce/pricing"
	platformhttp "tabcommerce.io/platform/http"
)

type collectionEdit struct {
	CollectionID int64   `json:"collection_id" minimum:"1"`
	Expected     string  `json:"expected_version" minLength:"1" maxLength:"64"`
	Title        *string `json:"title,omitempty" minLength:"1" maxLength:"200"`
	Slug         *string `json:"slug,omitempty" minLength:"1" maxLength:"200"`
	Content      *string `json:"content,omitempty" maxLength:"200000"`
	Excerpt      *string `json:"excerpt,omitempty" maxLength:"5000"`
	ImageID      *int64  `json:"image_id,omitempty" minimum:"0"`
	Visible      *bool   `json:"storefront_visible,omitempty"`
	Sort         *string `json:"sort_order,omitempty" enum:"title_asc,title_desc,newest,oldest"`
}

func assignIfSet[T any](dst *T, value *T) {
	if value != nil {
		*dst = *value
	}
}

func (h *Handler) editCollection(ctx context.Context, in collectionEdit) (any, error) {
	if in == (collectionEdit{CollectionID: in.CollectionID, Expected: in.Expected}) {
		return nil, invalidEdit()
	}
	old, err := h.collection(ctx, &collectionPath{ID: in.CollectionID})
	if err != nil {
		return nil, err
	}
	c := old.Body.Data
	if c.Collection == nil || c.Version != in.Expected {
		return nil, staleEdit()
	}
	entry := CollectionInput{Title: c.Title, Slug: c.Slug, Content: c.Content, Excerpt: c.Excerpt, ImageID: c.ImageID, Status: c.Status, Collection: *c.Collection, TemplateSuffix: &c.TemplateSuffix}
	assignIfSet(&entry.Title, in.Title)
	assignIfSet(&entry.Slug, in.Slug)
	assignIfSet(&entry.Content, in.Content)
	assignIfSet(&entry.Excerpt, in.Excerpt)
	assignIfSet(&entry.ImageID, in.ImageID)
	assignIfSet(&entry.Collection.StorefrontVisible, in.Visible)
	assignIfSet(&entry.Collection.SortOrder, in.Sort)
	req := updateCollectionInput{ID: in.CollectionID}
	req.Body.Entry, req.Body.ExpectedVersion = entry, in.Expected
	out, err := h.updateCollection(ctx, &req)
	if err != nil {
		return nil, err
	}
	return out.Body, nil
}

type MCPDiscountFields struct {
	Title       *string    `json:"title,omitempty" minLength:"1" maxLength:"200"`
	BasisPoints *int64     `json:"basis_points,omitempty" minimum:"1" maximum:"10000" doc:"1000 means 10% off. Percent offers only."`
	Amount      *int64     `json:"amount_minor,omitempty" minimum:"1" maximum:"1000000000000" doc:"Fixed offers only, in minor units."`
	EndsAt      *time.Time `json:"ends_at,omitempty"`
	UsageLimit  *int32     `json:"usage_limit,omitempty" minimum:"1"`
	PerCustomer *int32     `json:"per_customer_limit,omitempty" minimum:"1"`
	Combinable  *bool      `json:"combinable,omitempty"`
	Priority    *int32     `json:"priority,omitempty"`
	Markets     *[]string  `json:"market_ids,omitempty" maxItems:"50" uniqueItems:"true"`
}

func (in MCPDiscountFields) apply(d *discounts.RuleDraft) {
	assignIfSet(&d.Title, in.Title)
	assignIfSet(&d.Definition.Action.BasisPoints, in.BasisPoints)
	assignIfSet(&d.Definition.Action.AmountMinor, in.Amount)
	assignIfSet(&d.Combinable, in.Combinable)
	assignIfSet(&d.Priority, in.Priority)
	assignIfSet(&d.MarketIDs, in.Markets)
	if in.EndsAt != nil {
		d.EndsAt = in.EndsAt
	}
	if in.UsageLimit != nil {
		d.UsageLimit = in.UsageLimit
	}
	if in.PerCustomer != nil {
		d.PerCustomerLimit = in.PerCustomer
	}
}

type discountDraft struct {
	MCPDraftKey
	MCPDiscountFields
	Code     string    `json:"code,omitempty" pattern:"^[A-Za-z0-9_-]{1,64}$"`
	Method   string    `json:"method,omitempty" enum:"code,automatic" default:"code"`
	Kind     string    `json:"kind,omitempty" enum:"percent,fixed,fixed_per_item,free_shipping" default:"percent"`
	StartsAt time.Time `json:"starts_at"`
	Currency *string   `json:"currency,omitempty" pattern:"^[A-Z]{3}$" doc:"Required for fixed amounts."`
}
type MCPDiscountRevision struct {
	ID       int64 `json:"discount_id" minimum:"1"`
	Revision int32 `json:"expected_revision" minimum:"1" doc:"Current revision from get_discount_rule."`
}
type discountPatch struct {
	MCPDiscountRevision
	MCPDiscountFields
	StartsAt *time.Time `json:"starts_at,omitempty"`
	Status   *string    `json:"status,omitempty" enum:"active,draft"`
	ClearEnd bool       `json:"clear_end,omitempty"`
}

func staleEdit() error {
	return platformhttp.NewHumaError(409, "edit_conflict", "Read the latest state before editing.")
}

func discountReply[T any](out T, err error) (any, error) {
	switch {
	case err == nil:
		return platformhttp.Data(out), nil
	case errors.Is(err, discounts.ErrRuleConflict):
		return nil, staleEdit()
	case errors.Is(err, discounts.ErrInvalidCode), errors.Is(err, pricing.ErrDefinition), errors.Is(err, discounts.ErrRuleWindow):
		return nil, invalidEdit()
	default:
		return nil, mapError(err)
	}
}

func (h *Handler) mcpPromotions(tools map[string]mcpTool) {
	bindTool(tools, "update_collection", "integrationUpdateCollection", "Confirm a collection edit or storefront visibility change. Unspecified fields, members and rules are preserved.", changeExisting, h.editCollection)
	bindTool(tools, "create_discount_draft", "createNativeDiscountRule", "Save an inactive discount. Supply code for a code offer, title for automatic. Specify basis_points for percent or amount_minor and currency for fixed.", createOnce, func(ctx context.Context, in discountDraft) (any, error) {
		if in.Method == "" {
			in.Method = "code"
		}
		if in.Kind == "" {
			in.Kind = "percent"
		}
		if (in.Method == "automatic" && in.Title == nil) || ((in.Kind == "fixed" || in.Kind == "fixed_per_item") && in.Currency == nil) {
			return nil, invalidEdit()
		}
		d := discounts.RuleDraft{Method: in.Method, Status: "draft", Title: in.Code, StartsAt: in.StartsAt.UTC(), Currency: in.Currency, Definition: pricing.Definition{Version: 1, Action: pricing.Action{Kind: in.Kind}}}
		in.apply(&d)
		return discountReply(h.discounts.CreateDraftOnce(ctx, admission(ctx).StoreID, in.scoped(ctx), d, in.Code))
	})
	bindTool(tools, "get_discount_preview", "simulateDiscountRules", "Simulate one saved rule, even a draft, against a hypothetical cart. Line base_minor is the line total before discounts. Ignores activation window, redemption limits and code eligibility. Not a final checkout quote.", queryTool, h.previewDiscount)
	bindTool(tools, "get_discount_rule", "getNativeDiscountRule", "Read the native rule, conditions, offer, schedule, limits and revision before editing.", queryTool, func(ctx context.Context, in discountArgs) (any, error) {
		return discountReply(h.discounts.GetRule(ctx, in.DiscountID))
	})
	bindTool(tools, "update_discount_rule", "replaceNativeDiscountRule", "Confirm edits to a promotion. Active enables the offer in its scheduled window, draft pauses it. Preserves conditions and omitted fields.", changeExisting, func(ctx context.Context, in discountPatch) (any, error) {
		if in == (discountPatch{MCPDiscountRevision: in.MCPDiscountRevision}) || in.ClearEnd && in.EndsAt != nil {
			return nil, invalidEdit()
		}
		rule, err := h.discounts.GetRule(ctx, in.ID)
		if err != nil {
			return nil, mapError(err)
		}
		if rule.Revision != in.Revision || rule.Status == "archived" {
			return nil, staleEdit()
		}
		d := rule.RuleDraft
		d.Status = rule.Status
		in.apply(&d)
		assignIfSet(&d.Status, in.Status)
		assignIfSet(&d.StartsAt, in.StartsAt)
		if in.ClearEnd {
			d.EndsAt = nil
		}
		return discountReply(h.discounts.ReplaceRule(ctx, in.ID, in.Revision, d))
	})
	bindTool(tools, "list_discount_codes", "listIssuedDiscountCodes", "List issued codes and archive dates. Continue after the last code ID.", queryTool, func(ctx context.Context, in struct {
		ID    int64 `json:"discount_id" minimum:"1"`
		After int64 `json:"after_id,omitempty" minimum:"0"`
		Limit int   `json:"limit,omitempty" minimum:"1" maximum:"100"`
	}) (any, error) {
		return discountReply(h.discounts.ListCodes(ctx, in.ID, in.After, int32(pageSize(in.Limit))))
	})
	bindTool(tools, "issue_discount_code", "issueDiscountCode", "Confirm adding a code to a code-based rule. Active rules accept it immediately.", changeExisting, func(ctx context.Context, in struct {
		MCPDiscountRevision
		Code string `json:"code" pattern:"^[A-Za-z0-9_-]{1,64}$"`
	}) (any, error) {
		return discountReply(h.discounts.IssueCode(ctx, in.ID, in.Revision, in.Code))
	})
	bindTool(tools, "rename_discount_code", "renameDiscountCode", "Confirm replacing one issued code.", changeExisting, func(ctx context.Context, in struct {
		MCPDiscountRevision
		CodeID int64  `json:"code_id" minimum:"1"`
		Code   string `json:"code" pattern:"^[A-Za-z0-9_-]{1,64}$"`
	}) (any, error) {
		return discountReply(h.discounts.RenameCode(ctx, in.ID, in.CodeID, in.Revision, in.Code))
	})
	bindTool(tools, "archive_discount_code", "archiveDiscountCode", "Confirm disabling a code permanently. Keeps its history.", changeExisting, func(ctx context.Context, in struct {
		MCPDiscountRevision
		CodeID int64 `json:"code_id" minimum:"1"`
	}) (any, error) {
		return discountReply(h.discounts.ArchiveCode(ctx, in.ID, in.CodeID, in.Revision))
	})
}

type discountPreview struct {
	ID           int64                      `json:"discount_id" minimum:"1"`
	Market       string                     `json:"market_id,omitempty" maxLength:"100"`
	Currency     string                     `json:"currency" pattern:"^[A-Z]{3}$"`
	Lines        []discounts.SimulationLine `json:"lines" minItems:"1" maxItems:"100" nullable:"false"`
	Shipping     *int64                     `json:"shipping_minor,omitempty" minimum:"0"`
	CustomerTags []string                   `json:"customer_tags,omitempty" maxItems:"50"`
}

func (h *Handler) previewDiscount(ctx context.Context, in discountPreview) (any, error) {
	r, err := h.discounts.GetRule(ctx, in.ID)
	if err != nil {
		return nil, mapError(err)
	}
	candidate := discounts.SimulationRule{ID: r.ID, Revision: r.Revision, Method: r.Method, Priority: r.Priority, Combinable: r.Combinable, Currency: r.Currency, ExclusiveGroup: r.ExclusiveGroup, Definition: r.Definition, Expression: r.Expression}
	if r.CapMinor != nil {
		candidate.CapMinor = *r.CapMinor
	}
	quote, err := h.discounts.Simulate(ctx, in.Market, discounts.SimulationCart{Currency: in.Currency, Lines: in.Lines, CustomerTags: in.CustomerTags, ShippingMinor: in.Shipping}, []discounts.SimulationRule{candidate})
	if err != nil && !errors.Is(err, discounts.ErrSimulationRead) {
		return nil, invalidEdit()
	}
	return discountReply(quote, err)
}
