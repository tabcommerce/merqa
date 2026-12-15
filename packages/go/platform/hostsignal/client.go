// Package hostsignal sends authenticated engine signals to the configured per-store Host endpoint.
package hostsignal

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

type Client struct {
	endpoint, token string
	http            *http.Client
}

func New(endpoint, token string, transport http.RoundTripper) (*Client, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || token == "" {
		return nil, errors.New("invalid Host purge endpoint or missing edge token")
	}
	return &Client{endpoint: endpoint, token: token, http: &http.Client{Transport: transport, Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

func (c *Client) Purge(ctx context.Context, event string, revision int64) (int, error) {
	body, err := json.Marshal(struct {
		Event    string `json:"event"`
		Revision string `json:"revision"`
		Scope    string `json:"scope"`
	}{event, strconv.FormatInt(revision, 10), "shop"})
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	stamp := strconv.FormatInt(time.Now().Unix(), 10)
	mac := hmac.New(sha256.New, []byte(c.token))
	mac.Write([]byte(stamp + "."))
	mac.Write(body)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("X-Merqa-Time", stamp)
	req.Header.Set("X-Merqa-Signature", hex.EncodeToString(mac.Sum(nil)))
	res, err := c.http.Do(req)
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	return res.StatusCode, nil
}

// FromEnv builds the per-store client at startup. Absence of the URL is the
// self-host configuration; an incomplete hosted configuration fails startup.
func FromEnv(getenv func(string) string) (*Client, error) {
	endpoint := getenv("MERQA_HOST_PURGE_URL")
	if endpoint == "" {
		return nil, nil
	}
	return New(endpoint, getenv("MERQA_HOST_EDGE_TOKEN"), nil)
}
