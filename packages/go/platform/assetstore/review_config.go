package assetstore

import (
	"errors"
	"os"
	"strings"
)

// ReviewObjectsFromEnv never falls back to the public runtime/media buckets or
// to merchant staging, whose retention sweep deletes entire store prefixes.
func ReviewObjectsFromEnv() (R2, error) {
	r := R2{Endpoint: os.Getenv("REVIEW_R2_ENDPOINT"), Bucket: os.Getenv("REVIEW_R2_BUCKET"), AccessKeyID: os.Getenv("REVIEW_R2_ACCESS_KEY_ID"), SecretAccessKey: os.Getenv("REVIEW_R2_SECRET_ACCESS_KEY")}
	if r.Endpoint == "" && r.Bucket == "" && r.AccessKeyID == "" && r.SecretAccessKey == "" {
		return R2{}, nil
	}
	if _, err := r.objectEndpoint(); err != nil {
		return R2{}, errors.New("REVIEW_R2_* must configure a private HTTPS bucket and both credentials")
	}
	for _, name := range []string{"MEDIA_R2_STAGING_BUCKET", "MEDIA_R2_PUBLIC_BUCKET", "R2_BUCKET", "THEME_OBJECT_R2_BUCKET"} {
		if strings.EqualFold(r.Bucket, os.Getenv(name)) {
			return R2{}, errors.New("REVIEW_R2_BUCKET must be dedicated to private review objects")
		}
	}
	return r, nil
}
