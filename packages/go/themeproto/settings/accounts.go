package settings

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"tabcommerce.io/themeproto"
	"tabcommerce.io/themeproto/refs"
)

// AccountsLayoutPath is the theme's say over the platform account center
// (packages/contracts/customer-account-pages.md "Appearance").
const AccountsLayoutPath = "config/accounts.json"

// AccountsLayout: the account center's navigation menu. Everything else, the
// header included, belongs to the platform.
type AccountsLayout struct {
	// Menu is a menu reference whose first five top-level links follow Orders and Profile.
	Menu json.RawMessage `json:"menu,omitempty"`
}

// AccountLink is a navigation link to a page of the store (or another https site).
type AccountLink struct {
	Label string `json:"label"`
	URL   string `json:"url"`
}

// ParseAccountsLayout reads config/accounts.json strictly: unknown keys,
// wrong types and values over the contract's limits are errors.
func ParseAccountsLayout(body []byte) (AccountsLayout, error) {
	var out AccountsLayout
	dec := json.NewDecoder(bytes.NewReader(themeproto.StripJSONComments(body)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&out); err != nil {
		return AccountsLayout{}, fmt.Errorf("accounts layout: %w", err)
	}
	if dec.More() {
		return AccountsLayout{}, errors.New("accounts layout: one JSON object expected")
	}
	if len(out.Menu) > 0 && string(out.Menu) != "null" {
		if _, ok := out.MenuRef(); !ok {
			return AccountsLayout{}, errors.New("accounts layout: menu must be a menu reference")
		}
	}
	return out, nil
}

func rawValue(raw json.RawMessage) interface{} {
	var v interface{}
	if len(raw) == 0 || json.Unmarshal(raw, &v) != nil {
		return nil
	}
	return v
}

// MenuRef is the navigation menu, if one is set.
func (l AccountsLayout) MenuRef() (refs.Ref, bool) {
	ref, ok := refs.ParseRef(rawValue(l.Menu))
	return ref, ok && ref.Kind == refs.KindMenu && ref.ID != ""
}

// AccountURL accepts a path on the store (not protocol-relative) or an https address.
func AccountURL(u string) bool {
	if len(u) == 0 || len(u) > 500 || strings.ContainsAny(u, " \t\r\n\\\"<>") {
		return false
	}
	if strings.HasPrefix(u, "/") {
		return !strings.HasPrefix(u, "//")
	}
	return strings.HasPrefix(u, "https://") && len(u) > len("https://")
}

// LoadAccountsLayout returns the theme's layout, or the defaults when the
// file is missing. A file that does not parse also yields the defaults, with
// the reason, so the account center never fails because of the theme.
func LoadAccountsLayout(ctx context.Context, reader themeproto.Reader) (AccountsLayout, error) {
	body, err := reader.GetThemeFile(ctx, AccountsLayoutPath)
	if errors.Is(err, themeproto.ErrThemeFileNotFound) {
		return AccountsLayout{}, nil
	}
	if err != nil {
		return AccountsLayout{}, err
	}
	return ParseAccountsLayout(body)
}
