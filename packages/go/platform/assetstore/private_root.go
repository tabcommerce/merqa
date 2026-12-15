package assetstore

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Resolve existing ancestors as well: a new directory below a symlink is not a private root.
func resolvedDirectory(path string) (string, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	suffix := []string{}
	for {
		resolved, err := filepath.EvalSymlinks(absolute)
		if err == nil {
			for i := len(suffix) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, suffix[i])
			}
			return resolved, nil
		}
		if !os.IsNotExist(err) {
			return "", err
		}
		parent := filepath.Dir(absolute)
		if parent == absolute {
			return "", err
		}
		suffix = append(suffix, filepath.Base(absolute))
		absolute = parent
	}
}

// ValidatePrivateRoot refuses private artifacts within public assets, or a private root containing public assets.
func ValidatePrivateRoot(private, public string) error {
	if private == "" {
		return nil
	}
	a, err := resolvedDirectory(public)
	if err != nil {
		return err
	}
	b, err := resolvedDirectory(private)
	if err != nil {
		return err
	}
	if a == b || strings.HasPrefix(a, b+string(filepath.Separator)) || strings.HasPrefix(b, a+string(filepath.Separator)) || a == string(filepath.Separator) || b == string(filepath.Separator) {
		return fmt.Errorf("FUNCTIONS_ARTIFACT_DIR must be separate from ASSETS_DIR; neither may contain the other")
	}
	return nil
}
