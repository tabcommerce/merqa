package imports

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"tabcommerce.io/platform/publichttp"
)

// SourceResources is the order used by the Woo preview.
// Terms come first: the category tree they carry is what the product pages are checked against.
var SourceResources = []string{"terms", "products", "variations", "media", "customers", "orders", "reviews", "content"}

// Source error classes. They are stable codes: no remote message is kept or returned.
const (
	SourceURLInvalid      = "source_url_invalid"      // not a public HTTPS site address
	SourceUnreachable     = "source_connect_failed"   // DNS, connection or TLS failure
	SourceTimeout         = "source_timeout_failed"   // no answer within the request budget
	SourceRedirected      = "source_redirect_refused" // the address answers with a redirect; requests never follow one
	SourceReaderMissing   = "source_reader_not_found" // no REST route at this address
	SourcePairingRejected = "source_pairing_refused"  // the source refused read access
	SourceUnavailable     = "source_unavailable"      // the reader or its database failed, or the site is busy
	SourceInvalid         = "source_invalid"          // the answer is not a page this engine accepts
)

// SourceError is a failed source read. Class is one of the Source* codes.
type SourceError struct{ Class string }

func (e *SourceError) Error() string { return "import source: " + e.Class }

func sourceFailure(class string) error { return &SourceError{Class: class} }

// sourceBase normalizes the site address the owner typed. The reader's routes are appended to it,
// so a store in a subdirectory keeps its path.
// ponytail: only the /wp-json/ route form; a site on plain permalinks (?rest_route=) is not reached.
func sourceBase(raw string, allowPrivate bool) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || len(raw) > 2048 || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" {
		return "", sourceFailure(SourceURLInvalid)
	}
	u.Scheme, u.Host = strings.ToLower(u.Scheme), strings.ToLower(u.Host)
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = ""
	if strings.ContainsAny(u.Path, "\\\r\n") || strings.Contains(u.Path, "..") || strings.HasSuffix(u.Path, "/wp-json") {
		return "", sourceFailure(SourceURLInvalid)
	}
	base := u.String()
	if allowPrivate {
		if u.Scheme != "https" && u.Scheme != "http" {
			return "", sourceFailure(SourceURLInvalid)
		}
		return base, nil
	}
	if publichttp.ValidateURL(base) != nil {
		return "", sourceFailure(SourceURLInvalid)
	}
	return base, nil
}

// A reader is bound to a single origin for its lifetime.
type sourceReader struct {
	shopToken string
	http      *http.Client
	base      string
	woo       wooKeys
}

type sourcePage struct {
	After     string
	MenuOrder int64
	Items     []json.RawMessage
	Cursor    int64
	Done      bool
}

const (
	sourcePageSize = 50
	// A page of 50 orders with their lines stays far below this.
	sourcePageBytes = 8 << 20
)

func (s *Service) readPage(ctx context.Context, m sourceReader, progress JobResource, size int) (sourcePage, error) {
	if m.shopToken != "" {
		return m.shopPage(ctx, progress)
	}
	return s.readWooPage(ctx, m, progress, size)
}

// sourceID reads an item's positive numeric id. MySQL answers numeric columns as strings.
func sourceID(item json.RawMessage) (int64, bool) {
	var head struct {
		ID sourceText `json:"id"`
	}
	if json.Unmarshal(item, &head) != nil {
		return 0, false
	}
	id, err := strconv.ParseInt(string(head.ID), 10, 64)
	return id, err == nil && id > 0
}

func transportClass(err error) string {
	var timeout net.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &timeout) && timeout.Timeout():
		return SourceTimeout
	case errors.Is(err, publichttp.ErrUnsafe):
		return SourceURLInvalid
	case errors.Is(err, publichttp.ErrHostBusy):
		return SourceUnavailable
	}
	return SourceUnreachable
}

func statusClass(status int) string {
	switch {
	case status >= 300 && status < 400:
		return SourceRedirected
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return SourcePairingRejected
	case status == http.StatusNotFound:
		return SourceReaderMissing
	}
	return SourceUnavailable
}

// sourceText reads a source scalar as text. The reader passes database values through, so the
// same field is a string on MySQL and may be a number, a boolean or null elsewhere.
type sourceText string

func (t *sourceText) UnmarshalJSON(raw []byte) error {
	switch {
	case len(raw) == 0 || raw[0] == 'n':
		*t = ""
	case raw[0] == '"':
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return err
		}
		*t = sourceText(s)
	case raw[0] == '{' || raw[0] == '[':
		return errors.New("source scalar expected")
	default:
		*t = sourceText(raw)
	}
	return nil
}
