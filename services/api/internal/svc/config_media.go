package svc

import (
	"fmt"
	"net/url"
	"strings"

	"tabcommerce.io/platform/assetstore"
	platformconfig "tabcommerce.io/platform/config"
)

// MediaConfig: hosted merchant media (MEDIA_API_ORIGIN, MEDIA_PUBLIC_BASE and the R2 staging bucket).
// All six variables or none: without them the capability is off.
type MediaConfig struct {
	APIOrigin, PublicBase string
	Stage, PublicObjects  assetstore.R2
	// QuotaBytes (MEDIA_QUOTA_BYTES) bounds the store's hosted media; the default is 50 GiB.
	QuotaBytes int64
}

const defaultMediaQuotaBytes = 50 << 30

// optionalVariables are every variable loadOptionalConfig reads.
func optionalVariables() []string {
	return []string{"MEDIA_R2_PUBLIC_ENDPOINT", "MEDIA_R2_PUBLIC_BUCKET", "MEDIA_R2_PUBLIC_ACCESS_KEY_ID", "MEDIA_R2_PUBLIC_SECRET_ACCESS_KEY", "MEDIA_API_ORIGIN", "MEDIA_PUBLIC_BASE", "MEDIA_R2_STAGING_ENDPOINT", "MEDIA_R2_STAGING_BUCKET", "MEDIA_R2_STAGING_ACCESS_KEY_ID", "MEDIA_R2_STAGING_SECRET_ACCESS_KEY", "MEDIA_QUOTA_BYTES"}
}

// loadOptionalConfig reads the optional capabilities. Without any of a group's variables the
// capability is off; with only some of them, or a value of the wrong shape, start-up stops.
func loadOptionalConfig(cfg *Config) error {
	env := func(name string) string { return strings.TrimSpace(platformconfig.String(name, "")) }
	var problems []string
	names := []string{"MEDIA_API_ORIGIN", "MEDIA_PUBLIC_BASE", "MEDIA_R2_STAGING_ENDPOINT", "MEDIA_R2_STAGING_BUCKET", "MEDIA_R2_STAGING_ACCESS_KEY_ID", "MEDIA_R2_STAGING_SECRET_ACCESS_KEY"}
	var set, missing []string
	for _, n := range names {
		if env(n) == "" {
			missing = append(missing, n)
		} else {
			set = append(set, n)
		}
	}
	// Native file delivery can use a public base without a hosted staging bucket.
	baseOnly := len(set) == 1 && set[0] == "MEDIA_PUBLIC_BASE"
	if len(set) > 0 && !baseOnly && len(missing) > 0 {
		problems = append(problems, fmt.Sprintf("merchant media needs %s with %s", strings.Join(missing, ", "), strings.Join(set, ", ")))
	}
	media := MediaConfig{APIOrigin: env("MEDIA_API_ORIGIN"), PublicBase: env("MEDIA_PUBLIC_BASE"), Stage: assetstore.R2{
		Endpoint: env("MEDIA_R2_STAGING_ENDPOINT"), Bucket: env("MEDIA_R2_STAGING_BUCKET"), AccessKeyID: env("MEDIA_R2_STAGING_ACCESS_KEY_ID"), SecretAccessKey: env("MEDIA_R2_STAGING_SECRET_ACCESS_KEY")}}
	public := assetstore.PublicMediaFromEnv()
	if public.Endpoint != "" || public.Bucket != "" || public.AccessKeyID != "" || public.SecretAccessKey != "" {
		if !httpsOrigin(public.Endpoint) || public.Bucket == "" || public.AccessKeyID == "" || public.SecretAccessKey == "" || media.PublicBase == "" {
			problems = append(problems, "native hosted media requires complete MEDIA_R2_PUBLIC_* and MEDIA_PUBLIC_BASE")
		}
		if public.Bucket == media.Stage.Bucket && public.Endpoint == media.Stage.Endpoint {
			problems = append(problems, "private staging and public media buckets must differ")
		}
		media.PublicObjects = public
	}
	for name, v := range map[string]string{"MEDIA_API_ORIGIN": media.APIOrigin, "MEDIA_PUBLIC_BASE": media.PublicBase, "MEDIA_R2_STAGING_ENDPOINT": media.Stage.Endpoint} {
		if v != "" && !httpsOrigin(v) {
			problems = append(problems, name+" must be an HTTPS origin without a path, port or credentials")
		}
	}
	if media.APIOrigin != "" && strings.TrimRight(media.APIOrigin, "/") == strings.TrimRight(media.PublicBase, "/") {
		problems = append(problems, "MEDIA_API_ORIGIN and MEDIA_PUBLIC_BASE must differ")
	}
	quota, err := platformconfig.Int("MEDIA_QUOTA_BYTES", defaultMediaQuotaBytes)
	if err != nil || quota < 1 {
		problems = append(problems, "MEDIA_QUOTA_BYTES must be a positive integer")
	}
	media.QuotaBytes = int64(quota)

	if len(problems) > 0 {
		return fmt.Errorf("optional configuration: %s", strings.Join(problems, "; "))
	}
	cfg.Media = media
	return nil
}

// MediaQuota is the store's hosted media allowance; a Config built by hand gets the default.
func (c Config) MediaQuota() int64 {
	if c.Media.QuotaBytes > 0 {
		return c.Media.QuotaBytes
	}
	return defaultMediaQuotaBytes
}

// httpsOrigin: an HTTPS origin (an optional trailing slash, no path, query, port or credentials).
func httpsOrigin(v string) bool {
	u, err := url.Parse(v)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.Port() == "" && (u.Path == "" || u.Path == "/") && u.RawQuery == "" && u.Fragment == ""
}
