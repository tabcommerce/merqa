package assetstore

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"
)

// R2 accesses objects in a Cloudflare R2 bucket through its S3 API (path-style, region "auto"). The
// S3 API is used instead of the Cloudflare REST API because it is not subject to the account-wide
// REST rate limit that the Edge host publisher already draws on.
//
// Uploads are single requests. Readers bound the response body before consuming it.
type R2 struct {
	// Endpoint is https://<account id>.r2.cloudflarestorage.com.
	Endpoint                             string
	Bucket, AccessKeyID, SecretAccessKey string
	HTTP                                 *http.Client
	Now                                  func() time.Time
}

// PublicMediaFromEnv reads the shared public merchant-upload bucket.
func PublicMediaFromEnv() R2 {
	value := func(key string) string { return strings.TrimSpace(os.Getenv("MEDIA_R2_PUBLIC_" + key)) }
	return R2{Endpoint: value("ENDPOINT"), Bucket: value("BUCKET"), AccessKeyID: value("ACCESS_KEY_ID"), SecretAccessKey: value("SECRET_ACCESS_KEY")}
}

var objectKey = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*(/[A-Za-z0-9][A-Za-z0-9._-]*)*$`)

// Put stores body under key, replacing any existing object.
func (r R2) Put(ctx context.Context, key string, body []byte, contentType string) error {
	return r.send(ctx, http.MethodPut, key, body, contentType)
}

// PutImmutable writes a content-addressed object once with immutable cache metadata.
// The caller owns the key namespace and must derive the key from the published content.
func (r R2) PutImmutable(ctx context.Context, key string, body []byte, contentType, disposition string) error {
	metadata := map[string]string{
		"content-type":  contentType,
		"cache-control": "public, max-age=31536000, immutable",
		"if-none-match": "*",
	}
	if disposition != "" {
		metadata["content-disposition"] = disposition
	}
	res, err := r.request(ctx, http.MethodPut, key, body, "", metadata)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10))
	if res.StatusCode/100 == 2 || res.StatusCode == http.StatusPreconditionFailed {
		return nil
	}
	return r2Status(http.MethodPut, res.StatusCode)
}

// PutImmutableFile streams size bytes from body under key with the same metadata as PutImmutable.
// digest is the SHA-256 the caller already verified for these bytes; it is signed as the payload
// hash, so the store refuses a body that differs from it. ctx bounds the whole transfer.
func (r R2) PutImmutableFile(ctx context.Context, key string, body io.Reader, size int64, digest [sha256.Size]byte, contentType, disposition string) error {
	if !objectKey.MatchString(key) || strings.Contains(key, "..") || size < 1 {
		return fmt.Errorf("assetstore: invalid object key %q", key)
	}
	metadata := map[string]string{
		"content-type":  contentType,
		"cache-control": "public, max-age=31536000, immutable",
		"if-none-match": "*",
	}
	if disposition != "" {
		metadata["content-disposition"] = disposition
	}
	res, err := r.signedRequest(ctx, http.MethodPut, "/"+r.Bucket+"/"+key, "", io.LimitReader(body, size), size, hex.EncodeToString(digest[:]), "", metadata, true)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10))
	if res.StatusCode/100 == 2 || res.StatusCode == http.StatusPreconditionFailed {
		return nil
	}
	return r2Status(http.MethodPut, res.StatusCode)
}

// Delete removes key; a missing object is already deleted.
func (r R2) Delete(ctx context.Context, key string) error {
	return r.send(ctx, http.MethodDelete, key, nil, "")
}

func (r R2) send(ctx context.Context, method, key string, body []byte, contentType string) error {
	res, err := r.request(ctx, method, key, body, contentType, nil)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10))
	if res.StatusCode/100 == 2 || (method == http.MethodDelete && res.StatusCode == http.StatusNotFound) {
		return nil
	}
	return r2Status(method, res.StatusCode)
}

// Open returns a signed GET response. The caller must close the body.
func (r R2) Open(ctx context.Context, key string) (io.ReadCloser, int64, error) {
	res, err := r.request(ctx, http.MethodGet, key, nil, "", nil)
	if err != nil {
		return nil, 0, err
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		return nil, 0, r2Status(http.MethodGet, res.StatusCode)
	}
	return res.Body, res.ContentLength, nil
}

// Size reports the length advertised by a signed HEAD.
func (r R2) Size(ctx context.Context, key string) (int64, error) {
	res, err := r.request(ctx, http.MethodHead, key, nil, "", nil)
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return 0, r2Status(http.MethodHead, res.StatusCode)
	}
	return res.ContentLength, nil
}

func r2Status(method string, status int) error {
	if status == http.StatusNotFound {
		return ErrObjectMissing
	}
	return fmt.Errorf("assetstore: R2 %s refused with status %d", method, status)
}

func (r R2) objectEndpoint() (string, error) {
	endpoint, err := url.Parse(r.Endpoint)
	if err != nil || endpoint.Scheme != "https" || endpoint.Hostname() == "" || endpoint.User != nil ||
		(endpoint.Path != "" && endpoint.Path != "/") || endpoint.RawQuery != "" || endpoint.ForceQuery || endpoint.Fragment != "" ||
		!objectKey.MatchString(r.Bucket) || strings.Contains(r.Bucket, "/") || strings.Contains(r.Bucket, "..") ||
		r.AccessKeyID == "" || r.SecretAccessKey == "" {
		return "", errors.New("assetstore: R2 is not configured")
	}
	return "https://" + endpoint.Host, nil
}

func (r R2) request(ctx context.Context, method, key string, body []byte, contentType string, metadata map[string]string) (*http.Response, error) {
	if !objectKey.MatchString(key) || strings.Contains(key, "..") {
		return nil, fmt.Errorf("assetstore: invalid object key %q", key)
	}
	return r.bucketRequest(ctx, method, "/"+r.Bucket+"/"+key, "", body, contentType, metadata)
}

func (r R2) bucketRequest(ctx context.Context, method, path, query string, body []byte, contentType string, metadata map[string]string) (*http.Response, error) {
	sum := sha256.Sum256(body)
	return r.signedRequest(ctx, method, path, query, bytes.NewReader(body), int64(len(body)), hex.EncodeToString(sum[:]), contentType, metadata, false)
}

// signedRequest sends a SigV4 request whose payload hash is payloadHash. A streamed request has no
// client timeout of its own; its context bounds the transfer.
func (r R2) signedRequest(ctx context.Context, method, path, query string, body io.Reader, length int64, payloadHash, contentType string, metadata map[string]string, streamed bool) (*http.Response, error) {
	endpoint, err := r.objectEndpoint()
	if err != nil {
		return nil, err
	}
	now := time.Now
	if r.Now != nil {
		now = r.Now
	}
	at := now().UTC()
	req, err := http.NewRequestWithContext(ctx, method, endpoint+path, body)
	if err != nil {
		return nil, err
	}
	req.ContentLength = length
	if length == 0 {
		req.Body = http.NoBody
	}
	req.URL.RawQuery = query
	headers := map[string]string{"host": req.URL.Host, "x-amz-content-sha256": payloadHash, "x-amz-date": at.Format("20060102T150405Z")}
	for name, value := range metadata {
		headers[name] = value
		req.Header.Set(name, value)
	}
	req.Header.Set("X-Amz-Content-Sha256", headers["x-amz-content-sha256"])
	req.Header.Set("X-Amz-Date", headers["x-amz-date"])
	req.Header.Set("Authorization", sigV4(method, path, query, headers, r.AccessKeyID, r.SecretAccessKey, "auto", at))
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	req.Header.Set("Accept-Encoding", "identity")
	client := http.Client{Timeout: 30 * time.Second}
	if r.HTTP != nil {
		client = *r.HTTP
	}
	if streamed {
		client.Timeout = 0
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("assetstore: R2 %s failed: %w", method, err)
	}
	return res, nil
}

// sigV4 signs the URI-encoded path, canonical query, and lower-case headers.
func sigV4(method, canonicalPath, canonicalQuery string, headers map[string]string, keyID, secret, region string, at time.Time) string {
	canonical, signed := sigV4Headers(headers)
	request := strings.Join([]string{method, canonicalPath, canonicalQuery, canonical, signed, headers["x-amz-content-sha256"]}, "\n")
	scope, signature := sigV4Signature(request, secret, region, at)
	return "AWS4-HMAC-SHA256 Credential=" + keyID + "/" + scope + ",SignedHeaders=" + signed + ",Signature=" + signature
}

func sigV4Headers(headers map[string]string) (canonicalHeaders, signedHeaders string) {
	names := make([]string, 0, len(headers))
	for name := range headers {
		names = append(names, name)
	}
	sort.Strings(names)
	var canonical strings.Builder
	for _, name := range names {
		canonical.WriteString(name + ":" + strings.TrimSpace(headers[name]) + "\n")
	}
	return canonical.String(), strings.Join(names, ";")
}

func sigV4Signature(request, secret, region string, at time.Time) (scope, signature string) {
	day := at.UTC().Format("20060102")
	scope = day + "/" + region + "/s3/aws4_request"
	digest := sha256.Sum256([]byte(request))
	toSign := strings.Join([]string{"AWS4-HMAC-SHA256", at.UTC().Format("20060102T150405Z"), scope, hex.EncodeToString(digest[:])}, "\n")
	mac := func(key []byte, data string) []byte {
		h := hmac.New(sha256.New, key)
		h.Write([]byte(data))
		return h.Sum(nil)
	}
	key := mac(mac(mac(mac([]byte("AWS4"+secret), day), region), "s3"), "aws4_request")
	return scope, hex.EncodeToString(mac(key, toSign))
}
