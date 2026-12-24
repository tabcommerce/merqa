package externalapp

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"time"

	"tabcommerce.io/platform/publichttp"
)

var ErrReleaseFetch = errors.New("app extension release unavailable")

// FetchRelease resolves one approved endpoint. The local override changes
// the source of bytes only. Both paths verify the signed envelope.
func FetchRelease(ctx context.Context, registry Registry, clientID string, development bool) (Release, error) {
	if err := ctx.Err(); err != nil {
		return Release{}, err
	}
	if _, err := ParseClientID(clientID, development); err != nil {
		return Release{}, err
	}
	u, err := registry.validate(development)
	if err != nil {
		return Release{}, err
	}
	var body io.ReadCloser
	if dir := os.Getenv("MERQA_EXTENSION_DEV_DIR"); development && dir != "" {
		root, err := os.OpenRoot(dir)
		if err != nil {
			return Release{}, ErrReleaseFetch
		}
		defer root.Close()
		name := fmt.Sprintf("%x.json", sha256.Sum256([]byte(clientID)))
		fi, err := root.Lstat(name)
		if err != nil || !fi.Mode().IsRegular() || fi.Size() > MaxReleaseBytes {
			return Release{}, ErrReleaseFetch
		}
		body, err = root.Open(name)
		if err != nil {
			return Release{}, ErrReleaseFetch
		}
	} else {
		body, err = downloadRelease(ctx, u)
		if err != nil {
			return Release{}, err
		}
	}
	defer body.Close()
	raw, err := io.ReadAll(io.LimitReader(body, MaxReleaseBytes+1))
	if ctx.Err() != nil {
		return Release{}, ctx.Err()
	}
	if err != nil || len(raw) > MaxReleaseBytes {
		return Release{}, ErrReleaseFetch
	}
	return VerifyRelease(raw, registry, clientID, development)
}

func downloadRelease(ctx context.Context, u *url.URL) (io.ReadCloser, error) {
	client := publichttp.New(false)
	if u.Scheme == "http" {
		// Registry validation permits HTTP only on a development loopback.
		// Pin localhost explicitly so local DNS cannot redirect the request.
		host := u.Hostname()
		if host == "localhost" {
			host = "127.0.0.1"
		}
		address := net.JoinHostPort(host, effectivePort(u))
		client.Transport = &http.Transport{
			DisableKeepAlives: true, MaxResponseHeaderBytes: 32 << 10,
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, address)
			},
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, ErrReleaseFetch
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, ErrReleaseFetch
	}
	media, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || media != "application/json" || resp.StatusCode != http.StatusOK || resp.ContentLength > MaxReleaseBytes {
		resp.Body.Close()
		return nil, ErrReleaseFetch
	}
	return resp.Body, nil
}
