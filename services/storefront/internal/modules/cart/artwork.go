package cart

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	"tabcommerce.io/domain/downloads"
	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/platform/membudget"
	"tabcommerce.io/storefront/internal/storeapi"
)

// Keep the original only in the private cart and the resulting order line.
// Receipt, cart and admin JSON projections contain only labels and filenames.
type customization struct {
	storeapi.CustomizationValue
	File bool   `json:"file,omitempty"`
	Body string `json:"body,omitempty"`
}

const artworkLimit = 1 << 20

func validateFiles(ctx context.Context, values map[string]string) error {
	for _, value := range values {
		if !strings.HasPrefix(value, "upload:") {
			if utf8.RuneCountInString(value) > 500 {
				return invalidDesign()
			}
			continue
		}
		value = strings.TrimPrefix(value, "upload:")
		name, encoded, ok := strings.Cut(value, "|")
		if !ok || len(encoded) > base64.StdEncoding.EncodedLen(artworkLimit) {
			return invalidDesign()
		}
		raw, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil || len(raw) > artworkLimit {
			return invalidDesign()
		}
		b := membudget.Store()
		release, err := b.Acquire(ctx, b.RasterCost(80<<20), membudget.Background, 5*time.Second)
		if err != nil {
			return refusal(429, "upload_busy", "Retry the upload shortly.")
		}
		valid := downloads.ValidArtwork(name, raw)
		release()
		if !valid {
			return invalidDesign()
		}
	}
	return nil
}

func invalidDesign() error {
	return refusal(422, "invalid_artwork", "Choose a PDF, PNG or JPEG file up to 1 MiB.")
}

func customValues(fields []byte, values map[string]string) ([]customization, bool) {
	var defs []data.CustomizationField
	if len(fields) > 0 && json.Unmarshal(fields, &defs) != nil {
		return nil, false
	}
	var result []customization
	for _, field := range defs {
		value := values[field.Key]
		if strings.TrimSpace(value) == "" {
			if field.Required {
				return nil, false
			}
			continue
		}
		next := customization{CustomizationValue: storeapi.CustomizationValue{Key: field.Key, Label: field.Label, Value: value}}
		switch field.Type {
		case "file":
			name, encoded, ok := strings.Cut(value, "|")
			if !ok || name == "" || encoded == "" || !strings.HasPrefix(value, "upload:") {
				return nil, false
			}
			next.Value = strings.TrimPrefix(name, "upload:")
			next.File = true
			next.Body = encoded
		case "checkbox":
			if value != "true" {
				return nil, false
			}
		case "text", "textarea":
			if utf8.RuneCountInString(value) > field.MaxLength || strings.HasPrefix(value, "upload:") {
				return nil, false
			}
		default:
			return nil, false
		}
		result = append(result, next)
	}
	return result, len(result) == len(values)
}

func (p priced) visibleOptions() []storeapi.CustomizationValue {
	var fields []storeapi.CustomizationValue
	for _, field := range p.custom {
		fields = append(fields, field.CustomizationValue)
	}
	return fields
}
