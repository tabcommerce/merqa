package themes

import (
	"bytes"
	"errors"
	"fmt"
	"unicode/utf8"

	"tabcommerce.io/domain/themedev"
	"tabcommerce.io/themeproto"
)

func validateUploadedBody(p string, body []byte) error {
	entry, err := themedev.Describe(p, body)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUploadInvalid, err)
	}
	if entry.Kind != themedev.Asset {
		if !utf8.Valid(body) || bytes.IndexByte(body, 0) >= 0 {
			return fmt.Errorf("%w: %s: %v", ErrUploadInvalid, p, themedev.ErrNotText)
		}
		return nil
	}
	// The storefront serves a stored body only under a type it passes this
	// check for. Text is checked before the CSS is validated.
	content := themedev.CheckAssetContent(p, body)
	if errors.Is(content, themedev.ErrNotText) {
		return fmt.Errorf("%w: %s: %v", ErrUploadInvalid, p, content)
	}
	if issues := themeproto.ValidateAsset(p, body); len(issues) > 0 {
		return &InvalidError{Issues: issues}
	}
	if content != nil {
		return fmt.Errorf("%w: %s: %v", ErrUploadInvalid, p, content)
	}
	return nil
}
