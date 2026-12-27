package samplestore

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"tabcommerce.io/api/internal/modules/customdata"
	"tabcommerce.io/api/internal/modules/products"
)

func (i *importer) catalog(ctx context.Context, s *products.Service, c *customdata.Service) error {
	schema := "0"
	for _, def := range i.Definitions {
		def.ExpectedSchemaRevision = schema
		def.IdempotencyKey = uuid.NewString()
		if err := i.validate(def); err != nil {
			return fmt.Errorf("field %s: %w", def.Key, err)
		}
		var out customdata.CDFieldsGetResult
		body, err := json.Marshal(def)
		if err != nil {
			return err
		}
		if err = c.Write(ctx, i.actor, "fields/create", body, &out); err != nil {
			return fmt.Errorf("field %s: %w", def.Key, err)
		}
		schema = out.SchemaRevision
	}
	for _, p := range i.Products {
		if p.Slug == nil || *p.Slug == "" || p.Name == nil {
			return fmt.Errorf("product needs slug and name")
		}
		slug := *p.Slug
		if i.ids["product:"+slug] != 0 {
			return fmt.Errorf("duplicate product %s", slug)
		}
		var pics []int64
		for _, path := range p.Images {
			pics = append(pics, i.images[path])
		}
		var vars []products.NewVariation
		for _, v := range p.Variations {
			if v.Image != "" {
				id := i.images[v.Image]
				v.ImageID = &id
				if !slices.Contains(pics, id) {
					pics = append(pics, id)
				}
			}
			if err := i.validate(v.NewVariation); err != nil {
				return fmt.Errorf("variant of %s: %w", slug, err)
			}
			vars = append(vars, v.NewVariation)
		}
		if len(pics) > 0 {
			p.ImageIDs = &pics
		}
		if err := i.validate(p.ProductInput); err != nil {
			return fmt.Errorf("product %s: %w", slug, err)
		}
		out, err := s.CreateWithVariations(ctx, i.actor, p.ProductInput, vars, uuid.NewString())
		if err != nil {
			return fmt.Errorf("product %s: %w", slug, err)
		}
		i.ids["product:"+slug] = out.ID
		if err = i.weights(ctx, s, out.ID, p.Variations); err != nil {
			return err
		}
		if len(p.Metafields) == 0 {
			continue
		}
		req := struct {
			customdata.CDMetafieldsPatchRequest
			OwnerType string `json:"owner_type"`
			OwnerID   string `json:"owner_id"`
		}{OwnerType: "product", OwnerID: strconv.FormatInt(out.ID, 10)}
		req.ExpectedRevision = "0"
		req.ExpectedSchemaRevision = schema
		req.IdempotencyKey = uuid.NewString()
		for name, value := range p.Metafields {
			ns, key, ok := strings.Cut(name, ".")
			if !ok {
				return fmt.Errorf("bad field %s", name)
			}
			req.Operations = append(req.Operations, customdata.CDOperation{Op: "set", Namespace: &ns, Key: key, Value: value})
		}
		body, err := json.Marshal(req)
		if err != nil {
			return err
		}
		if err = c.Write(ctx, i.actor, "metafields/patch", body, &customdata.CDMetafieldsGetResult{}); err != nil {
			return fmt.Errorf("fields of %s: %w", slug, err)
		}
	}
	if len(i.Filters) > 0 {
		settings, err := s.Discovery(ctx, i.actor.StoreID)
		if err != nil {
			return err
		}
		for _, name := range i.Filters {
			settings.Filters = append(settings.Filters, products.DiscoveryFilter{Key: "metafield:product:" + name})
		}
		_, err = s.SaveDiscovery(ctx, i.actor, products.DiscoveryInput{
			Filters: settings.Filters, Boosts: settings.Boosts, ExpectedVersion: settings.Version,
		})
		if err != nil {
			return fmt.Errorf("storefront filters: %w", err)
		}
	}
	return nil
}

func (i *importer) weights(ctx context.Context, s *products.Service, id int64, vars []variation) error {
	var saved []products.Variation
	var updates []products.VariationInput
	for _, v := range vars {
		if v.Weight == nil {
			continue
		}
		if saved == nil {
			rows, err := s.Variations(ctx, i.actor.StoreID, id)
			if err != nil {
				return err
			}
			saved = rows
		}
		var match int64
		for _, r := range saved {
			count := 0
			for _, a := range r.SelectedOptions {
				for _, b := range v.SelectedOptions {
					if a.Name == b.Name && a.Value == b.Value {
						count++
					}
				}
			}
			if count == len(v.SelectedOptions) {
				match = r.ID
				break
			}
		}
		if match == 0 {
			return fmt.Errorf("unknown variant %v", v.SelectedOptions)
		}
		updates = append(updates, products.VariationInput{ID: match, Weight: v.Weight})
	}
	if len(updates) == 0 {
		return nil
	}
	for _, u := range updates {
		if err := i.validate(u); err != nil {
			return err
		}
	}
	_, err := s.UpdateVariations(ctx, i.actor, id, updates)
	return err
}
