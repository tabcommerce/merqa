package storefront

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"strings"
)

// MaxSectionsPerRequest is the Section Rendering API's limit on distinct ids
// in ?sections= (packages/contracts/section-rendering.md, as on Shopify).
const MaxSectionsPerRequest = 5

var sectionID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// ErrSectionRequest is a malformed Section Rendering request (400).
var ErrSectionRequest = errors.New("invalid section request")

// SectionRequest is a page request's Section Rendering part: Active when the
// query names section_id or sections; JSON for ?sections= (an object keyed
// by id) rather than ?section_id= (the HTML of one section).
type SectionRequest struct {
	Active bool
	JSON   bool
	IDs    []string
}

// ParseSectionRequest reads ?section_id= / ?sections= from a page query.
// Both at once, repeated, empty, malformed or more than
// MaxSectionsPerRequest distinct ids give ErrSectionRequest; an Active
// result with an error must be answered 400.
func ParseSectionRequest(query url.Values) (SectionRequest, error) {
	single, hasSingle := query["section_id"]
	list, hasList := query["sections"]
	if !hasSingle && !hasList {
		return SectionRequest{}, nil
	}
	req := SectionRequest{Active: true}
	switch {
	case hasSingle && hasList, len(single) > 1, len(list) > 1:
		return req, ErrSectionRequest
	case hasSingle:
		if !sectionID.MatchString(single[0]) {
			return req, ErrSectionRequest
		}
		req.IDs = []string{single[0]}
	default:
		req.JSON = true
		seen := map[string]bool{}
		for _, id := range strings.Split(list[0], ",") {
			if !sectionID.MatchString(id) {
				return req, ErrSectionRequest
			}
			if !seen[id] {
				seen[id] = true
				req.IDs = append(req.IDs, id)
			}
		}
		if len(req.IDs) > MaxSectionsPerRequest {
			return req, ErrSectionRequest
		}
	}
	return req, nil
}

// SectionsJSON is the ?sections= answer: an object in the requested order,
// each id's markup or null when it did not resolve.
func SectionsJSON(ids []string, parts map[string][]byte) []byte {
	var out bytes.Buffer
	out.WriteByte('{')
	for i, id := range ids {
		if i > 0 {
			out.WriteByte(',')
		}
		key, _ := json.Marshal(id)
		out.Write(key)
		out.WriteByte(':')
		if part, ok := parts[id]; ok {
			value, _ := json.Marshal(string(part))
			out.Write(value)
		} else {
			out.WriteString("null")
		}
	}
	out.WriteByte('}')
	return out.Bytes()
}

// privateSectionKinds never answer a section request: they carry a shopper's
// data or are the platform's own pages (section-rendering.md).
var privateSectionKinds = map[string]bool{"withdrawal": true, "recovery": true, "order_received": true, "account": true, "order_pay": true, "checkout": true, "cart": true}

// PrivateSectionKind reports whether a route kind refuses section requests;
// the Storefront and the CLI preview share it.
func PrivateSectionKind(kind string) bool { return privateSectionKinds[kind] }
