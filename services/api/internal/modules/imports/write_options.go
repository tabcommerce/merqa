package imports

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/modules/imports/stages"
	"tabcommerce.io/api/internal/modules/products"
)

func (a productAttributes) assign(ctx context.Context, tx pgx.Tx, s Session, product int64, terms json.RawMessage, lookup func(string, int64) (int64, error), skipped func(string, int64) bool) error {
	var options []products.ProductOptionInput
	var specs []products.ImportSpecification
	var refs []products.ImportAttributeRef
	var labels []products.AttributeTranslation
	record := func(name string, v axisValue, spec bool) {
		if v.Term > 0 {
			refs = append(refs, products.ImportAttributeRef{Source: sourceObjectKey(s.SourceURL, "terms", v.Term), Name: name, Value: v.Name, Specification: spec})
		}
	}
	if a.Reason == "" {
		for _, axis := range a.Axes {
			option := products.ProductOptionInput{Name: axis.Name}
			for _, v := range axis.Values {
				option.Values = append(option.Values, products.ProductOptionValueInput{Name: v.Name})
				record(axis.Name, v, false)
			}
			options = append(options, option)
			for _, label := range axis.Labels {
				labels = append(labels, products.AttributeTranslation{Name: axis.Name, Locale: label.Locale, Value: label.Value})
			}
		}
	}
	for _, axis := range a.Specifications {
		spec := products.ImportSpecification{Name: axis.Name, Visible: axis.Visible}
		for _, v := range axis.Values {
			spec.Values = append(spec.Values, v.Name)
			record(axis.Name, v, true)
		}
		specs = append(specs, spec)
	}
	if s.SourceKind == SourceShopify {
		return products.ImportOptions(ctx, tx, product, options)
	}
	if err := stages.AssignProductTerms(ctx, tx, product, terms, options, lookup, skipped); err != nil {
		return err
	}
	if len(specs) > 0 && s.Job.CreatedSpecifications == nil {
		s.Job.CreatedSpecifications = map[int64]int64{}
	}
	if err := products.ImportSpecificationValues(ctx, tx, s.ID, product, specs, refs, s.Job.CreatedSpecifications); err != nil {
		return err
	}
	// ImportSpecificationValues filled the allocated keys, including any collision suffixes.
	for i, spec := range specs {
		for _, label := range a.Specifications[i].Labels {
			labels = append(labels, products.AttributeTranslation{Name: spec.Name, Locale: label.Locale, Value: label.Value, DefinitionKey: spec.Key})
		}
	}
	return products.ImportAttributeTranslations(ctx, tx, product, "", labels)
}

func writeVariations(ctx context.Context, tx pgx.Tx, store uuid.UUID, s Session, parentID, id json.Number, raw json.RawMessage, lookup func(string, int64) (int64, error)) error {
	j := s.Job
	source, err := parentID.Int64()
	if err != nil {
		return err
	}
	parent, err := lookup("products", source)
	if err != nil {
		return err
	}
	if parent == 0 {
		return errors.New("missing product receipt")
	}
	e, err := j.expand(raw)
	if err != nil {
		return err
	}
	if e.Reason == "variant_fully_covered" {
		// A receipt still has to resolve the original Woo variation for orders.
		j.Report.skip("variations", id.String(), e.Reason, "products/"+parentID.String())
		j.Report.Counts[e.Reason]++
		_, err = writeObject(ctx, tx, s, "variations", "variations", raw, func(int64) (int64, error) { return e.Owner, nil })
		return err
	}
	if e.Reason != "" {
		plan := j.OptionPlans[parentID.String()]
		if plan.DraftOnOverflow {
			if err := products.DraftImportedProduct(ctx, tx, parent); err != nil {
				return err
			}
			plan.DraftOnOverflow = false
		}
		if plan.URLCounted {
			j.Report.URLs--
			if plan.URLCovered {
				j.Report.Covered--
			}
			plan.URLCounted, plan.URLCovered = false, false
		}
		j.Report.skip("expansion", id.String(), e.Reason, "products/"+parentID.String())
		j.Report.Counts[e.Reason]++
	}
	if e.Count == 0 {
		j.Report.skip("variations", id.String(), "parent_skipped", "products/"+parentID.String())
		return nil
	}
	if e.Count > 1 {
		j.Report.Counts["expanded"] += int64(e.Count)
	}
	for n := range e.Count {
		row, err := e.row(raw, n)
		if err != nil {
			return err
		}
		// Keep the first receipt at the source ID for historical order lines.
		resource := "variations"
		if n > 0 {
			resource += ":" + strconv.Itoa(n)
		}
		target, err := writeObject(ctx, tx, s, resource, "variations", row, func(target int64) (int64, error) {
			return stages.WriteVariation(ctx, tx, store, parent, target, row)
		})
		if err != nil {
			return err
		}
		j.OptionPlans[parentID.String()].Owners[e.Keys[n]] = target
		j.Report.Counts["variations"]++
	}
	return nil
}
