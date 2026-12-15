package themeproto

import "tabcommerce.io/themeproto/jsonc"

// StripJSONComments preserves the legacy byte-returning rendering adapter.
// Invalid JSONC returns nil so downstream decoding fails instead of silently
// accepting duplicate keys or a truncated, unterminated comment. Valid input
// keeps original byte offsets. This read is not a structural quality verdict.
// It checks without building a decoded tree (jsonc.Normalize).
func StripJSONComments(source []byte) []byte {
	normalized, err := jsonc.Normalize(source, jsonc.DecodeOptions{Mode: jsonc.ThemeJSONC})
	if err != nil {
		return nil
	}
	return normalized
}
