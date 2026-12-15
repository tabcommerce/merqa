package assetstore

import (
	"errors"
	"os"
	"strings"
)

// ExitObjectsFromEnv configures the private bucket of generated store exit
// archives. It never falls back to another bucket: Jobs deletes whole archive
// generations from it, and nothing in it may ever be publicly readable.
func ExitObjectsFromEnv() (R2, error) {
	r := R2{Endpoint: os.Getenv("EXIT_R2_ENDPOINT"), Bucket: os.Getenv("EXIT_R2_BUCKET"), AccessKeyID: os.Getenv("EXIT_R2_ACCESS_KEY_ID"), SecretAccessKey: os.Getenv("EXIT_R2_SECRET_ACCESS_KEY")}
	if r.Endpoint == "" && r.Bucket == "" && r.AccessKeyID == "" && r.SecretAccessKey == "" {
		return R2{}, nil
	}
	if _, err := r.objectEndpoint(); err != nil {
		return R2{}, errors.New("EXIT_R2_* must configure a private HTTPS bucket and both credentials")
	}
	for _, name := range []string{"MEDIA_R2_STAGING_BUCKET", "MEDIA_R2_PUBLIC_BUCKET", "R2_BUCKET", "THEME_OBJECT_R2_BUCKET", "REVIEW_R2_BUCKET"} {
		if strings.EqualFold(r.Bucket, os.Getenv(name)) {
			return R2{}, errors.New("EXIT_R2_BUCKET must be dedicated to private exit archives")
		}
	}
	return r, nil
}
