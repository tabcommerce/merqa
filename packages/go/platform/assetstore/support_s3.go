package assetstore

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
)

// NewSupportS3 shares the path-style S3 signer with merchant media. Only
// server configuration supplies this origin, including private-network S3.
// There is no public origin and signed requests must never follow redirects.
func NewSupportS3(identity uuid.UUID, r R2, region string) (*MerchantS3, error) {
	origin, err := r.objectEndpoint()
	if err != nil || identity == uuid.Nil || !validBucket(r.Bucket) || !s3Label.MatchString(region) || strings.ContainsAny(r.AccessKeyID, "/ ,\r\n\t") || strings.TrimSpace(r.SecretAccessKey) == "" {
		return nil, errors.New("invalid private support S3 configuration")
	}
	client := &http.Client{
		Timeout:       15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	if r.HTTP != nil {
		client.Transport = r.HTTP.Transport
	}
	return &MerchantS3{
		config: S3Config{Endpoint: origin, Bucket: r.Bucket, Region: region, PathStyle: true},
		origin: origin + "/" + r.Bucket,
		prefix: "support/" + identity.String() + "/",
		access: r.AccessKeyID, secret: r.SecretAccessKey, client: client,
	}, nil
}
