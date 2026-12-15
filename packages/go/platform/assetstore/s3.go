package assetstore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"tabcommerce.io/platform/publichttp"
)

// S3Config contains only values that can be shown to an administrator.
type S3Config struct {
	Endpoint   string `json:"endpoint"`
	Region     string `json:"region"`
	Bucket     string `json:"bucket"`
	PublicBase string `json:"public_base"`
	PathStyle  bool   `json:"path_style"`
}

type MerchantS3 struct {
	config         S3Config
	origin         string
	prefix         string
	access, secret string
	client         *http.Client
}

var s3Label = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,61}[a-z0-9]$`)

func validBucket(name string) bool {
	if len(name) < 3 || len(name) > 63 || net.ParseIP(name) != nil {
		return false
	}
	for _, label := range strings.Split(name, ".") {
		if len(label) == 0 || !bucketLabel.MatchString(label) {
			return false
		}
	}
	return true
}

var bucketLabel = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]*[a-z0-9])?$`)

func NewMerchantS3(identity uuid.UUID, c S3Config, access, secret string) (*MerchantS3, error) {
	invalid := errors.New("invalid merchant S3 configuration")
	if identity == uuid.Nil || !s3Label.MatchString(c.Region) || !validBucket(c.Bucket) || access == "" || strings.ContainsAny(access, "/ ,\r\n\t") || secret == "" {
		return nil, invalid
	}
	for _, raw := range []string{c.Endpoint, c.PublicBase} {
		if publichttp.ValidateURL(raw) != nil || strings.ContainsAny(raw, "?#") {
			return nil, invalid
		}
	}
	u, _ := url.Parse(c.Endpoint)
	if u.Path != "" && u.Path != "/" {
		return nil, invalid
	}
	if c.PathStyle {
		u.Path = "/" + c.Bucket
	} else {
		u.Host = c.Bucket + "." + u.Host
		u.Path = ""
	}
	return &MerchantS3{config: c, origin: u.String(), prefix: "media/" + identity.String() + "/", access: access, secret: secret, client: publichttp.New(false)}, nil
}
func (s *MerchantS3) Prefix() string { return s.prefix }
func (s *MerchantS3) objectURL(key string) (string, error) {
	rel, ok := strings.CutPrefix(key, s.prefix)
	if !ok || rel == "" {
		return "", errors.New("invalid media object key")
	}
	parts := strings.Split(rel, "/")
	for i, p := range parts {
		if p == "" || p == "." || p == ".." || strings.ContainsAny(p, "\\\x00\r\n") {
			return "", errors.New("invalid media object key")
		}
		parts[i] = strings.ReplaceAll(url.QueryEscape(p), "+", "%20")
	}
	return s.origin + "/" + s.prefix + strings.Join(parts, "/"), nil
}
func (s *MerchantS3) request(ctx context.Context, method, key string, body []byte, mime string) (*http.Response, error) {
	target, err := s.objectURL(key)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	digest := sha256.Sum256(body)
	headers := map[string]string{"host": req.URL.Host, "x-amz-date": now.Format("20060102T150405Z"), "x-amz-content-sha256": hex.EncodeToString(digest[:])}
	for k, v := range headers {
		if k != "host" {
			req.Header.Set(k, v)
		}
	}
	if mime != "" {
		req.Header.Set("Content-Type", mime)
		if mime == "application/pdf" {
			req.Header.Set("Content-Disposition", "attachment")
		}
	}
	req.Header.Set("Authorization", sigV4(method, req.URL.EscapedPath(), "", headers, s.access, s.secret, s.config.Region, now))
	return s.client.Do(req)
}
func (s *MerchantS3) send(ctx context.Context, method, key string, body []byte, mime string) error {
	res, err := s.request(ctx, method, key, body, mime)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 && !(method == http.MethodDelete && res.StatusCode == 404) {
		return fmt.Errorf("S3 %s returned HTTP %d", method, res.StatusCode)
	}
	return nil
}
func (s *MerchantS3) Put(ctx context.Context, key string, body []byte, mime string) error {
	return s.send(ctx, http.MethodPut, key, body, mime)
}
func (s *MerchantS3) Delete(ctx context.Context, key string) error {
	return s.send(ctx, http.MethodDelete, key, nil, "")
}
func (s *MerchantS3) Open(ctx context.Context, key string) (io.ReadCloser, int64, error) {
	res, err := s.request(ctx, http.MethodGet, key, nil, "")
	if err != nil {
		return nil, 0, err
	}
	if res.StatusCode != 200 {
		res.Body.Close()
		return nil, 0, fmt.Errorf("S3 GET returned HTTP %d", res.StatusCode)
	}
	return res.Body, res.ContentLength, nil
}

// AnonymousRead reads only a small probe challenge, with no signing or redirects.
func (s *MerchantS3) AnonymousRead(ctx context.Context, key string, origin bool) (int, []byte, error) {
	target, err := s.objectURL(key)
	if err != nil {
		return 0, nil, err
	}
	if !origin {
		target = strings.TrimRight(s.config.PublicBase, "/") + strings.TrimPrefix(target, s.origin)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return 0, nil, err
	}
	res, err := s.client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 128))
	return res.StatusCode, data, err
}
