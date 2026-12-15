package assetstore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
)

// RekeyPrefix copies all objects, verifying destination bytes before returning.
// During post-commit cleanup the interrupted page can be listed again safely.
func (r R2) RekeyPrefix(ctx context.Context, source, destination string, cleanup bool) error {
	after := ""
	for {
		page, err := r.listPage(ctx, source, after, 100)
		if err != nil {
			return err
		}
		for _, key := range page.Keys {
			if cleanup {
				err = r.Delete(ctx, key)
			} else {
				err = r.copyVerified(ctx, key, destination+strings.TrimPrefix(key, source))
			}
			if err != nil {
				return fmt.Errorf("rekey object %s: %w", key, err)
			}
		}
		if page.Next == "" {
			return nil
		}
		after = page.Next
	}
}

func (r R2) copyVerified(ctx context.Context, source, destination string) error {
	res, err := r.request(ctx, http.MethodGet, source, nil, "", nil)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return r2Status(http.MethodGet, res.StatusCode)
	}
	file, err := os.CreateTemp("", "merqa-rekey-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	hash := sha256.New()
	size, err := io.Copy(io.MultiWriter(file, hash), res.Body)
	if err != nil {
		return err
	}
	digest := hex.EncodeToString(hash.Sum(nil))
	if _, err = file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	meta := map[string]string{"if-none-match": "*"}
	for _, h := range []string{"content-type", "content-disposition", "cache-control", "content-encoding", "content-language"} {
		if v := res.Header.Get(h); v != "" {
			meta[h] = v
		}
	}
	if !objectKey.MatchString(destination) || strings.Contains(destination, "..") {
		return errors.New("invalid rekey destination")
	}
	put, err := r.signedRequest(ctx, http.MethodPut, "/"+r.Bucket+"/"+destination, "", file, size, digest, "", meta, true)
	if err != nil {
		return err
	}
	put.Body.Close()
	if put.StatusCode/100 != 2 && put.StatusCode != http.StatusPreconditionFailed {
		return r2Status(http.MethodPut, put.StatusCode)
	}
	body, _, err := r.Open(ctx, destination)
	if err != nil {
		return err
	}
	defer body.Close()
	hash.Reset()
	n, err := io.Copy(hash, body)
	if err != nil {
		return err
	}
	if n != size || hex.EncodeToString(hash.Sum(nil)) != digest {
		return errors.New("destination size or digest differs")
	}
	return nil
}
