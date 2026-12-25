package products

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/customdata"
)

var standardColors = map[string]string{
	"black": "#202124", "white": "#FFFFFF", "gray": "#909399", "navy": "#203454", "blue": "#3574C6",
	"green": "#367454", "red": "#C73838", "pink": "#EC9DB5", "purple": "#8057AE", "yellow": "#F5D146",
	"orange": "#EA8035", "brown": "#84583F", "beige": "#DAC7A8", "silver": "#BEC3CC", "gold": "#C4A051",
}

var swatchHex = regexp.MustCompile("^#[A-Fa-f0-9]{6}$")

// Create color entries only when an option is saved. Unused colors
// and discarded drafts create nothing. Never update a merchant's edited entry.
func resolveStandardColors(ctx context.Context, tx pgx.Tx, options []ProductOptionInput) ([]ProductOptionInput, error) {
	q := sqlc.New(tx)
	colors := map[string]map[string]string{}
	var handles []string
	var images []int64
	keys := map[[2]int]string{}
	for i, o := range options {
		for j, v := range o.Values {
			key := v.StandardColor
			if key == "" && v.SwatchHex == "" && v.SwatchImageID == 0 {
				continue
			}
			if v.MetaobjectID != nil {
				return nil, catalogInvalid("Choose one color or one entry.")
			}
			values := map[string]string{}
			if key != "" {
				if standardColors[key] == "" || v.SwatchHex != "" || v.SwatchImageID != 0 {
					return nil, catalogInvalid("Choose one color.")
				}
				values["hex"], values["label"] = standardColors[key], strings.ToUpper(key[:1])+key[1:]
			} else {
				if !swatchHex.MatchString(v.SwatchHex) || v.SwatchImageID < 0 {
					return nil, catalogInvalid("Choose a valid swatch color.")
				}
				values["label"], values["hex"] = strings.TrimSpace(v.Name), strings.ToUpper(v.SwatchHex)
				if v.SwatchImageID > 0 {
					images = append(images, v.SwatchImageID)
					values["image_id"] = strconv.FormatInt(v.SwatchImageID, 10)
				}
				hash := sha256.Sum256([]byte(values["label"] + "\x00" + values["hex"] + "\x00" + values["image_id"]))
				key = fmt.Sprintf("color-%x", hash[:16])
			}
			keys[[2]int{i, j}] = key
			if colors[key] == nil {
				handles = append(handles, key)
				colors[key] = values
			}
		}
	}
	if len(colors) == 0 {
		return options, nil
	}
	if len(images) > 0 {
		valid, err := q.ValidSwatchImages(ctx, images)
		if err != nil {
			return nil, err
		}
		if !valid.Valid || !valid.Bool {
			return nil, catalogInvalid("Choose an image from Files.")
		}
	}
	if err := q.LockCustomDataGraph(ctx); err != nil {
		return nil, err
	}
	definition, err := standardColorDefinition(ctx, q)
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(colors)
	if err != nil {
		return nil, err
	}
	added, err := q.AddStandardColors(ctx, sqlc.AddStandardColorsParams{DefinitionID: definition, Colors: data})
	if err != nil {
		return nil, err
	}
	// Usage counts compact JSON, as on ordinary entry edits and deletion.
	var compact bytes.Buffer
	for _, raw := range added {
		if err := json.Compact(&compact, raw); err != nil {
			return nil, err
		}
	}
	if err := customdata.ApplyUsage(ctx, tx, int64(len(added)), int64(compact.Len())); err != nil {
		return nil, err
	}
	rows, err := q.StandardColorEntries(ctx, sqlc.StandardColorEntriesParams{DefinitionID: definition, Handles: handles})
	if err != nil {
		return nil, err
	}
	if len(rows) != len(colors) {
		return nil, catalogInvalid("This color is unavailable. Choose another entry or disconnect it.")
	}
	ids := map[string]string{}
	for _, r := range rows {
		ids[r.Handle] = strconv.FormatInt(r.ID, 10)
	}
	out := slices.Clone(options)
	for i, o := range out {
		out[i].Values = slices.Clone(o.Values)
		for j := range o.Values {
			if id := ids[keys[[2]int{i, j}]]; id != "" {
				out[i].Values[j].MetaobjectID = &id
				out[i].Values[j].StandardColor = ""
				out[i].Values[j].SwatchHex = ""
				out[i].Values[j].SwatchImageID = 0
			}
		}
	}
	return out, nil
}

func standardColorDefinition(ctx context.Context, q *sqlc.Queries) (int64, error) {
	id, err := q.StandardColorDefinition(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		d, err := q.CreateMetaobjectDefinition(ctx, sqlc.CreateMetaobjectDefinitionParams{Type: "merqa_color", Name: "Color", StorefrontAccess: "none"})
		if err != nil {
			return 0, err
		}
		return d.ID, q.InsertMetaobjectFields(ctx, sqlc.InsertMetaobjectFieldsParams{DefinitionID: d.ID, Fields: []byte(`[{"Key":"label","Name":"Label","Public":false,"Required":true},{"Key":"hex","Name":"Hex","Public":false,"Required":true},{"Key":"image_id","Name":"Image ID","Public":false,"Required":false}]`)})
	}
	if err != nil {
		return 0, err
	}
	fields, err := q.AdminMetaobjectFields(ctx, id)
	if err != nil {
		return 0, err
	}
	valid := 0
	for _, f := range fields {
		if (f.Key == "label" || f.Key == "hex") && f.ValueType == "single_line_text_field" && !f.IsList && !f.Filterable && !f.Public {
			valid++
		}
	}
	if len(fields) == 2 && valid == 2 {
		return id, q.InsertMetaobjectFields(ctx, sqlc.InsertMetaobjectFieldsParams{DefinitionID: id, Fields: []byte(`[{"Key":"image_id","Name":"Image ID","Public":false,"Required":false}]`)})
	}
	if len(fields) != 3 || valid != 2 || !slices.ContainsFunc(fields, func(f sqlc.AdminMetaobjectFieldsRow) bool {
		return f.Key == "image_id" && f.ValueType == "single_line_text_field" && !f.IsList && !f.Public && !f.Required
	}) {
		return 0, catalogInvalid("Choose a color from the existing definition.")
	}
	return id, nil
}
