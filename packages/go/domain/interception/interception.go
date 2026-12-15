// Package interception attributes a refused origin request to whoever answered in WordPress's place: a firewall
// or security service, Basic Auth, a maintenance page, or nobody identifiable. One embedded table, read first match
// wins. The storefront speed comparison (Jobs) and the compatibility report's origin check (API, O4) both read it, so
// one answer is named the same in both. Callers decide what each source means for them and never pass the response's
// text on.
package interception

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
)

// Sources, a closed set.
const (
	BasicAuth    = "basic_auth"
	Cloudflare   = "cloudflare"
	Sucuri       = "sucuri"
	AWSWAF       = "aws_waf"
	Wordfence    = "wordfence"
	HostSecurity = "host_security"
	Maintenance  = "maintenance"
	Unidentified = "unidentified"
)

// SampleLimit is how much of a response body the markers are looked for in.
const SampleLimit = 64 << 10

//go:embed signatures.json
var signaturesJSON []byte

type signature struct {
	Source       string   `json:"source"`
	Statuses     []int    `json:"statuses"`
	Header       string   `json:"header"`
	HeaderPrefix string   `json:"header_prefix"`
	BodyAll      []string `json:"body_all"`
}

var signatures = func() []signature {
	var rows []signature
	if err := json.Unmarshal(signaturesJSON, &rows); err != nil {
		panic("invalid embedded interception table: " + err.Error())
	}
	known := []string{BasicAuth, Cloudflare, Sucuri, AWSWAF, Wordfence, HostSecurity, Maintenance, Unidentified}
	for _, row := range rows {
		if !slices.Contains(known, row.Source) {
			panic("interception table names an unknown source: " + row.Source)
		}
	}
	return rows
}()

// Source returns who answered a response with this status, headers and body (only the first SampleLimit bytes are
// read), or "" when no row matches, such as a healthy answer or a status the table does not cover.
func Source(status int, headers http.Header, body []byte) string {
	sample := bytes.ToLower(body[:min(len(body), SampleLimit)])
	for _, row := range signatures {
		if !slices.Contains(row.Statuses, status) {
			continue
		}
		if row.Header != "" && !slices.ContainsFunc(headers.Values(row.Header), func(value string) bool {
			value = strings.ToLower(strings.TrimSpace(value))
			return value != "" && strings.HasPrefix(value, row.HeaderPrefix)
		}) {
			continue
		}
		if slices.ContainsFunc(row.BodyAll, func(part string) bool { return !bytes.Contains(sample, []byte(part)) }) {
			continue
		}
		return row.Source
	}
	return ""
}
