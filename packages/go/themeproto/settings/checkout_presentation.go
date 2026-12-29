package settings

import (
	"context"
	"encoding/json"
	"errors"

	"tabcommerce.io/themeproto"
)

// CheckoutPresentation selects the checkout family independently of branding.
// Templates can replace checkout and thank you. Cards always use platform controls.
type CheckoutPresentation struct {
	Templates bool
	Cards     bool
}

// LoadCheckoutPresentation preserves template selection for themes predating
// the switch. Unreadable settings must not re-enable a disabled template.
func LoadCheckoutPresentation(ctx context.Context, reader themeproto.Reader) (CheckoutPresentation, error) {
	body, err := reader.GetThemeFile(ctx, settingsDataPath)
	if errors.Is(err, themeproto.ErrThemeFileNotFound) {
		return CheckoutPresentation{Templates: true}, nil
	}
	if err != nil {
		return CheckoutPresentation{}, err
	}
	return ParseCheckoutPresentation(body)
}

// ParseCheckoutPresentation reads only the document root. Changing the active
// preset or a market's current settings must not change the payment page.
func ParseCheckoutPresentation(body []byte) (CheckoutPresentation, error) {
	var doc struct {
		Enabled json.RawMessage `json:"use_theme_checkout"`
		Layout  string          `json:"theme_layout"`
	}
	if err := json.Unmarshal(themeproto.StripJSONComments(body), &doc); err != nil {
		return CheckoutPresentation{}, err
	}
	switch string(doc.Enabled) {
	case "":
		return CheckoutPresentation{Templates: true}, nil
	case "true":
		return CheckoutPresentation{Templates: true, Cards: doc.Layout == "cards"}, nil
	case "false":
		return CheckoutPresentation{}, nil
	default:
		return CheckoutPresentation{}, errors.New("use_theme_checkout must be a boolean")
	}
}
