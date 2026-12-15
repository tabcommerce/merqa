package discounts

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"tabcommerce.io/api/internal/modules/content/command"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/commerce/pricing"
	"tabcommerce.io/domain/commerce/pricing/expr"
	"tabcommerce.io/domain/platformevents"
)

var ErrExpression = errors.New("invalid discount eligibility expression")

var ErrRuleConflict = errors.New("rule was archived, removed or its revision changed")
var ErrRuleWindow = errors.New("end time must follow the start time")

type RuleDraft struct {
	MarketIDs        []string           `json:"market_ids,omitempty" maxItems:"50" uniqueItems:"true"`
	Expression       *string            `json:"expression,omitempty" maxLength:"4096"`
	Title            string             `json:"title" minLength:"1" maxLength:"200"`
	Method           string             `json:"method" enum:"automatic,code"`
	Status           string             `json:"status" enum:"draft,active"`
	StartsAt         time.Time          `json:"starts_at"`
	EndsAt           *time.Time         `json:"ends_at,omitempty"`
	Priority         int32              `json:"priority" required:"false"`
	ExclusiveGroup   string             `json:"exclusive_group,omitempty" maxLength:"100"`
	Combinable       bool               `json:"combinable"`
	CapMinor         *int64             `json:"cap_minor,omitempty" minimum:"1"`
	Currency         *string            `json:"currency,omitempty" pattern:"^[A-Z]{3}$"`
	Definition       pricing.Definition `json:"definition"`
	UsageLimit       *int32             `json:"usage_limit,omitempty" minimum:"1"`
	PerCustomerLimit *int32             `json:"per_customer_limit,omitempty" minimum:"1"`
}

type NativeRule struct {
	RuleDraft
	Status   string `json:"status" enum:"draft,active,archived"`
	ID       int64  `json:"id"`
	Revision int32  `json:"revision"`
}

func (d RuleDraft) encode() ([]byte, error) {
	if err := d.Definition.Validate(); err != nil {
		return nil, err
	}
	if d.Expression != nil && !expr.Validate(*d.Expression).Valid {
		return nil, ErrExpression
	}
	if d.EndsAt != nil && !d.EndsAt.After(d.StartsAt) {
		return nil, ErrRuleWindow
	}
	return json.Marshal(d)
}
func nativeRule(raw []byte, err error) (NativeRule, error) {
	var r NativeRule
	if err == nil {
		err = json.Unmarshal(raw, &r)
	}
	return r, err
}

func (s *Service) writeRule(ctx context.Context, write func(*sqlc.Queries) ([]byte, error)) (NativeRule, error) {
	var rule NativeRule
	err := pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		raw, err := write(sqlc.New(tx))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrRuleConflict
		}
		if err != nil {
			return err
		}
		if err = json.Unmarshal(raw, &rule); err != nil {
			return err
		}
		return platformevents.Publish(ctx, tx, "discount.changed", 0, rule.ID)
	})
	return rule, err
}

func (s *Service) CreateRule(ctx context.Context, d RuleDraft) (NativeRule, error) {
	return s.CreateRuleWithCode(ctx, d, "")
}

func (s *Service) CreateRuleWithCode(ctx context.Context, d RuleDraft, code string) (NativeRule, error) {
	if code != "" && (d.Method != "code" || strings.TrimSpace(code) != code) {
		return NativeRule{}, ErrInvalidCode
	}
	raw, err := d.encode()
	if err != nil {
		return NativeRule{}, err
	}
	return s.writeRule(ctx, func(q *sqlc.Queries) ([]byte, error) {
		return insertRule(ctx, q, raw, code)
	})
}

// CreateDraftOnce commits the rule, code, event and replay result together.
// A duplicate must not publish a second discount.changed event.
func (s *Service) CreateDraftOnce(ctx context.Context, store uuid.UUID, key string, d RuleDraft, code string) (NativeRule, error) {
	validMethod := d.Method == "automatic" && code == "" || d.Method == "code" && code != "" && strings.TrimSpace(code) == code
	if !validMethod || d.Status != "draft" || key == "" {
		return NativeRule{}, ErrInvalidCode
	}
	raw, err := d.encode()
	if err != nil {
		return NativeRule{}, err
	}
	var rule NativeRule
	receipt := command.Receipt{Store: store, Operation: "admin.discount.create_draft", Key: key}
	intent := struct {
		Draft RuleDraft
		Code  string
	}{d, code}
	err = pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if replay, err := receipt.Claim(ctx, q, intent, &rule); err != nil || replay {
			return err
		}
		created, err := nativeRule(insertRule(ctx, q, raw, code))
		if err != nil {
			return err
		}
		rule = created
		if err = platformevents.Publish(ctx, tx, "discount.changed", 0, rule.ID); err != nil {
			return err
		}
		return receipt.Finish(ctx, q, rule.ID, int64(rule.Revision), rule)
	})
	return rule, err
}

func insertRule(ctx context.Context, q *sqlc.Queries, raw []byte, code string) ([]byte, error) {
	result, err := q.CreateNativeRule(ctx, raw)
	if err != nil || code == "" {
		return result, err
	}
	rule, err := nativeRule(result, nil)
	if err != nil {
		return nil, err
	}
	_, err = q.IssueDiscountCode(ctx, sqlc.IssueDiscountCodeParams{DiscountID: rule.ID, Code: code})
	var duplicate *pgconn.PgError
	if errors.As(err, &duplicate) && duplicate.Code == "23505" {
		return nil, ErrCodeTaken
	}
	return result, err
}

func (s *Service) ReplaceRule(ctx context.Context, id int64, revision int32, d RuleDraft) (NativeRule, error) {
	raw, err := d.encode()
	if err != nil {
		return NativeRule{}, err
	}
	return s.writeRule(ctx, func(q *sqlc.Queries) ([]byte, error) {
		return q.ReplaceNativeRule(ctx, sqlc.ReplaceNativeRuleParams{ID: id, Revision: revision, Draft: raw})
	})
}

func (s *Service) ArchiveRule(ctx context.Context, id int64, revision int32) (NativeRule, error) {
	return s.writeRule(ctx, func(q *sqlc.Queries) ([]byte, error) {
		return q.ArchiveNativeRule(ctx, sqlc.ArchiveNativeRuleParams{ID: id, Revision: revision})
	})
}
func (s *Service) GetRule(ctx context.Context, id int64) (NativeRule, error) {
	result, err := sqlc.New(s.deps.DB).GetNativeRule(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return NativeRule{}, ErrNotFound
	}
	return nativeRule(result, err)
}
func (s *Service) ListNativeRules(ctx context.Context, after int64, limit int32) ([]NativeRule, error) {
	rows, err := sqlc.New(s.deps.DB).ListNativeRules(ctx, sqlc.ListNativeRulesParams{AfterID: after, PageSize: limit})
	if err != nil {
		return nil, err
	}
	rules := make([]NativeRule, 0, len(rows))
	for _, row := range rows {
		r, err := nativeRule(row, nil)
		if err != nil {
			return nil, err
		}
		rules = append(rules, r)
	}
	return rules, nil
}
