package discounts

import (
	"context"
	"errors"
	"github.com/danielgtaylor/huma/v2"
	"strconv"
	"strings"
	"tabcommerce.io/api/internal/modules/discounts"
	"tabcommerce.io/domain/commerce/pricing"
	"tabcommerce.io/domain/commerce/pricing/expr"
	platformhttp "tabcommerce.io/platform/http"
)

type rulePath struct {
	ID int64 `path:"rule_id" minimum:"1"`
}
type rulesPage struct {
	After int64 `query:"after_id" minimum:"0"`
	Limit int32 `query:"limit" default:"50" minimum:"1" maximum:"100"`
}
type ruleOutput struct {
	Body platformhttp.Envelope[discounts.NativeRule]
}
type ruleList struct {
	Body platformhttp.Envelope[[]discounts.NativeRule]
}
type RuleCreateDraft struct {
	discounts.RuleDraft
	Code string `json:"code,omitempty" maxLength:"100"`
}
type ruleCreate struct {
	Body definitionInput[RuleCreateDraft]
}
type ruleReplace struct {
	ID   int64 `path:"rule_id" minimum:"1"`
	Body struct {
		Revision int32                                `json:"revision" minimum:"1"`
		Rule     definitionInput[discounts.RuleDraft] `json:"rule"`
	}
}
type ruleArchive struct {
	ID   int64 `path:"rule_id" minimum:"1"`
	Body struct {
		Revision int32 `json:"revision" minimum:"1"`
	}
}

func ruleResult(rule discounts.NativeRule, err error, field string) (*ruleOutput, error) {
	var detail *pricing.DefinitionFieldError
	if errors.As(err, &detail) {
		prefix := strings.TrimPrefix(field, "body.")
		prefix = strings.ReplaceAll(prefix, ".", "/")
		return nil, definitionError("/"+prefix+"definition"+detail.Pointer, err)
	}
	switch {
	case errors.Is(err, discounts.ErrInvalidCode):
		return nil, platformhttp.NewHumaError(422, "unprocessable_entity", err.Error(), platformhttp.ErrorDetail{Field: "body.code", Message: err.Error()})
	case errors.Is(err, discounts.ErrExpression):
		return nil, platformhttp.NewHumaError(422, "unprocessable_entity", err.Error(), platformhttp.ErrorDetail{Field: field + "expression", Message: err.Error()})
	case errors.Is(err, pricing.ErrDefinition), errors.Is(err, discounts.ErrRuleWindow):
		if errors.Is(err, pricing.ErrDefinition) {
			field += "definition"
		} else {
			field += "ends_at"
		}
		return nil, platformhttp.NewHumaError(422, "unprocessable_entity", err.Error(), platformhttp.ErrorDetail{Field: field, Message: err.Error()})
	case errors.Is(err, discounts.ErrRuleConflict):
		return nil, platformhttp.NewHumaError(409, "edit_conflict", err.Error())
	case err != nil:
		return nil, mapError(err)
	}
	return &ruleOutput{Body: platformhttp.Data(rule)}, nil
}

// RegisterNativeRules shares the versioned rule contract between the Admin and scoped public API.
func RegisterNativeRules(api huma.API, s *discounts.Service, operation func(id, method, path, scope, summary string) huma.Operation) {
	describeDefinitions(api.OpenAPI().Components.Schemas)
	group := huma.NewGroup(api)
	group.UseTransformer(definitionPointers)
	api = group
	const path = "/discount-rules"
	registerCodes(api, s, operation)
	huma.Register(api, operation("validateDiscountExpression", "POST", path+"/validate-expression", "discounts.read", "Validate eligibility expression syntax, type and cost"), validateExpression)
	huma.Register(api, operation("simulateDiscountRules", "POST", path+"/simulate", "discounts.read", "Quote a cart with optional gift price and stock overrides"), NewHandler(s).simulate)
	huma.Register(api, operation("listNativeDiscountRules", "GET", path, "discounts.read", "List rules after a rule ID"), func(ctx context.Context, in *rulesPage) (*ruleList, error) {
		rows, err := s.ListNativeRules(ctx, in.After, in.Limit)
		if err != nil {
			return nil, err
		}
		return &ruleList{Body: platformhttp.Data(rows)}, nil
	})
	huma.Register(api, operation("getNativeDiscountRule", "GET", path+"/{rule_id}", "discounts.read", "Read a discount rule"), func(ctx context.Context, in *rulePath) (*ruleOutput, error) {
		r, err := s.GetRule(ctx, in.ID)
		return ruleResult(r, err, "body.")
	})
	op := operation("createNativeDiscountRule", "POST", path, "discounts.write", "Create a discount rule")
	op.DefaultStatus = 201
	huma.Register(api, op, func(ctx context.Context, in *ruleCreate) (*ruleOutput, error) {
		if in.Body.invalid != nil {
			return nil, definitionError("/definition"+in.Body.invalid.Pointer, in.Body.invalid)
		}
		r, err := s.CreateRuleWithCode(ctx, in.Body.value.RuleDraft, in.Body.value.Code)
		return ruleResult(r, err, "body.")
	})
	huma.Register(api, operation("replaceNativeDiscountRule", "PUT", path+"/{rule_id}", "discounts.write", "Replace a rule at its revision"), func(ctx context.Context, in *ruleReplace) (*ruleOutput, error) {
		if in.Body.Rule.invalid != nil {
			return nil, definitionError("/rule/definition"+in.Body.Rule.invalid.Pointer, in.Body.Rule.invalid)
		}
		r, err := s.ReplaceRule(ctx, in.ID, in.Body.Revision, in.Body.Rule.value)
		return ruleResult(r, err, "body.rule.")
	})
	huma.Register(api, operation("archiveNativeDiscountRule", "POST", path+"/{rule_id}/archive", "discounts.write", "Archive a rule at its revision"), func(ctx context.Context, in *ruleArchive) (*ruleOutput, error) {
		r, err := s.ArchiveRule(ctx, in.ID, in.Body.Revision)
		return ruleResult(r, err, "body.")
	})
}

type codeBatchCreate struct {
	ID   int64 `path:"rule_id" minimum:"1"`
	Body discounts.BatchRequest
}
type codeBatchPath struct {
	ID      int64 `path:"rule_id" minimum:"1"`
	BatchID int64 `path:"batch_id" minimum:"1"`
}
type batchList struct {
	Body platformhttp.Envelope[[]discounts.CodeBatch]
}

type codeBatchOutput struct {
	Body platformhttp.Envelope[discounts.CodeBatch]
}
type codePage struct {
	ID    int64 `path:"rule_id" minimum:"1"`
	After int64 `query:"after_id" minimum:"0"`
	Limit int32 `query:"limit" minimum:"1" maximum:"100" default:"50"`
}
type codeList struct {
	Body platformhttp.Envelope[[]discounts.IssuedCode]
}

func registerCodes(api huma.API, s *discounts.Service, operation func(id, method, path, scope, summary string) huma.Operation) {
	const path = "/discount-rules/{rule_id}"
	issue := operation("issueDiscountCode", "POST", path+"/codes", "discounts.write", "Issue one discount code")
	issue.DefaultStatus = 201
	huma.Register(api, issue, func(ctx context.Context, in *codeIssueInput) (*codeOutput, error) {
		return codeResult(s.IssueCode(ctx, in.ID, in.Body.Revision, in.Body.Code))
	})
	huma.Register(api, operation("renameDiscountCode", "PUT", path+"/codes/{code_id}", "discounts.write", "Rename an unused code"), func(ctx context.Context, in *codeRenameInput) (*codeOutput, error) {
		return codeResult(s.RenameCode(ctx, in.ID, in.CodeID, in.Body.Revision, in.Body.Code))
	})
	huma.Register(api, operation("archiveDiscountCode", "POST", path+"/codes/{code_id}/archive", "discounts.write", "Archive a code and preserve its redemption history"), func(ctx context.Context, in *codeArchiveInput) (*codeOutput, error) {
		return codeResult(s.ArchiveCode(ctx, in.ID, in.CodeID, in.Body.Revision))
	})
	huma.Register(api, operation("listDiscountCodeBatches", "GET", path+"/code-batches", "discounts.read", "List code batches after a batch ID, including status and committed counts"), func(ctx context.Context, in *codePage) (*batchList, error) {
		batches, err := s.ListCodeBatches(ctx, in.ID, in.After, in.Limit)
		if err != nil {
			return nil, err
		}
		return &batchList{Body: platformhttp.Data(batches)}, nil
	})
	op := operation("createDiscountCodeBatch", "POST", path+"/code-batches", "discounts.write", "Queue a batch of unique discount codes")
	op.DefaultStatus = 202
	huma.Register(api, op, func(ctx context.Context, in *codeBatchCreate) (*codeBatchOutput, error) {
		batch, err := s.CreateCodeBatch(ctx, in.ID, in.Body)
		if errors.Is(err, discounts.ErrRuleConflict) {
			return nil, platformhttp.NewHumaError(409, "edit_conflict", "a current code rule is required")
		}
		if err != nil {
			return nil, err
		}
		return &codeBatchOutput{Body: platformhttp.Data(batch)}, nil
	})
	huma.Register(api, operation("getDiscountCodeBatch", "GET", path+"/code-batches/{batch_id}", "discounts.read", "Read issued-code count and batch status"), func(ctx context.Context, in *codeBatchPath) (*codeBatchOutput, error) {
		batch, err := s.ReadCodeBatch(ctx, in.ID, in.BatchID)
		if err != nil {
			return nil, mapError(err)
		}
		return &codeBatchOutput{Body: platformhttp.Data(batch)}, nil
	})
	huma.Register(api, operation("listIssuedDiscountCodes", "GET", path+"/codes", "discounts.read", "List issued codes after a code ID"), func(ctx context.Context, in *codePage) (*codeList, error) {
		codes, err := s.ListCodes(ctx, in.ID, in.After, in.Limit)
		if err != nil {
			return nil, err
		}
		return &codeList{Body: platformhttp.Data(codes)}, nil
	})
}

type simulateInput struct {
	Body struct {
		MarketID string                                      `json:"market_id,omitempty" doc:"Catalog, currency and delivery market. Defaults to the primary market."`
		Cart     discounts.SimulationCart                    `json:"cart"`
		Rules    []definitionInput[discounts.SimulationRule] `json:"rules" maxItems:"200"`
	}
}
type simulateOutput struct {
	Body platformhttp.Envelope[discounts.SimulationQuote]
}

func (h *Handler) simulate(ctx context.Context, in *simulateInput) (*simulateOutput, error) {
	rules := make([]discounts.SimulationRule, len(in.Body.Rules))
	for i, r := range in.Body.Rules {
		if r.invalid != nil {
			return nil, definitionError("/rules/"+strconv.Itoa(i)+"/definition"+r.invalid.Pointer, r.invalid)
		}
		rules[i] = r.value
	}
	quote, err := h.discounts.Simulate(ctx, in.Body.MarketID, in.Body.Cart, rules)
	var detail *pricing.DefinitionFieldError
	if errors.As(err, &detail) {
		return nil, definitionError(detail.Pointer, err)
	}
	if errors.Is(err, discounts.ErrSimulationRead) {
		return nil, platformhttp.NewHumaError(503, "simulation_facts_unavailable", "Catalog, inventory and settlement facts are temporarily unavailable.")
	}
	if err != nil {
		return nil, platformhttp.NewHumaError(422, "unprocessable_entity", err.Error())
	}
	return &simulateOutput{Body: platformhttp.Data(quote)}, nil
}

type expressionInput struct {
	Body struct {
		Expression string `json:"expression" maxLength:"4096"`
	}
}
type expressionOutput struct {
	Body platformhttp.Envelope[expr.Validation]
}

func validateExpression(ctx context.Context, in *expressionInput) (*expressionOutput, error) {
	return &expressionOutput{Body: platformhttp.Data(expr.Validate(in.Body.Expression))}, nil
}

type codeWriteBody struct {
	Revision int32  `json:"revision" minimum:"1"`
	Code     string `json:"code" minLength:"1" maxLength:"100"`
}
type codeIssueInput struct {
	ID   int64 `path:"rule_id" minimum:"1"`
	Body codeWriteBody
}
type codeRenameInput struct {
	ID     int64 `path:"rule_id" minimum:"1"`
	CodeID int64 `path:"code_id" minimum:"1"`
	Body   codeWriteBody
}
type codeArchiveInput struct {
	ID     int64 `path:"rule_id" minimum:"1"`
	CodeID int64 `path:"code_id" minimum:"1"`
	Body   struct {
		Revision int32 `json:"revision" minimum:"1"`
	}
}
type codeOutput struct {
	Body platformhttp.Envelope[discounts.CodeChange]
}

func codeResult(result discounts.CodeChange, err error) (*codeOutput, error) {
	switch {
	case errors.Is(err, discounts.ErrInvalidCode):
		return nil, platformhttp.NewHumaError(422, "unprocessable_entity", err.Error())
	case errors.Is(err, discounts.ErrRuleConflict):
		return nil, platformhttp.NewHumaError(409, "edit_conflict", err.Error())
	case err != nil:
		return nil, mapError(err)
	}
	return &codeOutput{Body: platformhttp.Data(result)}, nil
}

func definitionError(pointer string, err error) error {
	return platformhttp.NewHumaError(422, "unprocessable_entity", err.Error(), platformhttp.ErrorDetail{Field: pointer, Message: err.Error()})
}
