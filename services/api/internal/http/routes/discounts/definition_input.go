package discounts

import (
	"encoding/json"
	"errors"
	"reflect"
	"regexp"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"tabcommerce.io/domain/commerce/pricing"
	platformhttp "tabcommerce.io/platform/http"
)

// The HTTP contract shares the domain structs and advertises the accepted versions
// and action discriminators to generated clients.
func describeDefinitions(r huma.Registry) {
	version := r.Schema(reflect.TypeFor[pricing.Definition](), false, "").Properties["version"]
	version.Description = "Version 1 accepts the original four actions. Version 2 also supports cart actions."
	version.Enum = []any{1, pricing.DefinitionVersion}
	version.PrecomputeMessages()
	kind := r.Schema(reflect.TypeFor[pricing.Action](), false, "").Properties["kind"]
	kind.Enum = []any{"fixed", "fixed_per_item", "percent", "free_shipping", "bundle", "tiered", "spend_get", "gift_loop", "buy_get", "shipping_offer"}
	kind.PrecomputeMessages()
}

// Delay domain decoding errors until the handler knows the definition's position
// in the request (a draft, a replacement, or one of several simulation rules).
type definitionInput[T any] struct {
	value   T
	invalid *pricing.DefinitionFieldError
}

func (in *definitionInput[T]) UnmarshalJSON(raw []byte) error {
	err := json.Unmarshal(raw, &in.value)
	if errors.As(err, &in.invalid) {
		return nil
	}
	// JSON Schema may accept integers outside Go's range. Verify the
	// decoder's dotted path against the submitted definition.
	var mismatch *json.UnmarshalTypeError
	if errors.As(err, &mismatch) {
		// encoding/json includes the embedded Go type in create requests.
		field := strings.TrimPrefix(mismatch.Field, "RuleDraft.")
		path, ok := strings.CutPrefix(field, "definition.")
		if !ok {
			// Go 1.27 reports paths relative to Action.UnmarshalJSON
			// when its own decoder rejects a field.
			path = "action." + field
		}
		var body struct {
			Definition json.RawMessage `json:"definition"`
		}
		if json.Unmarshal(raw, &body) == nil {
			fields := strings.Split(path, ".")
			if pointer, found := invalidScalar(body.Definition, fields, mismatch.Type); found {
				in.invalid = &pricing.DefinitionFieldError{Pointer: pointer}
				return nil
			}
		}
	}
	return err
}

func invalidScalar(raw json.RawMessage, fields []string, target reflect.Type) (string, bool) {
	if len(raw) == 0 {
		return "", false
	}
	if raw[0] == '[' {
		var items []json.RawMessage
		if json.Unmarshal(raw, &items) == nil {
			// Go 1.27 includes array indices. Earlier decoders omit them.
			if len(fields) > 0 {
				if i, err := strconv.Atoi(fields[0]); err == nil && i >= 0 && i < len(items) {
					path, found := invalidScalar(items[i], fields[1:], target)
					return "/" + fields[0] + path, found
				}
			}
			for i, item := range items {
				if path, found := invalidScalar(item, fields, target); found {
					return "/" + strconv.Itoa(i) + path, true
				}
			}
		}
		return "", false
	}
	if len(fields) == 0 {
		return "", json.Unmarshal(raw, reflect.New(target).Interface()) != nil
	}
	var object map[string]json.RawMessage
	if json.Unmarshal(raw, &object) != nil {
		return "", false
	}
	path, found := invalidScalar(object[fields[0]], fields[1:], target)
	return "/" + fields[0] + path, found
}

func (definitionInput[T]) Schema(r huma.Registry) *huma.Schema {
	return r.Schema(reflect.TypeFor[T](), true, "")
}

// Only these locations can hold an object in a discount definition. An
// unexpected member name after the object path is a single JSON Pointer token,
// even if its spelling contains Huma's path punctuation.
var definitionMember = regexp.MustCompile(`^((?:\.rule|\.rules\[[0-9]+\])?\.definition(?:\.action(?:\.(?:components|steps)\[[0-9]+\])?|\.condition(?:\.children\[[0-9]+\])*)?)\.(.*)$`)
var schemaPath = strings.NewReplacer(".", "/", "[", "/", "]", "")
var pointerToken = strings.NewReplacer("~", "~0", "/", "~1")

// Huma validates JSON types and required properties before calling the handler.
// Report those errors using the same body-relative pointers as domain validation.
func definitionPointers(_ huma.Context, status string, value any) (any, error) {
	response, ok := value.(*platformhttp.HumaErrorEnvelope)
	if !ok || status != "422" {
		return value, nil
	}
	for i := range response.ErrorBody.Details {
		detail := &response.ErrorBody.Details[i]
		field, isBody := strings.CutPrefix(detail.Field, "body")
		if !isBody {
			continue
		}
		if name, ok := strings.CutPrefix(detail.Message, "expected required property "); ok {
			if name, ok = strings.CutSuffix(name, " to be present"); ok {
				field += "." + name
			}
		}
		if !strings.HasSuffix(field, ".definition") && !strings.Contains(field, ".definition.") {
			continue
		}
		if detail.Message == "unexpected property" {
			if match := definitionMember.FindStringSubmatch(field); match != nil {
				detail.Field = schemaPath.Replace(match[1]) + "/" + pointerToken.Replace(match[2])
				continue
			}
		}
		detail.Field = schemaPath.Replace(field)
	}
	return value, nil
}
