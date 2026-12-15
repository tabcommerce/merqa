package content

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/modules/customdata"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/commerce/nativesource"
	"tabcommerce.io/domain/platformevents"
)

var metafieldKey = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}[.][a-z][a-z0-9_]{0,63}$`)
var metafieldOperators = map[string][]string{
	"single_line_text_field": {"eq", "neq", "starts_with", "contains"},
	"number_integer":         {"eq", "neq", "gt", "gte", "lt", "lte"},
	"number_decimal":         {"eq", "neq", "gt", "gte", "lt", "lte"},
	"boolean":                {"eq"}, "date": {"before", "after"}, "list.single_line_text_field": {"contains"},
}

func validMetafieldOperand(typ, op, value string) bool {
	return slices.Contains(metafieldOperators[typ], op) && customdata.ValidProductLiteral(strings.TrimPrefix(typ, "list."), value)
}

func validateProductMetafields(ctx context.Context, q *sqlc.Queries, rules *CollectionRules) error {
	if !slices.ContainsFunc(rules.Conditions, func(c CollectionCondition) bool { return c.Field == "metafield" }) {
		return nil
	}
	fields, err := q.NativeCustomFields(ctx, "product")
	if err != nil {
		return err
	}
	types := map[string]string{}
	for _, f := range fields {
		if f.ExternalAppID.Valid {
			continue
		}
		typ := f.ValueType
		if f.IsList {
			typ = "list." + typ
		}
		types[f.Namespace+"."+f.Key] = typ
	}
	for _, c := range rules.Conditions {
		if c.Field == "metafield" && !validMetafieldOperand(types[c.MetafieldKey], c.Operator, c.Value) {
			return &adminerr.Error{Status: 422, Code: "rules_invalid", Message: "Choose an existing product metafield and a comparison supported by its type."}
		}
	}
	return nil
}

// ProductFieldsChanged runs under the custom data graph lock. The catalog writer
// lock serializes changes to rules and ranked memberships with collection saves.
func ProductFieldsChanged(ctx context.Context, tx pgx.Tx, store uuid.UUID, product int64, keys []string) error {
	q := sqlc.New(tx)
	if err := q.LockNativeCatalogWrites(ctx); err != nil {
		return err
	}
	rows, err := q.CollectionsReferencingMetafields(ctx, keys)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}
	ids := make([]int64, 0, len(rows))
	updates := make([]disabledRuleUpdate, 0)
	for _, row := range rows {
		ids = append(ids, row.ID)
		if product == 0 {
			update, err := disabledMetafields(row, keys)
			if err != nil {
				return err
			}
			updates = append(updates, update)
		}
	}
	var collections, products []int64
	if len(updates) > 0 {
		data, err := json.Marshal(updates)
		if err != nil {
			return err
		}
		if err = q.DisableDeletedMetafieldRules(ctx, data); err != nil {
			return err
		}
		collections = ids
	}
	changes, err := q.RecomputeCollectionMembers(ctx, sqlc.RecomputeCollectionMembersParams{Collections: ids, Products: []int64{product}, NativeSource: nativesource.ID(store)})
	if err != nil {
		return err
	}
	for _, c := range changes {
		collections = append(collections, c.CollectionID)
		products = append(products, c.ProductID)
	}
	if err := platformevents.Publish(ctx, tx, "collection.changed", 0, collections...); err != nil {
		return err
	}
	return platformevents.Publish(ctx, tx, "product.changed", 0, products...)
}

type disabledRuleUpdate struct {
	ID      int64              `json:"id"`
	Rules   *CollectionRules   `json:"rules"`
	Sources []CollectionSource `json:"sources"`
}

func disabledMetafields(row sqlc.CollectionsReferencingMetafieldsRow, keys []string) (disabledRuleUpdate, error) {
	disable := func(r *CollectionRules) {
		if r == nil {
			return
		}
		for i, c := range r.Conditions {
			if c.Field == "metafield" && slices.Contains(keys, c.MetafieldKey) {
				r.Conditions[i].Disabled = true
			}
		}
	}
	update := disabledRuleUpdate{ID: row.ID}
	if len(row.Rules) > 0 {
		if err := json.Unmarshal(row.Rules, &update.Rules); err != nil {
			return update, err
		}
	}
	if len(row.Sources) > 0 {
		if err := json.Unmarshal(row.Sources, &update.Sources); err != nil {
			return update, err
		}
	}
	disable(update.Rules)
	for _, s := range update.Sources {
		disable(s.Rules)
	}
	return update, nil
}
