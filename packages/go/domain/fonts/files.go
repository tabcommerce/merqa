// Package fonts holds the font library's shared rules (architecture
// §4.4.1): which files may enter it, family handles, and the Fontsource
// importer the platform's fonts come from. Storage (the asset store and the
// font_families / font_faces tables) stays with the API.
package fonts

import (
	"encoding/binary"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	protofonts "tabcommerce.io/themeproto/fonts"
)

// MaxFileBytes bounds one font file (one style, weight and subset).
const MaxFileBytes = 2 << 20

// Categories, as the editor's picker groups them.
var Categories = []string{"sans_serif", "serif", "display", "handwriting", "monospace"}

// Fallbacks per category: what renders until (or instead of) the file.
var Fallbacks = map[string]string{
	"sans_serif":  "sans-serif",
	"serif":       "serif",
	"display":     "sans-serif",
	"handwriting": "cursive",
	"monospace":   "monospace",
}

// Licenses the platform library accepts (SPDX ids). Merchant uploads carry
// the merchant's own confirmation instead.
var Licenses = map[string]bool{"OFL-1.1": true, "Apache-2.0": true, "MIT": true, "UFL-1.0": true}

// StorePrefix starts every family handle a store uploads; platform handles
// never use it, so the two never collide.
const StorePrefix = "custom_"

var (
	ErrNotFont  = errors.New("fonts: the file is not a WOFF or WOFF2 font")
	ErrTooLarge = fmt.Errorf("fonts: a font file is at most %d bytes", MaxFileBytes)
)

// CheckFile returns the format of a font file ("woff2" or "woff") after
// checking its header: signature, a known flavor, and a declared length that
// matches the file.
func CheckFile(body []byte) (string, error) {
	if len(body) > MaxFileBytes {
		return "", ErrTooLarge
	}
	var format string
	var header int
	switch {
	case len(body) >= 4 && string(body[:4]) == "wOF2":
		format, header = "woff2", 48
	case len(body) >= 4 && string(body[:4]) == "wOFF":
		format, header = "woff", 44
	default:
		return "", ErrNotFont
	}
	if len(body) < header {
		return "", ErrNotFont
	}
	switch flavor := string(body[4:8]); flavor {
	case "\x00\x01\x00\x00", "OTTO", "true", "ttcf":
	default:
		return "", ErrNotFont
	}
	if int(binary.BigEndian.Uint32(body[8:12])) != len(body) {
		return "", ErrNotFont
	}
	tables := int(binary.BigEndian.Uint16(body[12:14]))
	if tables == 0 {
		return "", ErrNotFont
	}
	var ok bool
	if format == "woff" {
		ok = woffDirectory(body, tables)
	} else {
		ok = woff2Directory(body, tables)
	}
	if !ok {
		return "", ErrNotFont
	}
	return format, nil
}

// woffDirectory checks that every table of a WOFF file lies after the
// directory and inside the file, and is not larger compressed than raw.
func woffDirectory(body []byte, tables int) bool {
	data := 44 + 20*tables
	if data > len(body) {
		return false
	}
	for i := range tables {
		entry := body[44+20*i:]
		offset := int64(binary.BigEndian.Uint32(entry[4:]))
		compressed := int64(binary.BigEndian.Uint32(entry[8:]))
		original := int64(binary.BigEndian.Uint32(entry[12:]))
		if offset < int64(data) || offset%4 != 0 || compressed > original || offset+compressed > int64(len(body)) {
			return false
		}
	}
	return true
}

// woff2Directory walks a WOFF2 table directory (flags, optional tag,
// UIntBase128 lengths) and checks that the compressed data fits in the file.
func woff2Directory(body []byte, tables int) bool {
	at := 48
	for range tables {
		if at >= len(body) {
			return false
		}
		flags := body[at]
		at++
		tag := flags & 0x3f
		if tag == 0x3f {
			at += 4
		}
		var ok bool
		if at, ok = uintBase128(body, at); !ok {
			return false
		}
		// glyf (10) and loca (11) carry a transform length unless version 3
		// (null transform); every other table only when transformed.
		version := flags >> 6
		if (tag == 10 || tag == 11) == (version == 0) {
			if at, ok = uintBase128(body, at); !ok {
				return false
			}
		}
	}
	compressed := int64(binary.BigEndian.Uint32(body[20:24]))
	return int64(at)+compressed <= int64(len(body))
}

// uintBase128 skips one UIntBase128 value: at most 5 bytes, no leading zero
// byte, no overflow of 32 bits.
func uintBase128(body []byte, at int) (int, bool) {
	var value uint32
	for i := range 5 {
		if at >= len(body) {
			return at, false
		}
		b := body[at]
		at++
		if i == 0 && b == 0x80 {
			return at, false
		}
		if value&0xfe000000 != 0 {
			return at, false
		}
		value = value<<7 | uint32(b&0x7f)
		if b&0x80 == 0 {
			return at, true
		}
	}
	return at, false
}

// nameForbidden are the characters a family name never contains: they end
// a CSS string, declaration or block, or the HTML element around it.
const nameForbidden = `<>"'\;{}`

// ValidName reports whether a family name (an upload's, or a source's) may
// be stored: 1 to 100 bytes of valid UTF-8 after trimming, with no
// control characters, line separators or nameForbidden characters.
func ValidName(name string) bool {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || len(trimmed) > 100 || !utf8.ValidString(name) || strings.ContainsAny(name, nameForbidden) {
		return false
	}
	for _, r := range name {
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' {
			return false
		}
	}
	return true
}

// ValidPlatformHandle reports whether a platform family handle is usable.
func ValidPlatformHandle(handle string) bool {
	return protofonts.FontFamilyName.MatchString(handle) && !strings.HasPrefix(handle, StorePrefix)
}

var notHandle = regexp.MustCompile(`[^a-z0-9]+`)

// StoreHandle is the family handle for a store font named name: the prefix
// plus the name in lowercase ASCII words joined by "_" ("Brand Sans" →
// "custom_brand_sans"). ok is false when nothing usable remains.
func StoreHandle(name string) (string, bool) {
	var ascii strings.Builder
	for _, r := range norm.NFKD.String(strings.ToLower(name)) {
		switch {
		case r < 0x80:
			ascii.WriteRune(r)
		case unicode.Is(unicode.Mn, r):
			// accents split off by NFKD: "é" → "e"
		default:
			ascii.WriteRune(' ')
		}
	}
	slug := strings.Trim(notHandle.ReplaceAllString(ascii.String(), "_"), "_")
	if slug == "" {
		return "", false
	}
	if max := 63 - len(StorePrefix); len(slug) > max {
		slug = strings.TrimRight(slug[:max], "_")
	}
	handle := StorePrefix + slug
	return handle, protofonts.FontFamilyName.MatchString(handle)
}

// PlatformHandle is the family handle for a Fontsource id ("playfair-display"
// → "playfair_display").
func PlatformHandle(id string) string { return strings.ReplaceAll(id, "-", "_") }
