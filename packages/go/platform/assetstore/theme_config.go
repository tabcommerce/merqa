package assetstore

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// SnapshotObjects keeps native previews outside the public tree even when
// the store keeps theme source in PostgreSQL. Never change the source backend.
func SnapshotObjects(configured *ThemeObjects, assetsDir string) *ThemeObjects {
	if configured != nil || assetsDir == "" {
		return configured
	}
	root := filepath.Clean(assetsDir) + ".private"
	if ValidatePrivateRoot(root, assetsDir) != nil || ValidatePrivateRoot(filepath.Join(root, string(ThemeSnapshot)), assetsDir) != nil {
		return nil
	}
	return NewDirectoryThemeObjects(root)
}

// ThemeObjectConfig selects a private backend. Its zero value leaves object
// storage disabled during schema expansion or in legacy development setups.
type ThemeObjectConfig struct {
	Directory string
	Mode      string
	R2        R2
}

func ThemeObjectConfigFromEnv() ThemeObjectConfig {
	return ThemeObjectConfig{
		Directory: os.Getenv("THEME_OBJECT_DIR"),
		Mode:      os.Getenv("THEME_OBJECT_MODE"),
		R2: R2{
			Endpoint:        os.Getenv("THEME_OBJECT_R2_ENDPOINT"),
			Bucket:          os.Getenv("THEME_OBJECT_R2_BUCKET"),
			AccessKeyID:     os.Getenv("THEME_OBJECT_R2_ACCESS_KEY_ID"),
			SecretAccessKey: os.Getenv("THEME_OBJECT_R2_SECRET_ACCESS_KEY"),
		},
	}
}

func (c ThemeObjectConfig) Primary() bool { return c.Mode == "primary" }

func (c ThemeObjectConfig) Mirror() bool { return c.Mode == "mirror" }

func (c ThemeObjectConfig) Open(reservedRoots ...string) (*ThemeObjects, error) {
	if c.Mode != "" && c.Mode != "legacy" && !c.Primary() && !c.Mirror() {
		return nil, errors.New("THEME_OBJECT_MODE must be legacy, mirror or primary")
	}
	r := c.R2
	hasR2 := r.Endpoint != "" || r.Bucket != "" || r.AccessKeyID != "" || r.SecretAccessKey != ""
	if c.Directory != "" {
		if hasR2 {
			return nil, errors.New("choose one of THEME_OBJECT_DIR and THEME_OBJECT_R2_*")
		}
		for _, root := range reservedRoots {
			if root == "" {
				continue
			}
			if err := ValidatePrivateRoot(c.Directory, root); err != nil {
				return nil, fmt.Errorf("THEME_OBJECT_DIR must be separate from public assets, staging and other artifact directories")
			}
		}
		return NewDirectoryThemeObjects(c.Directory), nil
	}
	if !hasR2 {
		if c.Primary() || c.Mirror() {
			return nil, errors.New("THEME_OBJECT_MODE requires a theme object backend")
		}
		return nil, nil
	}
	if _, err := r.objectEndpoint(); err != nil {
		return nil, errors.New("THEME_OBJECT_R2_* must configure a private HTTPS bucket and both credentials")
	}
	return NewR2ThemeObjects(r), nil
}

func (c ThemeObjectConfig) CheckPhase(phase string) error {
	primary := phase == "primary" || phase == "frozen_primary"
	if c.Primary() != primary {
		return fmt.Errorf("THEME_OBJECT_MODE does not match persisted theme storage phase %q", phase)
	}
	return nil
}
