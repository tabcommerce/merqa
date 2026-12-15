package samplestore

import (
	"encoding/json"
	"errors"
	"reflect"

	"github.com/danielgtaylor/huma/v2"
)

// Apply the same field constraints as an Admin request after resolving slugs
// and local filenames. Services then check the store-dependent business rules.
func (i *importer) validate(input any) error {
	if i.registry == nil {
		i.registry = huma.NewMapRegistry("#/components/schemas/", huma.DefaultSchemaNamer)
	}
	typ := reflect.TypeOf(input)
	schema := i.registry.Schema(typ, true, typ.Name())
	body, err := json.Marshal(input)
	if err != nil {
		return err
	}
	var value any
	if err = json.Unmarshal(body, &value); err != nil {
		return err
	}
	var result huma.ValidateResult
	huma.Validate(i.registry, schema, huma.NewPathBuffer(nil, 0), huma.ModeWriteToServer, value, &result)
	return errors.Join(result.Errors...)
}
