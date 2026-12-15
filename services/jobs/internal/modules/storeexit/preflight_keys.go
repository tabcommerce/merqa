package storeexit

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

func preflightKeys(ctx context.Context, dir string) error {
	keys, ok := ctx.Value(restoreKeyContext{}).(restoreKeys)
	if !ok {
		return nil
	}
	verify := func(box []byte) error {
		plain, err := keys.source.Open(box)
		clear(plain)
		if err != nil {
			return errors.New("archive credential cannot be opened with the source sealing key")
		}
		return nil
	}
	verifyHex := func(value string) error {
		if !strings.HasPrefix(value, `\x`) {
			return ErrInvalidBundle
		}
		box, err := hex.DecodeString(value[2:])
		if err != nil {
			return ErrInvalidBundle
		}
		return verify(box)
	}
	for _, member := range []string{"media-storage.json", "klaviyo-settings.json", "shipping-connections.json"} {
		f, err := os.Open(filepath.Join(dir, member))
		if err != nil {
			return err
		}
		d := json.NewDecoder(f)
		head, err := d.Token()
		if err != nil || head != json.Delim('[') {
			f.Close()
			return ErrInvalidBundle
		}
		for d.More() {
			var row struct {
				APIKey   []byte `json:"sealed_api_key"`
				Sealed   string `json:"sealed_credentials"`
				Backend  string `json:"backend"`
				Previous *struct {
					Backend string `json:"backend"`
					Sealed  string `json:"sealed_credentials"`
				} `json:"previous"`
			}
			if err = d.Decode(&row); err != nil {
				break
			}
			switch member {
			case "klaviyo-settings.json":
				err = verify(row.APIKey)
			case "shipping-connections.json":
				err = verifyHex(row.Sealed)
			default:
				if row.Sealed != "" || row.Backend == "s3" {
					err = verifyHex(row.Sealed)
				}
				if err == nil && row.Previous != nil && (row.Previous.Sealed != "" || row.Previous.Backend == "s3") {
					err = verifyHex(row.Previous.Sealed)
				}
			}
			if err != nil {
				break
			}
		}
		f.Close()
		if err != nil {
			return err
		}
	}
	return nil
}
