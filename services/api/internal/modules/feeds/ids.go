package feeds

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/merchantfeed"
	"tabcommerce.io/domain/productfeed"
	platformhttp "tabcommerce.io/platform/http"
)

type IDChoice struct {
	Destination string `json:"destination" enum:"default,google,meta"`
	Choice      string `json:"choice" enum:"inherit,known,imported"`
	Kind        string `json:"kind,omitempty" enum:"woo_id,sku,sku_or_id,sku_and_id,gla_id,gpf_id,wc_post_id,facebook_legacy"`
}

type ImportedPattern struct {
	Rule   merchantfeed.OfferRule `json:"rule"`
	Plugin string                 `json:"plugin"`
}

type IDStatus struct {
	Choice          string                 `json:"choice" enum:"inherit,known,imported"`
	Effective       merchantfeed.OfferRule `json:"effective"`
	InheritsDefault bool                   `json:"inherits_default"`
	Imported        *ImportedPattern       `json:"imported,omitempty"`
	Revision        int64                  `json:"revision"`
}

type IDRecords map[string]sqlc.FeedIDRule

func ReadIDs(ctx context.Context, q *sqlc.Queries, store uuid.UUID) (IDRecords, error) {
	rows, err := q.ListFeedIDRules(ctx)
	if err != nil {
		return nil, err
	}
	records := IDRecords{}
	for _, row := range rows {
		records[row.Destination] = row
	}
	return records, nil
}

func (rows IDRecords) Rules() productfeed.Rules {
	rules := productfeed.Rules{}
	for key, row := range rows {
		if row.Choice != "inherit" {
			rules[key] = merchantfeed.OfferRule{Base: row.Base, Prefix: row.Prefix, Suffix: row.Suffix, Key: row.MetaKey, Inherit: row.Inherit, FallbackPrefix: row.FallbackPrefix}
		}
	}
	return rules
}

func (rows IDRecords) Status(dest string) IDStatus {
	row := rows[dest]
	choice := row.Choice
	if choice == "" {
		choice = "inherit"
	}
	status := IDStatus{Effective: rows.Rules().Effective(dest), Choice: choice, InheritsDefault: choice == "inherit" && dest != "", Revision: row.Revision}
	var rule merchantfeed.OfferRule
	if json.Unmarshal(row.ImportedRule, &rule) == nil && rule.Valid() {
		status.Imported = &ImportedPattern{rule, row.ImportedPlugin}
	}
	return status
}

func WriteIDs(ctx context.Context, q *sqlc.Queries, row sqlc.FeedIDRule, rule merchantfeed.OfferRule, merchantAction bool) error {
	return q.WriteFeedIDRule(ctx, sqlc.WriteFeedIDRuleParams{MerchantAction: merchantAction, Destination: row.Destination, Base: rule.Base, Prefix: rule.Prefix, Suffix: rule.Suffix, MetaKey: rule.Key, Inherit: rule.Inherit, FallbackPrefix: rule.FallbackPrefix, Choice: row.Choice, Plugin: row.Plugin, Evidence: row.Evidence, MerchantSelected: row.MerchantSelected, ImportedRule: row.ImportedRule, ImportedPlugin: row.ImportedPlugin})
}

func (s *Service) SaveIDs(ctx context.Context, actor audit.Actor, in IDChoice) (IDStatus, error) {
	var none IDStatus
	dest := in.Destination
	if dest == "default" {
		dest = ""
	} else if dest != "google" && dest != "meta" {
		return none, platformhttp.NewHumaError(422, "feeds_unknown_destination", "Choose a destination.")
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return none, err
	}
	defer tx.Rollback(context.Background())
	q := s.Q.WithTx(tx)
	if err = q.LockGoogleOfferRules(ctx); err != nil {
		return none, err
	}
	rows, err := ReadIDs(ctx, q, actor.StoreID)
	if err != nil {
		return none, err
	}
	row := rows[dest]
	rule := merchantfeed.DefaultOfferRule
	valid := false
	switch in.Choice {
	case "inherit":
		valid = in.Kind == ""
	case "known":
		rule, valid = productfeed.KnownRule(in.Kind)
	case "imported":
		source := rows.Status(dest).Imported
		if source != nil && in.Kind == "" {
			rule, valid = source.Rule, true
		}
	}
	if !valid {
		return none, platformhttp.NewHumaError(422, "feeds_invalid_id_choice", "Choose an available product ID pattern.")
	}
	row.Destination, row.Choice, row.Plugin, row.Evidence, row.MerchantSelected = dest, in.Choice, "merchant", "merchant", true
	if err = WriteIDs(ctx, q, row, rule, true); err != nil {
		return none, err
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return none, err
	}
	if err = q.InsertAuditEvent(ctx, sqlc.InsertAuditEventParams{UserID: pgtype.UUID{Bytes: actor.UserID, Valid: true}, Action: "feeds.change_id_rule", ResourceType: "feed_id_rules", ResourceID: in.Destination, Changes: raw, Outcome: "succeeded"}); err != nil {
		return none, err
	}
	rows, err = ReadIDs(ctx, q, actor.StoreID)
	if err != nil {
		return none, err
	}
	if err = tx.Commit(ctx); err != nil {
		return none, err
	}
	return rows.Status(dest), nil
}
