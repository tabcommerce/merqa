package products

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

// ReplaceProductOptions requires the catalog write lock and a transaction.
// Validate the whole replacement before freeing names for swaps.
func ReplaceProductOptions(ctx context.Context, q *sqlc.Queries, productID int64, options []ProductOptionInput) error {
	if len(options) > 3 {
		return catalogInvalid("Choose up to three options.")
	}
	p, err := nativeProduct(ctx, q, uuid.Nil, productID)
	if err != nil {
		return err
	}
	keep := sqlc.StageProductOptionsParams{ProductID: productID, Keep: []int64{}, KeepValues: []int64{}}
	var links []int64
	names := map[string]bool{}
	positions := map[int]bool{}
	normalized := make([]ProductOptionInput, len(options))
	for i, o := range options {
		pos := optionPosition(i, o)
		if pos < 1 || pos > 3 || positions[pos] || !uniqueLabel(names, o.Name, 100) || len(o.Values) < 1 || len(o.Values) > 100 {
			return catalogInvalid("Use unique option names and positions with 1 to 100 values.")
		}
		positions[pos] = true
		var existing []ProductOptionValue
		if o.ID != 0 {
			idx := slices.IndexFunc(p.Options, func(prev ProductOption) bool { return prev.ID == o.ID })
			if idx < 0 || slices.Contains(keep.Keep, o.ID) {
				return catalogInvalid("Choose an option belonging to this product only once.")
			}
			existing = p.Options[idx].Values
			keep.Keep = append(keep.Keep, o.ID)
		}
		labels := map[string]bool{}
		normalized[i] = ProductOptionInput{ID: o.ID, Name: strings.TrimSpace(o.Name), Position: pos, Values: slices.Clone(o.Values)}
		for j, v := range o.Values {
			normalized[i].Values[j].Name = strings.TrimSpace(v.Name)
			if v.MetaobjectID != nil && *v.MetaobjectID != "" && !slices.ContainsFunc(existing, func(x ProductOptionValue) bool { return x.ID == v.ID && x.MetaobjectID == *v.MetaobjectID }) {
				id, err := strconv.ParseInt(*v.MetaobjectID, 10, 64)
				if err != nil || id < 1 {
					return catalogInvalid("Choose an active metaobject entry.")
				}
				links = append(links, id)
			}
			if !uniqueLabel(labels, v.Name, 255) {
				return catalogInvalid("Use unique, non-empty option values.")
			}
			if v.ID != 0 {
				if slices.Contains(keep.KeepValues, v.ID) || !slices.ContainsFunc(existing, func(x ProductOptionValue) bool { return v.ID == x.ID }) {
					return catalogInvalid("Choose a value belonging to this option only once.")
				}
				keep.KeepValues = append(keep.KeepValues, v.ID)
			}
		}
	}
	for _, o := range p.Options {
		for _, v := range o.Values {
			if v.HasVariants && !slices.Contains(keep.KeepValues, v.ID) {
				path := "options"
				if i := slices.IndexFunc(options, func(x ProductOptionInput) bool { return x.ID == o.ID }); i >= 0 {
					path = fmt.Sprintf("options[%d]", i)
				}
				return &adminerr.Error{Status: 422, Message: fmt.Sprintf("Remove the variants using %s: %s first.", o.Name, v.Name), Data: map[string]any{"field": path}}
			}
		}
	}
	// Check all new links together, holding their status stable until this write commits.
	if len(links) > 0 {
		slices.Sort(links)
		links = slices.Compact(links)
		found, err := q.LockOptionMetaobjects(ctx, links)
		if err != nil {
			return err
		}
		if len(found) != len(links) {
			return catalogInvalid("Choose an active metaobject entry.")
		}
	}
	if err = q.StageProductOptions(ctx, keep); err != nil {
		return err
	}
	if len(normalized) == 0 {
		return nil
	}
	raw, err := json.Marshal(normalized)
	if err != nil {
		return err
	}
	added, err := q.SaveProductOptions(ctx, sqlc.SaveProductOptionsParams{ProductID: productID, Options: raw})
	if err != nil {
		return err
	}
	if err := q.SaveProductOptionValues(ctx, sqlc.SaveProductOptionValuesParams{ProductID: productID, Options: raw}); err != nil {
		return err
	}
	if len(added) > 0 && len(p.VariationIDs) > 0 {
		if err := q.SelectNewOptionDefaults(ctx, sqlc.SelectNewOptionDefaultsParams{ProductID: productID, OptionIds: added}); err != nil {
			return err
		}
	}
	return q.RefreshVariantTitles(ctx, productID)
}

func optionPosition(i int, o ProductOptionInput) int {
	if o.Position != 0 {
		return o.Position
	}
	return i + 1
}
func uniqueLabel(seen map[string]bool, name string, limit int) bool {
	name = strings.TrimSpace(name)
	key := strings.ToLower(name)
	if name == "" || strings.ContainsRune(name, 0) || utf8.RuneCountInString(name) > limit || seen[key] {
		return false
	}
	seen[key] = true
	return true
}

// IDs in product option order form the combination key, independent of labels.
type combination [3]int64

func resolveSelection(options []ProductOption, in []SelectedOptionInput) (combination, error) {
	var ids combination
	if len(in) == 0 || len(in) != len(options) || len(in) > len(ids) {
		return ids, catalogInvalid("Select one value for every option.")
	}
	for _, s := range in {
		if s.ValueID == 0 && (s.Name == "" || s.Value == "") {
			return ids, catalogInvalid("Provide a value ID or an option name and value.")
		}
		matched := false
		for i, o := range options {
			if s.OptionID != 0 && s.OptionID != o.ID || s.Name != "" && !strings.EqualFold(s.Name, o.Name) {
				continue
			}
			for _, v := range o.Values {
				if s.ValueID != 0 && s.ValueID != v.ID || s.Value != "" && !strings.EqualFold(s.Value, v.Name) {
					continue
				}
				if ids[i] != 0 || matched {
					return ids, catalogInvalid("Select each option once.")
				}
				ids[i] = v.ID
				matched = true
			}
		}
		if !matched {
			return ids, catalogInvalid("Choose existing values on this product.")
		}
	}
	return ids, nil
}
func (ids combination) inputs(n int) []SelectedOptionInput {
	out := make([]SelectedOptionInput, n)
	for i := range out {
		out[i].ValueID = ids[i]
	}
	return out
}
func selectionKey(v Variation) combination {
	var ids combination
	for i, x := range v.SelectedOptions {
		if i < len(ids) {
			ids[i] = x.ValueID
		}
	}
	return ids
}

func updateSelections(ctx context.Context, q *sqlc.Queries, parent int64, updates []VariationInput, saved []int64) error {
	if !slices.ContainsFunc(updates, func(v VariationInput) bool { return v.SelectedOptions != nil }) {
		return nil
	}
	p, err := nativeProduct(ctx, q, uuid.Nil, parent)
	if err != nil {
		return err
	}
	current, err := readVariations(ctx, q, uuid.Nil, parent)
	if err != nil {
		return err
	}
	changes := map[int64]combination{}
	for _, v := range updates {
		if v.SelectedOptions == nil || !slices.Contains(saved, v.ID) {
			continue
		}
		ids, err := resolveSelection(p.Options, *v.SelectedOptions)
		if err != nil {
			return err
		}
		changes[v.ID] = ids
	}
	seen := map[combination]bool{}
	for _, v := range current {
		if _, ok := changes[v.ID]; !ok {
			seen[selectionKey(v)] = true
		}
	}
	batch := sqlc.SetVariantSelectionsParams{ProductID: parent}
	for id, ids := range changes {
		if seen[ids] {
			return catalogInvalid("Choose an unused combination.")
		}
		seen[ids] = true
		for _, valueID := range ids[:len(p.Options)] {
			batch.VariantIds = append(batch.VariantIds, id)
			batch.ValueIds = append(batch.ValueIds, valueID)
		}
	}
	if len(batch.VariantIds) == 0 {
		return nil
	}
	n, err := q.SetVariantSelections(ctx, batch)
	if err != nil {
		return err
	}
	if n != int64(len(batch.VariantIds)) {
		return catalogInvalid("Incomplete variant selection.")
	}
	return q.RefreshVariantTitles(ctx, parent)
}
