package themedev

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"path"
	"strings"
	"unicode/utf8"
)

var (
	ErrNotText         = errors.New("expected UTF-8 text")
	ErrContentMismatch = errors.New("content does not match file type")
)

// textAssets are the asset types whose whole body is UTF-8 text.
var textAssets = map[string]bool{".css": true, ".js": true, ".json": true, ".txt": true, ".svg": true}

// sniffBytes is how much of a binary asset CheckAssetContent reads: the
// signatures it checks, and http.DetectContentType's window, are within it.
const sniffBytes = 512

// AssetContentPrefix is how many leading bytes of an asset named p
// CheckAssetContent needs; 0 means the whole body (text types).
func AssetContentPrefix(p string) int {
	if textAssets[path.Ext(p)] {
		return 0
	}
	return sniffBytes
}

// CheckAssetContent reports whether body is a valid file of the asset type
// p's extension names: text types are UTF-8 without NUL (JSON parses, SVG
// is one well-formed <svg> element), binary types carry their signature.
// Theme uploads must pass it, and the storefront serves a stored body under
// a type only when the body passes it for that type; for binary types the
// first AssetContentPrefix(p) bytes are enough.
func CheckAssetContent(p string, body []byte) error {
	ext := path.Ext(p)
	if _, ok := assetTypes[ext]; !ok {
		return errors.New("unsupported asset type")
	}
	if textAssets[ext] && (!utf8.Valid(body) || bytes.IndexByte(body, 0) >= 0) {
		return ErrNotText
	}
	valid := true
	switch ext {
	case ".json":
		valid = json.Valid(body)
	case ".svg":
		valid = svgDocument(body)
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".ico":
		valid = http.DetectContentType(body) == MIME(p)
	case ".woff":
		valid = bytes.HasPrefix(body, []byte("wOFF")) && len(body) >= 44
	case ".woff2":
		valid = bytes.HasPrefix(body, []byte("wOF2")) && len(body) >= 48
	case ".ttf":
		valid = bytes.HasPrefix(body, []byte{0, 1, 0, 0}) && len(body) >= 12
	case ".otf":
		valid = bytes.HasPrefix(body, []byte("OTTO")) && len(body) >= 12
	case ".avif":
		valid = len(body) >= 16 && string(body[4:8]) == "ftyp" && (bytes.Contains(body[8:min(len(body), 64)], []byte("avif")) || bytes.Contains(body[8:min(len(body), 64)], []byte("avis")))
	case ".mp4":
		valid = http.DetectContentType(body) == "video/mp4"
	case ".webm":
		valid = http.DetectContentType(body) == "video/webm"
	}
	if !valid {
		return ErrContentMismatch
	}
	return nil
}

// svgDocument: well-formed XML whose single root element is <svg>.
func svgDocument(body []byte) bool {
	d := xml.NewDecoder(bytes.NewReader(body))
	root := false
	depth := 0
	for {
		t, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return false
		}
		switch t := t.(type) {
		case xml.StartElement:
			if depth == 0 {
				if root || t.Name.Local != "svg" {
					return false
				}
				root = true
			}
			depth++
		case xml.EndElement:
			depth--
		case xml.CharData:
			if depth == 0 && strings.TrimSpace(string(t)) != "" {
				return false
			}
		}
	}
	return root && depth == 0
}
