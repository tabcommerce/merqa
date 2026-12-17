package imports

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"tabcommerce.io/platform/publichttp"
)

// SourceResources are the native export resources of the Merqa Migrator reader, in the order a
// preview reads them. Each has its own numeric cursor (apps/merqa-migrator/README.md).
// Terms come first: the category tree they carry is what the product pages are checked against.
var SourceResources = []string{"terms", "products", "variations", "media", "customers", "orders", "reviews", "content"}

// Source error classes. They are stable codes: no remote message is kept or returned.
const (
	SourceURLInvalid       = "source_url_invalid"       // not a public HTTPS site address
	SourceUnreachable      = "source_connect_failed"    // DNS, connection or TLS failure
	SourceTimeout          = "source_timeout_failed"    // no answer within the request budget
	SourceRedirected       = "source_redirect_refused"  // the address answers with a redirect; signed requests never follow one
	SourceReaderMissing    = "source_reader_not_found"  // no Merqa Migrator REST route at this address
	SourcePairingRejected  = "source_pairing_refused"   // the reader refused the signature: key missing, different, or clocks over five minutes apart
	SourceGuardUnavailable = "source_guard_unavailable" // the reader's replay guard directory is not configured
	SourceUnavailable      = "source_unavailable"       // the reader or its database failed, or the site is busy
	SourceInvalid          = "source_invalid"           // the answer is not a page this engine accepts
	SourceUnsupported      = "source_version_mismatch"  // the reader refuses this engine's request: its version does not match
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
	if err != nil || len(raw) > 2048 || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return "", sourceFailure(SourceURLInvalid)
	}
	u.Scheme, u.Host = strings.ToLower(u.Scheme), strings.ToLower(u.Host)
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = ""
	if strings.Contains(u.Path, "..") || strings.HasSuffix(u.Path, "/wp-json") {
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

// sourceReader reads one paired site through the read-only Merqa Migrator plugin. Every request
// is a signed JSON POST to an export route; the reader has no write route.
type sourceReader struct {
	shopToken string
	http      *http.Client
	base      string
	key       ed25519.PrivateKey
	now       func() time.Time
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

// page reads the items after cursor. It validates the answer's shape and ordering; a page it
// cannot trust is refused whole.
func (m sourceReader) page(ctx context.Context, resource string, cursor int64, size int) (sourcePage, error) {
	return m.readPage(ctx, JobResource{Resource: resource, Cursor: cursor}, size)
}

func (m sourceReader) readPage(ctx context.Context, progress JobResource, size int) (sourcePage, error) {
	if m.shopToken != "" {
		return m.shopPage(ctx, progress)
	}
	resource, cursor := progress.Resource, progress.Cursor
	var out sourcePage
	if (!slices.Contains(SourceResources, resource) && !slices.Contains([]string{"translations", "redirection", "rankmath_redirects"}, resource)) || cursor < 0 || size < 1 || size > sourcePageSize {
		return out, sourceFailure(SourceInvalid)
	}
	route := "/merqa-migrator/v1/export/" + resource
	body, err := json.Marshal(map[string]int64{"cursor": cursor, "page_size": int64(size)})
	if err != nil {
		return out, err
	}
	var nonce [16]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return out, err
	}
	stamp := strconv.FormatInt(m.now().Unix(), 10)
	digest := sha256.Sum256(body)
	signed := strings.Join([]string{"merqa-migrator-v1", http.MethodPost, route, stamp, hex.EncodeToString(nonce[:]), hex.EncodeToString(digest[:])}, "\n")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.base+"/wp-json"+route, bytes.NewReader(body))
	if err != nil {
		return out, sourceFailure(SourceURLInvalid)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Merqa-Timestamp", stamp)
	req.Header.Set("X-Merqa-Nonce", hex.EncodeToString(nonce[:]))
	req.Header.Set("X-Merqa-Signature", base64.StdEncoding.EncodeToString(ed25519.Sign(m.key, []byte(signed))))
	res, err := m.http.Do(req)
	if err != nil {
		return out, sourceFailure(transportClass(err))
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, sourcePageBytes+1))
	if err != nil {
		return out, sourceFailure(transportClass(err))
	}
	if res.StatusCode != http.StatusOK {
		return out, sourceFailure(statusClass(res.StatusCode, raw))
	}
	if len(raw) > sourcePageBytes {
		return out, sourceFailure(SourceInvalid)
	}
	var answer struct {
		Items  *[]json.RawMessage `json:"items"`
		Cursor *int64             `json:"cursor"`
		Done   *bool              `json:"done"`
	}
	if !json.Valid(raw) || bytes.TrimSpace(raw)[0] != '{' {
		// A page that is not the reader's JSON: another site, a challenge page or a disabled REST API.
		return out, sourceFailure(SourceReaderMissing)
	}
	if json.Unmarshal(raw, &answer) != nil || answer.Items == nil || answer.Cursor == nil || answer.Done == nil || len(*answer.Items) > size {
		return out, sourceFailure(SourceInvalid)
	}
	last, order := cursor, progress.MenuOrder
	for _, item := range *answer.Items {
		id, ok := sourceID(item)
		if !ok {
			return out, sourceFailure(SourceInvalid)
		}
		if resource == "variations" {
			var row struct {
				Order json.Number `json:"menu_order"`
			}
			if json.Unmarshal(item, &row) != nil {
				return out, sourceFailure(SourceInvalid)
			}
			next := int64(0)
			if row.Order != "" {
				var parseErr error
				next, parseErr = row.Order.Int64()
				if parseErr != nil {
					return out, sourceFailure(SourceInvalid)
				}
			}
			if last != 0 && (next < order || next == order && id <= last || id == last) {
				return out, sourceFailure(SourceInvalid)
			}
			order = next
		} else if id <= last {
			return out, sourceFailure(SourceInvalid)
		}
		last = id
	}
	// An unfinished page must move the cursor, or the read would never end.
	if *answer.Cursor != last || (!*answer.Done && len(*answer.Items) == 0) {
		return out, sourceFailure(SourceInvalid)
	}
	return sourcePage{Items: *answer.Items, Cursor: last, MenuOrder: order, Done: *answer.Done}, nil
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

func statusClass(status int, raw []byte) string {
	var refusal struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(raw, &refusal)
	switch {
	case status >= 300 && status < 400:
		return SourceRedirected
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return SourcePairingRejected
	case status == http.StatusNotFound:
		return SourceReaderMissing
	case refusal.Code == "guard_unavailable":
		return SourceGuardUnavailable
	case refusal.Code == "invalid_page":
		return SourceUnsupported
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
