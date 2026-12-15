package storeexit

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"runtime/debug"

	"tabcommerce.io/platform/sealedbox"
)

type SealedField struct {
	Member string `json:"member"`
	Column string `json:"column"`
	Key    string `json:"key"`
}
type ExportMetadata struct {
	SealedFields  []SealedField     `json:"sealed_fields"`
	Job           string            `json:"job"`
	Shop          string            `json:"shop"`
	EngineVersion string            `json:"engine_version"`
	EngineImage   string            `json:"engine_image"`
	Sealing       map[string]string `json:"sealing"`
}
type exportMetadataKey struct{}

func WithExportMetadata(ctx context.Context, data ExportMetadata) context.Context {
	return context.WithValue(ctx, exportMetadataKey{}, data)
}

func ExportEnvironment(job, shop string) (ExportMetadata, error) {
	data := ExportMetadata{Job: job, Shop: shop, EngineImage: os.Getenv("ENGINE_IMAGE"), EngineVersion: "dev", Sealing: map[string]string{}}
	data.SealedFields = []SealedField{
		{"instance-commerce-payment_grants.json", "sealed", "PAYMENTS_SEALING_KEY"},
		{"instance-public-notification_settings.json", "sealed_config", "SEALING_KEY"},
		{"instance-public-email_feedback_settings.json", "sealed_secret", "SEALING_KEY"},
		{"instance-public-application_installations.json", "config", "SEALING_KEY"},
		{"instance-public-review_settings.json", "admin_key", "SEALING_KEY"},
		{"instance-public-review_settings.json", "storefront_key", "STOREFRONT_SEALING_PUBLIC_KEY"},
		{"media-storage.json", "sealed_credentials", "SEALING_KEY"},
		{"media-storage.json", "previous.sealed_credentials", "SEALING_KEY"},
		{"shipping-connections.json", "sealed_credentials", "SEALING_KEY"},
		{"klaviyo-settings.json", "sealed_api_key", "SEALING_KEY"},
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		data.EngineVersion = info.Main.Version
	}
	for _, name := range []string{"SEALING_KEY", "PAYMENTS_SEALING_KEY"} {
		if raw := os.Getenv(name); raw != "" {
			key, err := sealedbox.ParsePrivateKey(raw)
			if err != nil {
				return ExportMetadata{}, fmt.Errorf("invalid %s", name)
			}
			pub := key.Public()
			data.Sealing[name] = fmt.Sprintf("%x", sha256.Sum256(pub[:]))
		}
	}
	if raw := os.Getenv("STOREFRONT_SEALING_PUBLIC_KEY"); raw != "" {
		pub, err := sealedbox.ParsePublicKey(raw)
		if err != nil {
			return ExportMetadata{}, err
		}
		data.Sealing["STOREFRONT_SEALING_PUBLIC_KEY"] = fmt.Sprintf("%x", sha256.Sum256(pub[:]))
	}
	return data, nil
}
