package assetstore

import (
	"errors"
	"mime"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// PresignPut delegates one upload. The uploader must send exactly the bound Content-Length and Content-Type.
func (r R2) PresignPut(key string, length int64, contentType string, ttl time.Duration) (string, error) {
	endpoint, err := r.objectEndpoint()
	if err != nil {
		return "", err
	}
	mediaType, params, err := mime.ParseMediaType(contentType)
	if !objectKey.MatchString(key) || strings.Contains(key, "..") || length < 1 ||
		err != nil || len(params) != 0 || !strings.Contains(mediaType, "/") || contentType != mediaType ||
		ttl < time.Second || ttl > 5*time.Minute || ttl%time.Second != 0 {
		return "", errors.New("assetstore: invalid R2 upload constraints")
	}
	now := time.Now
	if r.Now != nil {
		now = r.Now
	}
	path := "/" + r.Bucket + "/" + key
	headers := map[string]string{
		"host":           strings.TrimPrefix(endpoint, "https://"),
		"content-type":   contentType,
		"content-length": strconv.FormatInt(length, 10),
	}
	query := sigV4Presign("PUT", path, headers, r.AccessKeyID, r.SecretAccessKey, "auto", now(), ttl)
	return endpoint + path + "?" + query, nil
}

func sigV4Presign(method, path string, headers map[string]string, keyID, secret, region string, at time.Time, ttl time.Duration) string {
	at = at.UTC()
	canonical, signed := sigV4Headers(headers)
	params := url.Values{
		"X-Amz-Algorithm":     {"AWS4-HMAC-SHA256"},
		"X-Amz-Credential":    {keyID + "/" + at.Format("20060102") + "/" + region + "/s3/aws4_request"},
		"X-Amz-Date":          {at.Format("20060102T150405Z")},
		"X-Amz-Expires":       {strconv.FormatInt(int64(ttl/time.Second), 10)},
		"X-Amz-SignedHeaders": {signed},
	}
	request := strings.Join([]string{method, path, params.Encode(), canonical, signed, "UNSIGNED-PAYLOAD"}, "\n")
	_, signature := sigV4Signature(request, secret, region, at)
	params.Set("X-Amz-Signature", signature)
	return params.Encode()
}
