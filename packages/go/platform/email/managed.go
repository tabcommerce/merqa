package email

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// Managed is a deployment choice, independent of any saved merchant credentials.
func Managed() bool { return os.Getenv("MERQA_HOST_MAIL_URL") != "" }

func (c *Client) relay(ctx context.Context, method string, body []byte, out any) (int, error) {
	endpoint, token := os.Getenv("MERQA_HOST_MAIL_URL"), os.Getenv("MERQA_HOST_EDGE_TOKEN")
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || token == "" {
		return 0, ErrConfiguration
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(body))
	if err != nil {
		return 0, ErrConfiguration
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	var h http.Client
	if c.HTTP != nil {
		h = *c.HTTP
	}
	h.Timeout = 14 * time.Second
	if method == "GET" {
		h.Timeout = 3 * time.Second
	}
	h.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := h.Do(req)
	if err != nil {
		// Only failures known to precede a request are safe to retry. A failed
		// read after writing, or an unmarked gateway 5xx, may hide an acceptance.
		var op *net.OpError
		var cert *tls.CertificateVerificationError
		if method == "GET" || errors.As(err, &op) && op.Op == "dial" || errors.As(err, &cert) {
			return 0, ErrTemporary
		}
		return 0, ErrUncertain
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return resp.StatusCode, ErrTemporary
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8193))
	if err != nil || len(raw) > 8192 || json.Unmarshal(raw, out) != nil {
		return 200, ErrUncertain
	}
	return 200, nil
}

// ManagedConfig resolves the current sender. An empty From is a pending binding.
// Invoke outside transactions. Do not fall back to merchant settings on failure.
func (c *Client) ManagedConfig(ctx context.Context) (Config, error) {
	cfg := Config{Provider: "managed", managed: true}
	var status struct {
		CustomDomain string  `json:"custom_domain"`
		From         *string `json:"from"`
	}
	if _, err := c.relay(ctx, "GET", nil, &status); err != nil {
		return cfg, err
	}
	if status.From == nil {
		return cfg, ErrConfiguration
	}
	if *status.From != "" {
		cfg.From = *status.From
		if status.CustomDomain != "" {
			if !strings.HasSuffix(cfg.From, "@"+status.CustomDomain) {
				cfg.From = ""
				return cfg, ErrConfiguration
			}
			cfg.customDomain = status.CustomDomain
		}
		if cfg.Validate() != nil {
			cfg.From = ""
			return cfg, ErrConfiguration
		}
	}
	return cfg, nil
}

func (c *Client) sendManaged(ctx context.Context, m Message) (Result, error) {
	raw, err := json.Marshal(m)
	if err != nil {
		return Result{}, ErrConfiguration
	}
	var out Result
	code, err := c.relay(ctx, "POST", raw, &out)
	switch {
	case errors.Is(err, ErrConfiguration):
		return Result{}, ErrConfiguration
	case code == 0 && errors.Is(err, ErrTemporary), code == 401, code == 429:
		return Result{}, ErrTemporary
	case code >= 400 && code < 500 && code != 408:
		return Result{Status: "failed"}, nil
	case err != nil:
		return Result{Status: "unknown"}, nil
	case out.Status == "accepted" && out.ID != "":
		return out, nil
	case out.Status == "suppressed":
		return Result{Status: "failed"}, ErrSuppressed
	case out.Status == "failed":
		return Result{Status: "failed"}, nil
	default:
		return Result{Status: "unknown"}, nil
	}
}
