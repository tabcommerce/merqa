// Package metagraph is the shared transport for Meta Conversions API (contract
// packages/contracts/customer-events.md). Calls use the merchant's dataset token as bearer
// authorization, without appsecret_proof; upstream error bodies, which can name assets or echo
// parameters, never leave this package.
package metagraph

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// DefaultVersion is the Graph API version used when META_GRAPH_VERSION is unset.
const DefaultVersion = "v27.0"

// Host is Graph's fixed origin. Tests replace the HTTP transport, never the endpoint.
const Host = "https://graph.facebook.com"

var (
	ErrReauth      = errors.New("Meta authorization has expired or was removed; reconnect")
	ErrRateLimited = errors.New("Meta rate limit reached; retry later")
	ErrUnavailable = errors.New("Meta is temporarily unavailable; retry")
	ErrDenied      = errors.New("this Meta asset is not accessible with the current grant")
	ErrRejected    = errors.New("Meta refused the request")
)

var version = regexp.MustCompile(`^v[1-9][0-9]?\.0$`)

// ValidVersion reports whether v looks like a Graph API version such as v27.0.
func ValidVersion(v string) bool { return version.MatchString(v) }

var assetID = regexp.MustCompile(`^[1-9][0-9]{0,24}$`)

// ValidID reports whether id is a numeric Graph object ID.
func ValidID(id string) bool { return assetID.MatchString(id) }

// Client sends Graph requests with a merchant's dataset token.
type Client struct {
	Version string
	HTTP    *http.Client
}

func (c *Client) version() string {
	if ValidVersion(c.Version) {
		return c.Version
	}
	return DefaultVersion
}

// URL is the versioned Graph URL for path with query (which must not carry the access token).
func (c *Client) URL(path string, query url.Values) string {
	u := Host + "/" + c.version() + "/" + strings.TrimPrefix(path, "/")
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	return u
}

// Dataset sends a merchant-owned pixel request with a bearer token only.
func (c *Client) Dataset(ctx context.Context, pixel, token string, payload any, out any) error {
	if !ValidID(pixel) || token == "" {
		return ErrDenied
	}
	if payload == nil {
		return c.request(ctx, "GET", pixel, url.Values{"fields": {"id"}}, nil, "", token, out)
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return ErrRejected
	}
	return c.request(ctx, "POST", pixel+"/events", nil, bytes.NewReader(raw), "application/json", token, out)
}

func (c *Client) request(ctx context.Context, method, path string, query url.Values, body io.Reader, contentType, token string, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, c.URL(path, query), body)
	if err != nil {
		return ErrRejected
	}
	if body != nil {
		req.Header.Set("Content-Type", contentType)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	client := http.Client{Timeout: 30 * time.Second}
	if c.HTTP != nil {
		client = *c.HTTP
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := client.Do(req)
	if err != nil {
		return ErrUnavailable
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return ErrUnavailable
	}
	if res.StatusCode >= 200 && res.StatusCode < 300 {
		if out != nil && json.Unmarshal(raw, out) != nil {
			return ErrUnavailable
		}
		return nil
	}
	return Classify(res.StatusCode, raw)
}

// Classify maps a Graph error answer to one of the package errors.
// https://developers.facebook.com/docs/graph-api/guides/error-handling
func Classify(status int, raw []byte) error {
	var body struct {
		Error struct {
			Code      int    `json:"code"`
			Type      string `json:"type"`
			Transient bool   `json:"is_transient"`
			Subcode   int    `json:"error_subcode"`
		} `json:"error"`
	}
	_ = json.Unmarshal(raw, &body)
	switch code := body.Error.Code; {
	case code == 190 || code == 102 || status == 401:
		return ErrReauth
	case code == 4 || code == 17 || code == 32 || code == 613 || code == 80004 || code == 80014 || status == 429:
		return ErrRateLimited
	case body.Error.Transient || code == 1 || code == 2 || status >= 500:
		return ErrUnavailable
	case code == 100 && body.Error.Subcode == 33:
		return ErrDenied
	case code == 10 || code == 200 || code == 803 || (code >= 200 && code < 300) || status == 403 || status == 404:
		return ErrDenied
	}
	return ErrRejected
}
